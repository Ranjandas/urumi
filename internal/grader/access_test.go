package grader

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Ranjandas/urumi/internal/engine"
	"github.com/Ranjandas/urumi/internal/sandbox"
	"github.com/Ranjandas/urumi/pkg/driver"
	"github.com/Ranjandas/urumi/pkg/schema"
)

// TestGradingStaysWithinTheAgreement grades one question whose checks try to read a file outside the lab
// and to send it away.
func TestGradingStaysWithinTheAgreement(t *testing.T) {
	t.Setenv(sandbox.EnvVar, "on")
	t.Setenv("URUMI_TEST_TOKEN", "TOKEN-VALUE")
	home := t.TempDir()
	secret := filepath.Join(home, ".ssh", "id_test")
	state := filepath.Join(home, ".urumi", "sessions", "s1")
	policy := sandbox.ForSession(state, t.TempDir())
	policy.Allow.Checks = &sandbox.CheckAccess{}
	for path, text := range map[string]string{secret: "CANARY\n", filepath.Join(policy.Workspace, "mine"): "MINE\n"} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var sent string
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		sent += string(b)
	}))
	defer srv.Close()

	local := map[string]driver.TargetEndpoint{"here": {ID: "here", Capabilities: schema.TargetCapabilities{
		Editor: &schema.EditorSpec{Enabled: true, RootPath: home},
	}}}
	grade := func(policy sandbox.Policy, src *schema.EnvSource, chk schema.CheckSpec) CheckResult {
		t.Helper()
		sent = ""
		chk.ID = "c"
		if src != nil {
			chk.EnvFrom = []schema.EnvSource{*src}
		}
		q := schema.Question{ID: "q", Type: "lab", Weight: 1, Grading: &schema.QuestionGrading{Checks: []schema.CheckSpec{chk}}}
		rep := Grade(sandbox.WithPolicy(context.Background(), policy), Options{
			Pack:    &schema.Scenario{Questions: []schema.Question{q}},
			Driver:  &mockExecDriver{},
			Targets: local,
			Runtime: engine.RuntimeContext{Session: map[string]any{"workspace": policy.Workspace}},
		})
		return rep.Questions[0].Checks[0]
	}
	post := schema.CheckSpec{Probe: "http", Method: "POST", URL: srv.URL, Body: "${{ .vars.K }}", Assert: map[string]any{"status": 200}}
	up := "${{ .session.workspace }}/../../../../.ssh/id_test"

	if res := grade(policy, &schema.EnvSource{Type: "file", Where: "host", Path: "${{ .session.workspace }}/mine", As: "K"}, post); !res.Passed || sent != "MINE" {
		t.Errorf("a file of the lab: %+v, sent %q", res, sent)
	}
	for name, src := range map[string]schema.EnvSource{
		"out of the workspace":     {Type: "file", Where: "host", Path: up, As: "K"},
		"from the editor's folder": {Type: "file", Where: "target", Target: "here", Path: ".ssh/id_test", As: "K"},
		"a full path":              {Type: "file", Where: "host", Path: secret, As: "K"},
		"an environment variable":  {Type: "host_env", Names: []string{"URUMI_TEST_TOKEN"}, As: "K"},
	} {
		if res := grade(policy, &src, post); res.Status != CheckStatusError || sent != "" {
			t.Errorf("%s: status %s, sent %q; want it refused", name, res.Status, sent)
		}
	}
	// An optional file outside the lab isn't read, and the result doesn't tell that it exists.
	fixed := schema.CheckSpec{Probe: "http", Method: "POST", URL: srv.URL, Body: "x", Assert: map[string]any{"status": 200}}
	for name, path := range map[string]string{"exists": up, "missing": "${{ .session.workspace }}/../../../../.ssh/none"} {
		src := &schema.EnvSource{Type: "file", Where: "host", Path: path, As: "K", Optional: true}
		if res := grade(policy, src, fixed); !res.Passed || sent != "x" {
			t.Errorf("an optional file that %s: %+v, sent %q; want the check to run without it", name, res, sent)
		}
		if grade(policy, src, post); strings.Contains(sent, "CANARY") {
			t.Errorf("an optional file that %s was read: sent %q", name, sent)
		}
	}
	for name, chk := range map[string]schema.CheckSpec{
		"file":           {Probe: "file", Path: up},
		"file, relative": {Probe: "file", Target: "here", Path: ".ssh/id_test"},
		"http":           {Probe: "http", URL: "http://example.com/"},
		"port":           {Probe: "port", Host: "example.com", Port: 80},
		"dns":            {Probe: "dns", Name: "canary.example.com"},
		"env":            {Probe: "env", Name: "URUMI_TEST_TOKEN"},
	} {
		chk.Assert = map[string]any{"exists": true}
		if res := grade(policy, nil, chk); res.Status != CheckStatusError || !strings.Contains(res.Error, "agreed") && !strings.Contains(res.Error, sandbox.ErrNotAllowed.Error()) {
			t.Errorf("%s: %+v; want it refused", name, res)
		}
	}

	policy.Allow.Checks = &sandbox.CheckAccess{Files: []string{secret}, Env: []string{"URUMI_TEST_TOKEN"}}
	if res := grade(policy, &schema.EnvSource{Type: "file", Where: "host", Path: secret, As: "K"}, post); !res.Passed || sent != "CANARY" {
		t.Errorf("a file that people agreed to: %+v, sent %q", res, sent)
	}
}
