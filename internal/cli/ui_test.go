package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"testing/fstest"
	"time"

	intdriver "github.com/Ranjandas/urumi/internal/driver"
	"github.com/Ranjandas/urumi/internal/engine"
	"github.com/Ranjandas/urumi/internal/server"
	"github.com/Ranjandas/urumi/internal/store"
	pkgdriver "github.com/Ranjandas/urumi/pkg/driver"
)

func TestReportUnfinishedSessionsDoesNotMutate(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "urumi.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer st.Close()

	rows := []store.SessionRecord{
		{ID: "sess-active", PackID: "p1", PackVersion: "1.0.0", Profile: "exec", Driver: "exec", Mode: "strict", State: string(engine.StateActive)},
		{ID: "sess-orphan", PackID: "p2", PackVersion: "1.0.0", Profile: "docker", Driver: "docker-compose", Mode: "strict", State: string(engine.StateOrphaned)},
		{ID: "sess-done", PackID: "p3", PackVersion: "1.0.0", Profile: "exec", Driver: "exec", Mode: "strict", State: string(engine.StateCompleted)},
		{ID: "sess-abandoned", PackID: "p4", PackVersion: "1.0.0", Profile: "exec", Driver: "exec", Mode: "strict", State: string(engine.StateAbandoned)},
		{ID: "sess-kept", PackID: "p5", PackVersion: "1.0.0", Profile: "exec", Driver: "exec", Mode: "practice", State: string(engine.StateKept)},
	}
	for i := range rows {
		if err := st.CreateSession(ctx, &rows[i]); err != nil {
			t.Fatalf("CreateSession %s: %v", rows[i].ID, err)
		}
	}

	var buf bytes.Buffer
	if err := reportUnfinishedSessions(ctx, st, &buf); err != nil {
		t.Fatalf("reportUnfinishedSessions: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, "2 unfinished session(s)") {
		t.Fatalf("expected 2 unfinished session count, got %q", out)
	}
	if !strings.Contains(out, "sess-active") || !strings.Contains(out, "sess-orphan") {
		t.Fatalf("expected unfinished session IDs in notice, got %q", out)
	}
	if strings.Contains(out, "sess-done") || strings.Contains(out, "sess-abandoned") {
		t.Fatalf("did not expect terminal session IDs in notice, got %q", out)
	}
	if !strings.Contains(out, "urumi cleanup --dry-run") || !strings.Contains(out, "urumi cleanup") {
		t.Fatalf("expected urumi cleanup hint in notice, got %q", out)
	}

	if !strings.Contains(out, "1 lab(s) you chose to keep") || !strings.Contains(out, "urumi cleanup --include-kept") {
		t.Fatalf("expected a separate notice for the kept lab, got %q", out)
	}

	// Sessions must remain untouched.
	for _, id := range []string{"sess-active", "sess-orphan"} {
		rec, err := st.GetSession(ctx, id)
		if err != nil {
			t.Fatalf("GetSession %s: %v", id, err)
		}
		if id == "sess-active" && rec.State != string(engine.StateActive) {
			t.Fatalf("expected sess-active untouched, got %s", rec.State)
		}
		if id == "sess-orphan" && rec.State != string(engine.StateOrphaned) {
			t.Fatalf("expected sess-orphan untouched, got %s", rec.State)
		}
	}
}

type blockingTeardownDriver struct {
	started chan struct{}
	unblock chan struct{}
}

func (d *blockingTeardownDriver) Metadata(context.Context) (pkgdriver.DriverMetadata, error) {
	return pkgdriver.DriverMetadata{Name: "blocking", Version: "1.0.0", Builtin: true}, nil
}

func (d *blockingTeardownDriver) Preflight(context.Context, pkgdriver.DriverConfig) ([]pkgdriver.PreflightResult, error) {
	return nil, nil
}

func (d *blockingTeardownDriver) Provision(_ context.Context, _ pkgdriver.SessionContext, cfg pkgdriver.DriverConfig, _ pkgdriver.LogSink) (*pkgdriver.ProvisionResult, error) {
	targets := make(map[string]pkgdriver.TargetEndpoint, len(cfg.Targets))
	for _, spec := range cfg.Targets {
		targets[spec.ID] = pkgdriver.TargetEndpoint{
			ID:           spec.ID,
			Label:        spec.Label,
			Default:      spec.Default,
			Host:         "127.0.0.1",
			Transport:    spec.Transport,
			Capabilities: spec.Capabilities,
		}
	}
	return &pkgdriver.ProvisionResult{Targets: targets}, nil
}

func (d *blockingTeardownDriver) Status(context.Context, pkgdriver.SessionContext) (*pkgdriver.EnvironmentStatus, error) {
	return &pkgdriver.EnvironmentStatus{Ready: true, Phase: "ready"}, nil
}

func (d *blockingTeardownDriver) Targets(context.Context, pkgdriver.SessionContext) ([]pkgdriver.TargetEndpoint, error) {
	return nil, nil
}

func (d *blockingTeardownDriver) Exec(context.Context, pkgdriver.TargetEndpoint, pkgdriver.ExecRequest) (*pkgdriver.ExecResult, error) {
	return &pkgdriver.ExecResult{}, nil
}

func (d *blockingTeardownDriver) OpenPTY(context.Context, pkgdriver.TargetEndpoint, pkgdriver.PTYOptions) (pkgdriver.PTYSession, error) {
	return nil, errors.New("not implemented")
}

func (d *blockingTeardownDriver) FileSystem(context.Context, pkgdriver.TargetEndpoint) (pkgdriver.TargetFS, error) {
	return nil, errors.New("not implemented")
}

func (d *blockingTeardownDriver) Teardown(ctx context.Context, _ pkgdriver.SessionContext, _ pkgdriver.LogSink) error {
	select {
	case <-d.started:
	default:
		close(d.started)
	}
	select {
	case <-d.unblock:
	case <-ctx.Done():
		return ctx.Err()
	}
	return nil
}

func (d *blockingTeardownDriver) DiscoverOrphans(context.Context) ([]pkgdriver.OrphanResource, error) {
	return nil, nil
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// startSlowLab starts a server with one lab whose removal blocks until its context ends.
func startSlowLab(t *testing.T) (*server.Server, *store.Store, *blockingTeardownDriver, string) {
	t.Helper()
	tmp := t.TempDir()
	st, err := store.Open(filepath.Join(tmp, "urumi.db"))
	if err != nil {
		t.Fatalf("store: %v", err)
	}
	t.Cleanup(func() { st.Close() })

	packDir := filepath.Join(tmp, "packs", "slow-pack")
	if err := os.MkdirAll(filepath.Join(packDir, "prompts"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(packDir, "INFRA.md"), []byte("# Slow"), 0o644)
	_ = os.WriteFile(filepath.Join(packDir, "prompts", "q01.md"), []byte("Q"), 0o644)
	_ = os.WriteFile(filepath.Join(packDir, "urumi.yaml"), []byte(`apiVersion: urumi.dev/v1beta1
kind: Scenario
metadata:
  id: slow-pack
  title: Slow Pack
  version: "1.0.0"
  difficulty: foundational
  authors: [{ name: Urumi }]
  license: MIT
settings:
  duration: 10m
  passingScore: 70
  modes: { strict: { enabled: true } }
domains: [{ id: core, title: Core }]
infrastructure:
  defaultProfile: blocking
  profiles:
    blocking:
      driver: blocking
      topologyFile: ./INFRA.md
      targets:
        - id: host
          label: Host
          default: true
          transport: { type: local-pty, shell: ["/bin/sh"] }
          capabilities: { terminal: true }
questions:
  - id: q01
    type: single_choice
    domain: core
    title: Q1
    weight: 100
    promptFile: prompts/q01.md
    options: [{ id: a, text: A }, { id: b, text: B }]
    answer: { correct: ["a"] }
`), 0o644)

	slowDrv := &blockingTeardownDriver{
		started: make(chan struct{}),
		unblock: make(chan struct{}),
	}
	t.Cleanup(func() { close(slowDrv.unblock) })
	reg := pkgdriver.NewRegistry()
	_ = reg.Register(slowDrv)

	srv, err := server.New(server.Config{
		Addr:     "127.0.0.1:0",
		Store:    st,
		Drivers:  reg,
		PackDirs: []string{filepath.Join(tmp, "packs")},
		StateDir: filepath.Join(tmp, "sessions"),
		UIFS:     fstest.MapFS{"index.html": {Data: []byte("<html></html>")}},
	})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	baseURL, err := srv.Start(context.Background())
	if err != nil {
		t.Fatalf("server.Start: %v", err)
	}

	req, _ := http.NewRequest(http.MethodPost, baseURL+"/api/sessions", strings.NewReader(`{"packId":"slow-pack","profile":"blocking","mode":"strict","trustSource":true}`))
	req.Header.Set("Authorization", "Bearer "+srv.Token())
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	var out struct {
		Session struct {
			ID string `json:"id"`
		} `json:"session"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	resp.Body.Close()
	return srv, st, slowDrv, out.Session.ID
}

func TestRunUIServerTwoStageCtrlC(t *testing.T) {
	ctx := context.Background()

	// Case 1: Single Ctrl+C tears down active smoke-local lab and marks it abandoned.
	tmp1 := t.TempDir()
	st1, err := store.Open(filepath.Join(tmp1, "urumi.db"))
	if err != nil {
		t.Fatalf("store1: %v", err)
	}
	defer st1.Close()

	reg1 := pkgdriver.NewRegistry()
	_ = reg1.Register(intdriver.NewExecDriver())
	srv1, err := server.New(server.Config{
		Addr:     "127.0.0.1:0",
		Store:    st1,
		Drivers:  reg1,
		PackDirs: []string{filepath.Join("..", "..", "packs")},
		StateDir: filepath.Join(tmp1, "sessions"),
		UIFS:     fstest.MapFS{"index.html": {Data: []byte("<html></html>")}},
	})
	if err != nil {
		t.Fatalf("server1.New: %v", err)
	}
	baseURL1, err := srv1.Start(context.Background())
	if err != nil {
		t.Fatalf("server1.Start: %v", err)
	}

	req, _ := http.NewRequest(http.MethodPost, baseURL1+"/api/sessions", strings.NewReader(`{"packId":"smoke-local","profile":"exec","mode":"strict","trustSource":true}`))
	req.Header.Set("Authorization", "Bearer "+srv1.Token())
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("create session1: %v", err)
	}
	var out1 struct {
		Session struct {
			ID string `json:"id"`
		} `json:"session"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&out1)
	resp.Body.Close()

	sig1 := make(chan os.Signal, 2)
	var buf1 bytes.Buffer
	done1 := make(chan error, 1)
	go func() {
		done1 <- runUIServer(srv1, sig1, &buf1, testShutdownOptions)
	}()

	sig1 <- syscall.SIGINT
	if err := <-done1; err != nil {
		t.Fatalf("runUIServer single Ctrl+C err=%v", err)
	}
	rec1, err := st1.GetSession(ctx, out1.Session.ID)
	if err != nil || rec1.State != string(engine.StateAbandoned) {
		t.Fatalf("expected abandoned state after single Ctrl+C, got %+v err=%v", rec1, err)
	}
	wd1 := engine.SessionWorkspaceDir(filepath.Join(tmp1, "sessions", out1.Session.ID))
	if _, err := os.Stat(wd1); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected smoke workdir removed on first Ctrl+C, err=%v", err)
	}

	// Case 2: Second Ctrl+C during slow teardown exits immediately and marks session orphaned.
	srv2, st2, slowDrv, sid2 := startSlowLab(t)

	sig2 := make(chan os.Signal, 2)
	var buf2 syncBuffer
	done2 := make(chan error, 1)
	go func() {
		done2 <- runUIServer(srv2, sig2, &buf2, testShutdownOptions)
	}()

	sig2 <- syscall.SIGINT
	select {
	case <-slowDrv.started:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for slow teardown to start on first Ctrl+C")
	}

	sig2 <- syscall.SIGINT
	select {
	case err := <-done2:
		if err != nil {
			t.Fatalf("runUIServer second Ctrl+C err=%v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("expected runUIServer to exit immediately on second Ctrl+C")
	}

	rec2, err := st2.GetSession(ctx, sid2)
	if err != nil || rec2.State != string(engine.StateOrphaned) {
		t.Fatalf("expected orphaned state after second Ctrl+C, got %+v err=%v", rec2, err)
	}
	checkLastMessage(t, buf2.String(), sid2)
}

var testShutdownOptions = shutdownOptions{Local: 10 * time.Second, Slow: 10 * time.Second, Cleanup: "urumi cleanup"}

// checkLastMessage checks that the output ends with the lab that is left and the command that removes it.
func checkLastMessage(t *testing.T, out, sessionID string) {
	t.Helper()
	i := strings.Index(out, "may still be running")
	if i < 0 || !strings.Contains(out[i:], sessionID) || !strings.HasSuffix(out, "run:\n  urumi cleanup\n") {
		t.Errorf("the last message should name lab %s and the cleanup command:\n%s", sessionID, out)
	}
}

// An open tab holds an event stream, which must not use up the time for removing labs.
func TestRunUIServerNamesLabsItCouldNotRemoveInTime(t *testing.T) {
	srv, st, drv, sid := startSlowLab(t)

	req, _ := http.NewRequest(http.MethodGet, srv.BaseURL()+"/api/sessions/"+sid+"/events", nil)
	req.Header.Set("Authorization", "Bearer "+srv.Token())
	stream, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("open event stream: %v", err)
	}
	defer stream.Body.Close()
	if _, err := stream.Body.Read(make([]byte, 1)); err != nil {
		t.Fatalf("read event stream: %v", err)
	}

	sig := make(chan os.Signal, 2)
	var buf syncBuffer
	done := make(chan error, 1)
	start := time.Now()
	go func() {
		// The driver is not one that runs on this computer, so it gets the longer limit.
		done <- runUIServer(srv, sig, &buf, shutdownOptions{Local: time.Millisecond, Slow: 3 * time.Second, Cleanup: "urumi cleanup"})
	}()
	sig <- syscall.SIGINT
	select {
	case <-drv.started:
	case <-time.After(10 * time.Second):
		t.Fatalf("the lab's removal never started:\n%s", buf.String())
	}
	if waited := time.Since(start); waited > 1500*time.Millisecond {
		t.Errorf("the open stream delayed the removal by %s", waited)
	}
	if err := <-done; err != nil {
		t.Fatalf("runUIServer: %v", err)
	}
	if rec, err := st.GetSession(context.Background(), sid); err != nil || rec.State != string(engine.StateOrphaned) {
		t.Errorf("session = %+v, %v, want orphaned", rec, err)
	}
	checkLastMessage(t, buf.String(), sid)
}

func TestShutdownOptionsKeepTheDatabase(t *testing.T) {
	if got := newShutdownOptions("/x/urumi.db", false).Cleanup; got != "urumi cleanup" {
		t.Errorf("cleanup = %q", got)
	}
	if got := newShutdownOptions("/my labs/u.db", true).Cleanup; got != `urumi cleanup --db "/my labs/u.db"` {
		t.Errorf("cleanup = %q", got)
	}
}

func TestBrowserCommandHidesTheSignInCode(t *testing.T) {
	const url = "http://127.0.0.1:1/#boot=abc"
	cmd := browserCommand("darwin", url)
	if strings.Contains(strings.Join(cmd.Args, " "), "abc") {
		t.Errorf("the sign-in code is in the arguments: %v", cmd.Args)
	}
	if in, err := io.ReadAll(cmd.Stdin); err != nil || string(in) != "open location \""+url+"\"\n" {
		t.Errorf("script = %q, %v", in, err)
	}
}
