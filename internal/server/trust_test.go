package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	intdriver "github.com/Ranjandas/urumi/internal/driver"
	"github.com/Ranjandas/urumi/internal/sandbox"
)

const trustPack = `apiVersion: urumi.dev/v1beta1
kind: Scenario
metadata: {id: trust-pack, title: Trust, version: 1.0.0}
settings: {duration: 10m, passingScore: 70, modes: {practice: {enabled: true}}}
domains: [{id: core, title: Core}]
infrastructure:
  defaultProfile: local
  profiles:
    local:
      driver: exec
      config: {up: ./run.sh, down: ./run.sh}
      hooks: {pre_start: [{name: h, run: ./run.sh}], post_start: [{name: h, run: ./run.sh}]}
      targets: [{id: host, label: Host, transport: {type: local-pty}, capabilities: {terminal: true}}]
questions:
  - {id: q1, type: single_choice, domain: core, title: Q, weight: 100, promptFile: ./q1.md, options: [{id: a, text: A}, {id: b, text: B}], answer: {correct: [a]}}
`

func TestNothingFromAPackRunsBeforeTrustAndStart(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "trust-pack")
	marker := filepath.Join(root, "ran")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"urumi.yaml": trustPack, "q1.md": "Q", "run.sh": "#!/bin/sh\necho ran >> '" + marker + "'\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	srv, baseURL, _ := newTestServer(t, nil)
	call := func(method, path, body string) (int, map[string]any) {
		status, raw := apiCall(t, srv.Token(), method, baseURL+path, body)
		out := map[string]any{}
		_ = json.Unmarshal([]byte(raw), &out)
		return status, out
	}
	if status, body := call(http.MethodPost, "/api/packs/install", `{"source":"`+filepath.ToSlash(dir)+`"}`); status != http.StatusCreated {
		t.Fatalf("install: %d %v", status, body)
	}
	call(http.MethodGet, "/api/packs", "")
	if status, body := call(http.MethodGet, "/api/packs/trust-pack/scenarios/trust-pack/preflight", ""); status != http.StatusOK {
		t.Fatalf("preflight: %d %v", status, body)
	}
	call(http.MethodPost, "/api/packs/trust-pack/update", "{}")
	status, body := call(http.MethodPost, "/api/sessions", `{"packId":"trust-pack","mode":"practice"}`)
	if status != http.StatusConflict || body["code"] != "trust_required" || body["source"] != dir {
		t.Fatalf("start without trust: %d %v", status, body)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("a script of the pack ran before the user trusted it")
	}
	// The question says what the scenario does on the computer, so that the person can decide.
	access, _ := body["access"].([]any)
	var texts []string
	for _, it := range access {
		texts = append(texts, it.(map[string]any)["text"].(string))
	}
	joined := strings.Join(texts, "\n")
	for _, want := range []string{"scripts that run as you", "Opens a terminal as you", "before and after the lab", "all your environment variables", "any file you can"} {
		if !strings.Contains(joined, want) {
			t.Errorf("the trust question does not say %q; it says:\n%s", want, joined)
		}
	}

	if status, body := call(http.MethodPost, "/api/sessions", `{"packId":"trust-pack","mode":"practice","trustSource":true}`); status != http.StatusCreated {
		t.Fatalf("start with trust: %d %v", status, body)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Error("the pack's scripts did not run after Start")
	}
	status, body = call(http.MethodPost, "/api/sessions", `{"packId":"trust-pack","mode":"practice"}`)
	if status != http.StatusCreated {
		t.Fatalf("second start asked again: %d %v", status, body)
	}
	id := body["session"].(map[string]any)["id"].(string)

	if status, _ := call(http.MethodDelete, "/api/packs/trust-pack", ""); status != http.StatusConflict {
		t.Errorf("removing a pack in use: %d", status)
	}
	if status, _ := call(http.MethodDelete, "/api/sessions/"+id, ""); status != http.StatusConflict {
		t.Errorf("deleting a running session: %d", status)
	}
	if status, body := call(http.MethodPost, "/api/sessions/"+id+"/submit", "{}"); status != http.StatusOK {
		t.Fatalf("submit: %d %v", status, body)
	}
	_, report := call(http.MethodGet, "/api/sessions/"+id+"/report", "")
	if hash, _ := report["scenarioHash"].(string); !strings.HasPrefix(hash, "sha256:") {
		t.Errorf("report has no scenario hash: %v", report["scenarioHash"])
	}
	if status, body := call(http.MethodDelete, "/api/sessions/"+id, ""); status != http.StatusOK {
		t.Fatalf("delete: %d %v", status, body)
	}
	if _, err := os.Stat(filepath.Join(srv.stateDir, id)); err == nil {
		t.Error("the session's files are still there")
	}
}

func TestInstallSeveralPacks(t *testing.T) {
	root := t.TempDir()
	for _, id := range []string{"first-pack", "second-pack"} {
		writePackManifest(t, filepath.Join(root, id), id, id)
		dir := filepath.Join(root, id, "scenario")
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		for name, body := range map[string]string{"urumi.yaml": strings.Replace(trustPack, "trust-pack", id+"-scenario", 1), "q1.md": "Q", "run.sh": "#!/bin/sh\n"} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
				t.Fatal(err)
			}
		}
	}
	srv, baseURL, _ := newTestServer(t, nil)
	source := filepath.ToSlash(root)
	status, raw := apiCall(t, srv.Token(), http.MethodPost, baseURL+"/api/packs/install", `{"source":"`+source+`"}`)
	var list struct {
		Code   string
		Source string
		Packs  []struct{ Subpath, Problem string }
	}
	if err := json.Unmarshal([]byte(raw), &list); err != nil || status != http.StatusConflict || list.Code != "several_packs" || len(list.Packs) != 2 {
		t.Fatalf("list: %d %s", status, raw)
	}
	status, raw = apiCall(t, srv.Token(), http.MethodPost, baseURL+"/api/packs/install-several", `{"source":"`+source+`","subpaths":["second-pack","nope"]}`)
	var added struct {
		Results []struct{ ID, Error string }
	}
	if err := json.Unmarshal([]byte(raw), &added); err != nil || status != http.StatusOK || len(added.Results) != 2 ||
		added.Results[0].ID != "second-pack" || added.Results[1].Error == "" {
		t.Fatalf("install: %d %s", status, raw)
	}
}

// TestAnUnsandboxedScenarioIsAskedAboutTwice starts, with the sandbox on, a scenario that turns it off. Trusting
// the source is not enough: the page must also send allowUnsandboxed, which it does after asking again.
// Once agreed, the scenario's commands run without the sandbox, and later starts don't ask.
func TestAnUnsandboxedScenarioIsAskedAboutTwice(t *testing.T) {
	t.Setenv(sandbox.EnvVar, "on")
	root := t.TempDir()
	dir := filepath.Join(root, "trust-pack")
	marker := filepath.Join(root, "ran")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := strings.Replace(trustPack, "      driver: exec\n", "      driver: exec\n      sandbox: off\n", 1)
	for name, body := range map[string]string{"urumi.yaml": manifest, "q1.md": "Q", "run.sh": "#!/bin/sh\necho ran >> '" + marker + "'\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	srv, baseURL, _ := newTestServer(t, nil)
	call := func(body string) (int, map[string]any) {
		status, raw := apiCall(t, srv.Token(), http.MethodPost, baseURL+"/api/sessions", body)
		out := map[string]any{}
		_ = json.Unmarshal([]byte(raw), &out)
		return status, out
	}
	if status, raw := apiCall(t, srv.Token(), http.MethodPost, baseURL+"/api/packs/install", `{"source":"`+filepath.ToSlash(dir)+`"}`); status != http.StatusCreated {
		t.Fatalf("install: %d %s", status, raw)
	}

	status, body := call(`{"packId":"trust-pack","mode":"practice"}`)
	review, _ := body["review"].(map[string]any)
	if status != http.StatusConflict || body["unsandboxed"] != true || review["state"] != "unsandboxed" || review["why"] != "pack" {
		t.Fatalf("first ask: %d %v", status, body)
	}
	if status, body := call(`{"packId":"trust-pack","mode":"practice","trustSource":true}`); status != http.StatusConflict || body["unsandboxed"] != true {
		t.Fatalf("trusting the source without the second confirmation started it: %d %v", status, body)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("a script ran before the second confirmation")
	}
	if status, body := call(`{"packId":"trust-pack","mode":"practice","trustSource":true,"allowUnsandboxed":true}`); status != http.StatusCreated {
		t.Fatalf("start after both confirmations: %d %v", status, body)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Error("the scenario's script did not run outside the sandbox, as it asked")
	}
	if status, body := call(`{"packId":"trust-pack","mode":"practice"}`); status != http.StatusCreated {
		t.Fatalf("asked again after agreeing: %d %v", status, body)
	}
}

func TestAnScenarioDoesNotStartWhereTheSandboxCannotRun(t *testing.T) {
	t.Setenv(sandbox.EnvVar, "on")
	defer sandbox.PretendUnavailableForTest(errors.New("this computer is too old"))()
	root := t.TempDir()
	dir := filepath.Join(root, "trust-pack")
	marker := filepath.Join(root, "ran")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"urumi.yaml": trustPack, "q1.md": "Q", "run.sh": "#!/bin/sh\necho ran >> '" + marker + "'\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	srv, baseURL, _ := newTestServer(t, nil)
	status, raw := apiCall(t, srv.Token(), http.MethodGet, baseURL+"/api/version", "")
	var ver struct {
		Sandbox sandbox.Status `json:"sandbox"`
	}
	if err := json.Unmarshal([]byte(raw), &ver); status != http.StatusOK || err != nil || ver.Sandbox.State != sandbox.StateUnavailable || ver.Sandbox.Reason != "this computer is too old" {
		t.Fatalf("version: %d %s", status, raw)
	}
	if status, raw := apiCall(t, srv.Token(), http.MethodPost, baseURL+"/api/packs/install", `{"source":"`+filepath.ToSlash(dir)+`"}`); status != http.StatusCreated {
		t.Fatalf("install: %d %s", status, raw)
	}
	status, raw = apiCall(t, srv.Token(), http.MethodPost, baseURL+"/api/sessions", `{"packId":"trust-pack","mode":"practice","trustSource":true}`)
	body := map[string]any{}
	_ = json.Unmarshal([]byte(raw), &body)
	msg, _ := body["error"].(string)
	if status != http.StatusConflict || body["code"] != "sandbox_unavailable" || !strings.Contains(msg, "this computer is too old") || !strings.Contains(msg, "URUMI_SANDBOX=off") {
		t.Fatalf("start: %d %s", status, raw)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("a script ran although the sandbox can't run here")
	}
}

func TestAnUpdateOfAContainerLabIsAskedAboutAgain(t *testing.T) {
	t.Setenv(sandbox.EnvVar, "on")
	root := t.TempDir()
	dir := filepath.Join(root, "trust-pack")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	put := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	i, j := strings.Index(trustPack, "      driver: exec"), strings.Index(trustPack, "questions:")
	put("urumi.yaml", trustPack[:i]+"      driver: docker-compose\n      config: {file: ./compose.yaml}\n"+trustPack[j:])
	put("q1.md", "Q")
	put("compose.yaml", "services:\n  a:\n    image: x\n    volumes: ['~/lab:/lab']\n")
	// The source is trusted already, as after an earlier version of the pack.
	srv, baseURL, _ := newTestServerWith(t, []string{root}, func(cfg *Config) {
		if err := cfg.Drivers.Register(intdriver.NewComposeDriver(t.TempDir())); err != nil {
			t.Fatal(err)
		}
	})
	status, raw := apiCall(t, srv.Token(), http.MethodPost, baseURL+"/api/sessions", `{"packId":"trust-pack","mode":"practice"}`)
	var body struct {
		Code    string `json:"code"`
		Trusted bool   `json:"trusted"`
	}
	_ = json.Unmarshal([]byte(raw), &body)
	if status != http.StatusConflict || body.Code != "trust_required" || !body.Trusted || !strings.Contains(string(raw), "mounts ~/lab") {
		t.Errorf("a container that mounts a folder started without a question: %d %s", status, raw)
	}
}
