package server

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Ranjandas/urumi/internal/applog"
	"github.com/Ranjandas/urumi/internal/engine"
	"github.com/Ranjandas/urumi/pkg/driver"
)

func openTestLog(t *testing.T) (read func() string) {
	t.Helper()
	l, err := applog.Open(filepath.Join(t.TempDir(), "logs"), true, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	return func() string {
		b, err := os.ReadFile(l.Path())
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
}

// The log tells what went wrong in a session, and nothing that is secret or that the person wrote.
func TestLogHasErrorsButNoSecrets(t *testing.T) {
	packs, _ := slowPackDir(t, "0")
	const secret = "vault-root-secret-42"
	t.Setenv("URUMI_LOG_TEST_SECRET", secret)
	yamlPath := filepath.Join(packs, "slow", "urumi.yaml")
	raw, err := os.ReadFile(yamlPath)
	if err != nil {
		t.Fatal(err)
	}
	yaml := strings.Replace(string(raw), "questions:\n", `grading:
  envFrom:
    - { type: host_env, names: ["URUMI_LOG_TEST_SECRET"], as: LAB_SECRET, secret: true }
questions:
`, 1) + `        - id: broken
          probe: file
          where: host
          weight: 1
          path: "/nowhere/near/the/lab"
          assert: { exists: true }
          envFrom:
            - { type: host_env, names: ["URUMI_LOG_TEST_MISSING"], as: MISSING }
`
	if err := os.WriteFile(yamlPath, []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}
	down := "#!/bin/sh\necho 'stuck with " + secret + "' >&2\nexit 1\n"
	if err := os.WriteFile(filepath.Join(packs, "slow", "down.sh"), []byte(down), 0o755); err != nil {
		t.Fatal(err)
	}

	read := openTestLog(t)
	srv, baseURL, _ := newTestServer(t, []string{packs})
	sid := startSlowSession(t, srv, baseURL)
	answer := `{"textAnswer":"my-own-answer","notes":"my-own-note"}`
	if status, raw := apiCall(t, srv.Token(), "PUT", baseURL+"/api/sessions/"+sid+"/answers/q1", answer); status != http.StatusOK {
		t.Fatalf("answer = %d %s", status, raw)
	}
	if status, raw := apiCall(t, srv.Token(), "POST", baseURL+"/api/sessions/"+sid+"/submit", "{}"); status != http.StatusOK {
		t.Fatalf("submit = %d %s", status, raw)
	}

	got := read()
	for _, want := range []string{
		`msg="session created" session=` + sid,
		"session=" + sid + " from=active to=grading",
		`msg="a check could not run" session=` + sid + " question=q1 check=broken",
		"session=" + sid + " from=cleaning_up to=orphaned",
		"stuck with [REDACTED]",
	} {
		if n := strings.Count(got, want); n != 1 {
			t.Errorf("the log has %q %d times, want 1", want, n)
		}
	}
	for _, bad := range []string{secret, "my-own-answer", "my-own-note", srv.Token()} {
		if strings.Contains(got, bad) {
			t.Errorf("the log has %q", bad)
		}
	}
	if t.Failed() {
		t.Log(got)
	}
}

type crashingBuild struct{ driver.Driver }

func (crashingBuild) Provision(context.Context, driver.SessionContext, driver.DriverConfig, driver.LogSink) (*driver.ProvisionResult, error) {
	panic("boom")
}

func TestCrashWhileBuildingALabIsContained(t *testing.T) {
	packs, log := slowPackDir(t, "0")
	read := openTestLog(t)
	srv, baseURL, _ := newTestServer(t, []string{packs})
	real, ok := srv.drivers.Get("exec")
	if !ok {
		t.Fatal("no exec driver")
	}
	srv.drivers = driver.NewRegistry()
	if err := srv.drivers.Register(crashingBuild{real}); err != nil {
		t.Fatal(err)
	}

	// Async, as the page does it: nothing else would catch the crash.
	status, raw := apiCall(t, srv.Token(), "POST", baseURL+"/api/sessions", `{"packId":"slow","mode":"strict","async":true}`)
	if status != http.StatusAccepted {
		t.Fatalf("create = %d %s", status, raw)
	}
	sid := strings.Split(strings.SplitN(string(raw), `"id":"sess-`, 2)[1], `"`)[0]
	waitForState(t, srv, "sess-"+sid, engine.StateFailed)
	if rec := sessionInDetail(t, srv, baseURL, "sess-"+sid); !strings.Contains(rec.ErrorMessage, "boom") {
		t.Errorf("session after a crash = %+v", rec)
	}
	if downs := countEvents(t, log, "down"); downs != 1 {
		t.Errorf("ran %d teardowns, want 1", downs)
	}
	if got := read(); !strings.Contains(got, "msg=crash") || !strings.Contains(got, "crashingBuild") {
		t.Errorf("the log doesn't say where it crashed: %s", got)
	}
}
