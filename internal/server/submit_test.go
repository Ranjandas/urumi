package server

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Ranjandas/urumi/internal/engine"
	"github.com/Ranjandas/urumi/internal/supervisor"
	"github.com/Ranjandas/urumi/pkg/driver"
)

// slowPackDir writes a pack whose single check takes checkSeconds and passes only while the lab is up.
func slowPackDir(t *testing.T, checkSeconds string) (packs, log string) {
	t.Helper()
	if os.PathSeparator == '\\' {
		t.Skip("uses sh scripts")
	}
	packs = t.TempDir()
	log = filepath.Join(packs, "events.log")
	files := map[string]string{
		"urumi.yaml": `apiVersion: urumi.dev/v1beta1
kind: Scenario
metadata:
  id: slow
  title: Slow check
  version: "1.0.0"
settings:
  duration: "10m"
  passingScore: 100
infrastructure:
  defaultProfile: exec
  profiles:
    exec:
      driver: exec
      config:
        up: ./up.sh
        down: ./down.sh
      targets:
        - id: local
          label: Local
          default: true
          transport:
            type: local-pty
            shell: ["/bin/sh"]
          capabilities:
            terminal: true
            editor:
              enabled: true
              rootPath: "${{ .session.workspace }}"
questions:
  - id: q1
    type: lab
    title: Lab
    weight: 100
    promptFile: q1.md
    grading:
      timeout: 30s
      checks:
        - id: c1
          probe: command
          where: host
          weight: 100
          cmd: "echo check >> ` + log + `; sleep ` + checkSeconds + `; test -f ` + packs + `/up"
          assert:
            exit_code: { eq: 0 }
`,
		"q1.md":   "Do it.\n",
		"up.sh":   "#!/bin/sh\ntouch " + packs + "/up\necho '{\"targets\":[{\"id\":\"local\",\"transport\":{\"type\":\"local\"}}]}'\n",
		"down.sh": "#!/bin/sh\nrm -f " + packs + "/up\necho down >> " + log + "\n",
	}
	if err := os.MkdirAll(filepath.Join(packs, "slow"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(packs, "slow", name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return packs, log
}

func startSlowSession(t *testing.T, srv *Server, baseURL string) string {
	t.Helper()
	status, raw := apiCall(t, srv.Token(), "POST", baseURL+"/api/sessions", `{"packId":"slow","mode":"strict"}`)
	if status != http.StatusCreated {
		t.Fatalf("create session = %d %s", status, raw)
	}
	var out struct {
		Session struct {
			ID string `json:"id"`
		} `json:"session"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	waitForState(t, srv, out.Session.ID, engine.StateActive)
	return out.Session.ID
}

func waitForState(t *testing.T, srv *Server, id string, want engine.SessionState) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		rec, err := srv.store.GetSession(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		if rec.State == string(want) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("session is %q (%s), want %q", rec.State, rec.ErrorMessage, want)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func countEvents(t *testing.T, log, event string) int {
	t.Helper()
	raw, err := os.ReadFile(log)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	return strings.Count(string(raw), event+"\n")
}

func TestConcurrentSubmitsShareOneResult(t *testing.T) {
	packs, log := slowPackDir(t, "1")
	srv, baseURL, _ := newTestServer(t, []string{packs})
	sid := startSlowSession(t, srv, baseURL)

	var wg sync.WaitGroup
	for i := range 3 {
		wg.Go(func() {
			time.Sleep(time.Duration(i) * 300 * time.Millisecond)
			if status, raw := apiCall(t, srv.Token(), "POST", baseURL+"/api/sessions/"+sid+"/submit", "{}"); status != http.StatusOK {
				t.Errorf("submit %d = %d %s", i, status, raw)
			}
		})
	}
	wg.Wait()

	rep, err := srv.store.GetReport(t.Context(), sid)
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Passed || rep.Percentage != 100 {
		t.Errorf("report passed=%v percentage=%v, want a full score", rep.Passed, rep.Percentage)
	}
	if checks, downs := countEvents(t, log, "check"), countEvents(t, log, "down"); checks != 1 || downs != 1 {
		t.Errorf("ran %d checks and %d teardowns, want one of each", checks, downs)
	}
}

func TestSubmitFinishesAfterClientDisconnects(t *testing.T) {
	packs, log := slowPackDir(t, "1")
	srv, baseURL, _ := newTestServer(t, []string{packs})
	sid := startSlowSession(t, srv, baseURL)

	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/api/sessions/"+sid+"/submit", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+srv.Token())
	if res, err := http.DefaultClient.Do(req); err == nil {
		res.Body.Close()
		t.Fatal("the request finished before the client disconnected")
	}

	waitForState(t, srv, sid, engine.StateCompleted)
	if rep, err := srv.store.GetReport(t.Context(), sid); err != nil || !rep.Passed {
		t.Errorf("report = %+v, %v, want a passing report", rep, err)
	}
	if downs := countEvents(t, log, "down"); downs != 1 {
		t.Errorf("ran %d teardowns, want 1", downs)
	}
}

func TestGradingDeadlineKeepsLabForAnotherSubmit(t *testing.T) {
	packs, log := slowPackDir(t, "1")
	srv, baseURL, _ := newTestServer(t, []string{packs})
	sid := startSlowSession(t, srv, baseURL)

	srv.gradeTimeout = 200 * time.Millisecond
	if status, raw := apiCall(t, srv.Token(), "POST", baseURL+"/api/sessions/"+sid+"/submit", "{}"); status != http.StatusInternalServerError {
		t.Fatalf("submit past the deadline = %d %s, want 500", status, raw)
	}
	if _, err := srv.store.GetReport(t.Context(), sid); err == nil {
		t.Error("saved a report for grading that did not finish")
	}
	if downs := countEvents(t, log, "down"); downs != 0 {
		t.Errorf("tore the lab down %d times before it was graded", downs)
	}

	// The page and the Library both offer another try, also after a reload.
	if failed := sessionInDetail(t, srv, baseURL, sid); failed.State != "grading" || failed.ErrorMessage == "" || !failed.Interrupted || failed.Report != nil {
		t.Errorf("session after failed grading = %+v", failed)
	}
	if got := firstEvent(t, srv, baseURL, sid, "timer"); !strings.Contains(got, `"state":"grading"`) {
		t.Errorf("the clock of a submitted session says %s", got)
	}

	events, unsubscribe := srv.subscribe(sid)
	defer unsubscribe()
	srv.gradeTimeout = 0
	if status, raw := apiCall(t, srv.Token(), "POST", baseURL+"/api/sessions/"+sid+"/submit", "{}"); status != http.StatusOK {
		t.Fatalf("second submit = %d %s", status, raw)
	}
	if rep, err := srv.store.GetReport(t.Context(), sid); err != nil || !rep.Passed {
		t.Errorf("report = %+v, %v, want a passing report", rep, err)
	}
	if ev := <-events; ev.event != "state" || strings.Contains(ev.data, "errorMessage") || !strings.Contains(ev.data, `"grading"`) {
		t.Errorf("first event of another try = %+v, want grading without the old error", ev)
	}
}

// sessionInDetail returns the session as the workbench loads it.
func sessionInDetail(t *testing.T, srv *Server, baseURL, sid string) sessionListItem {
	t.Helper()
	status, raw := apiCall(t, srv.Token(), "GET", baseURL+"/api/sessions/"+sid, "")
	if status != http.StatusOK {
		t.Fatalf("get session = %d %s", status, raw)
	}
	var out struct {
		Session sessionListItem `json:"session"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out.Session
}

// firstEvent connects to a session's events and returns the data of the first one with this name.
func firstEvent(t *testing.T, srv *Server, baseURL, sid, name string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/api/sessions/"+sid+"/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+srv.Token())
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	found := false
	for lines := bufio.NewScanner(res.Body); lines.Scan(); {
		if data, ok := strings.CutPrefix(lines.Text(), "data: "); ok && found {
			return data
		}
		found = lines.Text() == "event: "+name
	}
	t.Fatalf("no %q event", name)
	return ""
}

func TestFailedTeardownAfterGradingKeepsTheReport(t *testing.T) {
	packs, _ := slowPackDir(t, "0")
	srv, baseURL, _ := newTestServer(t, []string{packs})
	sid := startSlowSession(t, srv, baseURL)
	down := filepath.Join(packs, "slow", "down.sh")
	if err := os.WriteFile(down, []byte("#!/bin/sh\necho stuck >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	events, unsubscribe := srv.subscribe(sid)
	defer unsubscribe()
	if status, raw := apiCall(t, srv.Token(), "POST", baseURL+"/api/sessions/"+sid+"/submit", "{}"); status != http.StatusOK {
		t.Fatalf("submit = %d %s", status, raw)
	}

	var states []string
	var last struct{ State, ErrorMessage string }
	for last.State != "orphaned" {
		select {
		case ev := <-events:
			if ev.event != "state" {
				continue
			}
			if err := json.Unmarshal([]byte(ev.data), &last); err != nil {
				t.Fatal(err)
			}
			states = append(states, last.State)
		case <-time.After(5 * time.Second):
			t.Fatalf("states sent to the page = %v, want the last one to be orphaned", states)
		}
	}
	if last.ErrorMessage == "" {
		t.Error("the page is not told why the lab could not be removed")
	}

	// A reload finds the same thing, with the report.
	rec := sessionInDetail(t, srv, baseURL, sid)
	if rec.State != "orphaned" || rec.ErrorMessage != last.ErrorMessage || rec.Report == nil || !rec.Report.Passed {
		t.Errorf("session after failed teardown = %+v", rec)
	}
	if got := firstEvent(t, srv, baseURL, sid, "state"); !strings.Contains(got, `"orphaned"`) {
		t.Errorf("first event after a reload = %s", got)
	}

	if err := os.WriteFile(down, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if status, raw := apiCall(t, srv.Token(), "POST", baseURL+"/api/sessions/"+sid+"/cancel", "{}"); status != http.StatusOK {
		t.Fatalf("remove the lab = %d %s", status, raw)
	}
	if rec := sessionInDetail(t, srv, baseURL, sid); rec.State != "completed" || rec.Report == nil {
		t.Errorf("session after its lab was removed = %+v", rec)
	}
}

func TestCancelTwiceTearsDownOnce(t *testing.T) {
	packs, log := slowPackDir(t, "0")
	srv, baseURL, _ := newTestServer(t, []string{packs})
	sid := startSlowSession(t, srv, baseURL)

	const n = 5
	errs := make(chan error, n)
	for range n {
		go func() {
			rec, err := srv.cancelSession(context.Background(), sid)
			if err == nil && rec.State != string(engine.StateCompleted) {
				err = fmt.Errorf("state %q", rec.State)
			}
			errs <- err
		}()
	}
	for range n {
		if err := <-errs; err != nil {
			t.Errorf("cancel: %v", err)
		}
	}
	if downs := countEvents(t, log, "down"); downs != 1 {
		t.Errorf("ran %d teardowns, want 1", downs)
	}
}

func TestCancelWhileGradingTearsDownOnce(t *testing.T) {
	packs, log := slowPackDir(t, "5")
	srv, baseURL, _ := newTestServer(t, []string{packs})
	sid := startSlowSession(t, srv, baseURL)

	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = srv.finalizeSession(context.Background(), sid, false)
	}()
	waitForState(t, srv, sid, engine.StateGrading)
	if _, err := srv.cancelSession(t.Context(), sid); err != nil {
		t.Fatal(err)
	}
	<-done
	waitForState(t, srv, sid, engine.StateCompleted)
	if downs := countEvents(t, log, "down"); downs != 1 {
		t.Errorf("ran %d teardowns, want 1", downs)
	}
}

func TestFailedBuildTearsDownOnce(t *testing.T) {
	for _, tc := range []struct {
		name, up, targets, q1md, down string
		want                          engine.SessionState
	}{
		{name: "provision error", up: "#!/bin/sh\nexit 1\n", want: engine.StateFailed},
		{name: "targets parse error", targets: "#!/bin/sh\necho '{\"targets\":'\n", want: engine.StateFailed},
		{name: "render error", q1md: "Missing ${{ .outputs.does_not_exist }}\n", want: engine.StateFailed},
		{name: "teardown error", up: "#!/bin/sh\nexit 1\n", down: "exit 1\n", want: engine.StateOrphaned},
	} {
		t.Run(tc.name, func(t *testing.T) {
			packs, log := slowPackDir(t, "0")
			dir := filepath.Join(packs, "slow")
			if tc.up != "" {
				if err := os.WriteFile(filepath.Join(dir, "up.sh"), []byte(tc.up), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			if tc.targets != "" {
				yamlPath := filepath.Join(dir, "urumi.yaml")
				rawYAML, err := os.ReadFile(yamlPath)
				if err != nil {
					t.Fatal(err)
				}
				updatedYAML := strings.Replace(string(rawYAML), "        down: ./down.sh\n", "        down: ./down.sh\n        targets: ./targets.sh\n", 1)
				if err := os.WriteFile(yamlPath, []byte(updatedYAML), 0o644); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "targets.sh"), []byte(tc.targets), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			if tc.q1md != "" {
				if err := os.WriteFile(filepath.Join(dir, "q1.md"), []byte(tc.q1md), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(filepath.Join(dir, "down.sh"), []byte("#!/bin/sh\necho down >> "+log+"\n"+tc.down), 0o755); err != nil {
				t.Fatal(err)
			}
			srv, baseURL, _ := newTestServer(t, []string{packs})
			if status, raw := apiCall(t, srv.Token(), "POST", baseURL+"/api/sessions", `{"packId":"slow","mode":"strict"}`); status != http.StatusUnprocessableEntity {
				t.Fatalf("create session = %d %s, want 422", status, raw)
			}
			sessions, err := srv.store.ListSessions(t.Context())
			if err != nil || len(sessions) != 1 {
				t.Fatalf("sessions = %v, %v", sessions, err)
			}
			if sessions[0].State != string(tc.want) {
				t.Errorf("state = %q (%s), want %q", sessions[0].State, sessions[0].ErrorMessage, tc.want)
			}
			if downs := countEvents(t, log, "down"); downs != 1 {
				t.Errorf("ran %d teardowns, want 1", downs)
			}
		})
	}
}

func TestCancelDuringBuildTearsDownOnce(t *testing.T) {
	packs, log := slowPackDir(t, "0")
	if err := os.WriteFile(filepath.Join(packs, "slow", "up.sh"), []byte("#!/bin/sh\necho up >> "+log+"\nexec sleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	srv, baseURL, _ := newTestServer(t, []string{packs})
	status, raw := apiCall(t, srv.Token(), "POST", baseURL+"/api/sessions", `{"packId":"slow","mode":"strict","async":true}`)
	if status != http.StatusAccepted {
		t.Fatalf("create session = %d %s", status, raw)
	}
	sessions, err := srv.store.ListSessions(t.Context())
	if err != nil || len(sessions) != 1 {
		t.Fatalf("sessions = %v, %v", sessions, err)
	}
	for deadline := time.Now().Add(10 * time.Second); countEvents(t, log, "up") == 0; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the build did not start")
		}
	}
	if _, err := srv.cancelSession(t.Context(), sessions[0].ID); err != nil {
		t.Fatal(err)
	}
	waitForState(t, srv, sessions[0].ID, engine.StateFailed)
	if downs := countEvents(t, log, "down"); downs != 1 {
		t.Errorf("ran %d teardowns, want 1", downs)
	}
}

func TestSessionStateLimitsAnswersAndLabAccess(t *testing.T) {
	packs, _ := slowPackDir(t, "0")
	srv, baseURL, _ := newTestServer(t, []string{packs})
	sid := startSlowSession(t, srv, baseURL)
	base := baseURL + "/api/sessions/" + sid
	call := func(what, method, url, body string, want int) {
		t.Helper()
		if status, raw := apiCall(t, srv.Token(), method, url, body); status != want {
			t.Errorf("%s = %d %s, want %d", what, status, raw, want)
		}
	}
	setState := func(state engine.SessionState) {
		t.Helper()
		if err := srv.store.UpdateSessionState(t.Context(), sid, string(state), "", nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	const answer = `{"textAnswer":"a"}`
	term, files := base+"/targets/local/terminals", base+"/targets/local/fs/list"

	call("answer to an unknown question", "PUT", base+"/answers/nope", answer, http.StatusNotFound)
	for _, tc := range []struct {
		state               engine.SessionState
		answer, term, files int
	}{
		{engine.StateActive, 200, 201, 200},
		{engine.StatePaused, 409, 409, 200},
		{engine.StateKept, 409, 201, 200},
		{engine.StateCompleted, 409, 409, 409},
		{engine.StateOrphaned, 409, 409, 409},
	} {
		setState(tc.state)
		call("answer while "+string(tc.state), "PUT", base+"/answers/q1", answer, tc.answer)
		call("terminal while "+string(tc.state), "POST", term, "{}", tc.term)
		call("files while "+string(tc.state), "GET", files, "", tc.files)
	}
}

func TestInterruptedSessions(t *testing.T) {
	packs, _ := slowPackDir(t, "0")
	srv, baseURL, _ := newTestServer(t, []string{packs})
	sid := startSlowSession(t, srv, baseURL)
	interrupted := func() bool {
		t.Helper()
		_, raw := apiCall(t, srv.Token(), "GET", baseURL+"/api/sessions", "")
		return strings.Contains(string(raw), `"interrupted":true`)
	}
	if interrupted() {
		t.Error("a running scenario is listed as interrupted")
	}

	// Forget the session, as a restarted server would.
	srv.mu.Lock()
	srv.sessions[sid].timer.Stop()
	delete(srv.sessions, sid)
	srv.mu.Unlock()
	if !interrupted() {
		t.Error("the scenario is not listed as interrupted after a restart")
	}

	// While another live process owns it, this one must leave it alone.
	rec, err := srv.store.GetSession(t.Context(), sid)
	if err != nil {
		t.Fatal(err)
	}
	parent := os.Getppid()
	start, ok, err := supervisor.ReadProcessStartTime(parent)
	if err != nil || !ok {
		t.Fatalf("read parent process: %v", err)
	}
	if err := srv.store.ClaimSession(t.Context(), rec, parent, start); err != nil {
		t.Fatal(err)
	}
	if interrupted() {
		t.Error("a scenario run by another process is offered here")
	}
	for _, action := range []string{"submit", "cancel"} {
		if status, raw := apiCall(t, srv.Token(), "POST", baseURL+"/api/sessions/"+sid+"/"+action, "{}"); status != http.StatusConflict {
			t.Errorf("%s of a scenario run by another process = %d %s, want 409", action, status, raw)
		}
	}

	if err := srv.store.ClaimSession(t.Context(), rec, 1<<30, "gone"); err != nil {
		t.Fatal(err)
	}
	if status, raw := apiCall(t, srv.Token(), "POST", baseURL+"/api/sessions/"+sid+"/submit", "{}"); status != http.StatusOK {
		t.Fatalf("submit after a restart = %d %s", status, raw)
	}
	if rep, err := srv.store.GetReport(t.Context(), sid); err != nil || !rep.Passed {
		t.Errorf("report = %+v, %v, want a passing report", rep, err)
	}
}

type crashingDriver struct{ driver.Driver }

func (crashingDriver) Teardown(context.Context, driver.SessionContext, driver.LogSink) error {
	panic("boom")
}

func TestCrashWhileFinishingASessionIsContained(t *testing.T) {
	packs, _ := slowPackDir(t, "0")
	srv, baseURL, _ := newTestServer(t, []string{packs})
	sid := startSlowSession(t, srv, baseURL)
	srv.mu.Lock()
	ls := srv.sessions[sid]
	real := ls.driver
	ls.driver = crashingDriver{real}
	srv.mu.Unlock()
	t.Cleanup(func() { _ = real.Teardown(context.Background(), ls.sessionCtx, nil) })

	// As the clock calls it, without an HTTP server that would catch the crash.
	if _, err := srv.finalizeSession(t.Context(), sid, false); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Errorf("err = %v", err)
	}
	rec := sessionInDetail(t, srv, baseURL, sid)
	if rec.State != "orphaned" || rec.Report == nil || !strings.Contains(rec.ErrorMessage, "boom") {
		t.Errorf("session after a crash = %+v", rec)
	}
	if srv.finalizeInProgress(sid) != nil {
		t.Error("the session still counts as being finished")
	}
}
