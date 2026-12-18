package server

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/Ranjandas/urumi/internal/pack"
)

// copySmoke puts a copy of the smoke-local scenario at dir.
func copySmoke(t *testing.T, dir string) {
	t.Helper()
	if err := os.CopyFS(dir, os.DirFS(filepath.Join("..", "..", "packs", "smoke-local"))); err != nil {
		t.Fatal(err)
	}
}

func writePackManifest(t *testing.T, dir, id, title string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	body := "apiVersion: urumi.dev/v1beta1\nkind: Pack\nmetadata:\n  id: " + id + "\n  title: " + title + "\n  version: 0.2.0\n"
	if err := os.WriteFile(filepath.Join(dir, pack.ManifestFileName), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// Two packs may use the same scenario ID. Within one pack, the second scenario with an ID is left out and reported.
func TestScenariosAreIdentifiedByPackAndScenario(t *testing.T) {
	dir := t.TempDir()
	writePackManifest(t, filepath.Join(dir, "ops"), "ops", "Ops Bootcamp")
	copySmoke(t, filepath.Join(dir, "ops", "scenarios", "smoke-local"))
	copySmoke(t, filepath.Join(dir, "ops", "scenarios", "zz-again"))
	writePackManifest(t, filepath.Join(dir, "tools"), "tools", "Tools")
	copySmoke(t, filepath.Join(dir, "tools", "smoke-local"))
	copySmoke(t, filepath.Join(dir, "loose", "smoke-local"))

	srv, baseURL, _ := newTestServer(t, []string{dir})
	got := getPacks(t, baseURL, srv.Token())

	var keys []string
	titles := map[string]string{}
	for _, p := range got.Packs {
		k := p.PackID + "/" + p.ID
		keys = append(keys, k)
		titles[k] = p.PackTitle
		if p.PackVersion == "" {
			t.Errorf("%s has no pack version", k)
		}
	}
	sort.Strings(keys)
	want := []string{"ops/smoke-local", "smoke-local/smoke-local", "tools/smoke-local"}
	if strings.Join(keys, " ") != strings.Join(want, " ") {
		t.Fatalf("scenarios = %v, want %v", keys, want)
	}
	if titles["ops/smoke-local"] != "Ops Bootcamp" {
		t.Errorf("pack title = %q, want Ops Bootcamp", titles["ops/smoke-local"])
	}
	if titles["smoke-local/smoke-local"] != "" {
		t.Errorf("a scenario that is its own pack has the pack title %q", titles["smoke-local/smoke-local"])
	}
	if len(got.Problems) != 1 || !strings.Contains(got.Problems[0].Reason, `the pack "ops" already has the ID "smoke-local"`) ||
		!strings.HasSuffix(got.Problems[0].Path, "zz-again") {
		t.Fatalf("problems = %+v, want the second smoke-local in ops", got.Problems)
	}

	tok := srv.Token()
	if status, raw := apiCall(t, tok, http.MethodGet, baseURL+"/api/packs/tools/scenarios/smoke-local/preflight?profile=exec", ""); status != http.StatusOK {
		t.Errorf("preflight tools/smoke-local: %d %s", status, raw)
	}
	if status, _ := apiCall(t, tok, http.MethodGet, baseURL+"/api/packs/nope/scenarios/smoke-local/preflight", ""); status != http.StatusNotFound {
		t.Errorf("preflight in an unknown pack: %d, want 404", status)
	}

	status, raw := apiCall(t, tok, http.MethodPost, baseURL+"/api/sessions", `{"packId":"nope","scenarioId":"smoke-local","profile":"exec","mode":"practice","trustSource":true}`)
	if status != http.StatusBadRequest || !strings.Contains(string(raw), `there is no scenario \"smoke-local\" in the pack \"nope\"`) {
		t.Errorf("start in an unknown pack: %d %s", status, raw)
	}

	status, raw = apiCall(t, tok, http.MethodPost, baseURL+"/api/sessions", `{"packId":"ops","scenarioId":"smoke-local","profile":"exec","mode":"practice","trustSource":true}`)
	if status != http.StatusCreated {
		t.Fatalf("start ops/smoke-local: %d %s", status, raw)
	}
	var created struct {
		Session struct {
			ID              string `json:"id"`
			PackID          string `json:"packId"`
			PackVersion     string `json:"packVersion"`
			ScenarioID      string `json:"scenarioId"`
			ScenarioVersion string `json:"scenarioVersion"`
			PackDir         string `json:"packDir"`
		} `json:"session"`
	}
	if err := json.Unmarshal(raw, &created); err != nil {
		t.Fatal(err)
	}
	s := created.Session
	if s.PackID != "ops" || s.PackVersion != "0.2.0" || s.ScenarioID != "smoke-local" || s.ScenarioVersion == "" {
		t.Errorf("session = %+v, want pack ops 0.2.0 and scenario smoke-local", s)
	}
	if !strings.Contains(s.PackDir, filepath.Join("ops", "scenarios", "smoke-local")) {
		t.Errorf("session runs from %s, want the scenario inside ops", s.PackDir)
	}

	// Without scenarioId, the pack ID is the scenario ID, as for a scenario that is its own pack.
	status, raw = apiCall(t, tok, http.MethodPost, baseURL+"/api/sessions", `{"packId":"smoke-local","profile":"exec","mode":"practice","trustSource":true}`)
	if status != http.StatusCreated {
		t.Fatalf("start smoke-local without a scenario ID: %d %s", status, raw)
	}
	if err := json.Unmarshal(raw, &created); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(created.Session.PackDir, filepath.Join("loose", "smoke-local")) {
		t.Errorf("session runs from %s, want the loose scenario", created.Session.PackDir)
	}
}

// copySmokeAs copies smoke-local to dir with another scenario ID.
func copySmokeAs(t *testing.T, dir, id string) {
	t.Helper()
	copySmoke(t, dir)
	file := filepath.Join(dir, pack.ManifestFileName)
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(strings.Replace(string(raw), "id: smoke-local", "id: "+id, 1)), 0o644); err != nil {
		t.Fatal(err)
	}
}

// A pack installs as one, its scenarios carry its ID, and trusting it for one scenario covers the others.
func TestAnInstalledPackIsOneAndIsTrustedAsOne(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "bootcamp")
	writePackManifest(t, dir, "bootcamp", "Ops Bootcamp")
	copySmokeAs(t, filepath.Join(dir, "scenarios", "first"), "first")
	copySmokeAs(t, filepath.Join(dir, "scenarios", "second"), "second")

	srv, baseURL, _ := newTestServer(t, nil)
	tok := srv.Token()
	body, _ := json.Marshal(map[string]string{"source": dir})
	status, raw := apiCall(t, tok, http.MethodPost, baseURL+"/api/packs/install", string(body))
	if status != http.StatusCreated {
		t.Fatalf("install the pack: %d %s", status, raw)
	}
	var installed packSummary
	if err := json.Unmarshal(raw, &installed); err != nil {
		t.Fatal(err)
	}
	if installed.PackID != "bootcamp" || installed.ID != "first" || installed.PackTitle != "Ops Bootcamp" {
		t.Errorf("install answered %s/%s (%q), want bootcamp/first", installed.PackID, installed.ID, installed.PackTitle)
	}

	got := getPacks(t, baseURL, tok)
	if len(got.Packs) != 2 || len(got.Problems) != 0 {
		t.Fatalf("packs = %+v, problems = %+v, want the pack's two scenarios", got.Packs, got.Problems)
	}
	for _, p := range got.Packs {
		if p.PackID != "bootcamp" || p.SourceType != "local" {
			t.Errorf("%s belongs to %q from %q, want the installed pack bootcamp", p.ID, p.PackID, p.SourceType)
		}
	}

	start := func(scenario string, trust bool) (int, []byte) {
		b, _ := json.Marshal(map[string]any{"packId": "bootcamp", "scenarioId": scenario, "profile": "exec", "mode": "practice", "trustSource": trust})
		return apiCall(t, tok, http.MethodPost, baseURL+"/api/sessions", string(b))
	}
	status, raw = start("first", false)
	if status != http.StatusConflict || !strings.Contains(string(raw), "trust the pack it comes from") {
		t.Fatalf("first start without trust: %d %s", status, raw)
	}
	if status, raw = start("first", true); status != http.StatusCreated {
		t.Fatalf("start first: %d %s", status, raw)
	}
	if status, raw = start("second", false); status != http.StatusCreated {
		t.Errorf("start second after trusting the pack: %d %s", status, raw)
	}
}
