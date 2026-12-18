package engine

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/Ranjandas/urumi/internal/store"
	"github.com/Ranjandas/urumi/pkg/driver"
)

type stubOrphanDriver struct {
	name          string
	orphans       []driver.OrphanResource
	discoverErr   error
	teardownErr   error
	teardownCalls []string
}

func (s *stubOrphanDriver) Metadata(context.Context) (driver.DriverMetadata, error) {
	return driver.DriverMetadata{Name: s.name, Version: "1.0.0", Builtin: true}, nil
}

func (s *stubOrphanDriver) Preflight(context.Context, driver.DriverConfig) ([]driver.PreflightResult, error) {
	return nil, nil
}

func (s *stubOrphanDriver) Provision(context.Context, driver.SessionContext, driver.DriverConfig, driver.LogSink) (*driver.ProvisionResult, error) {
	return &driver.ProvisionResult{}, nil
}

func (s *stubOrphanDriver) Status(context.Context, driver.SessionContext) (*driver.EnvironmentStatus, error) {
	return &driver.EnvironmentStatus{Ready: true, Phase: "ready"}, nil
}

func (s *stubOrphanDriver) Targets(context.Context, driver.SessionContext) ([]driver.TargetEndpoint, error) {
	return nil, nil
}

func (s *stubOrphanDriver) Exec(context.Context, driver.TargetEndpoint, driver.ExecRequest) (*driver.ExecResult, error) {
	return &driver.ExecResult{}, nil
}

func (s *stubOrphanDriver) OpenPTY(context.Context, driver.TargetEndpoint, driver.PTYOptions) (driver.PTYSession, error) {
	return nil, errors.New("not implemented")
}

func (s *stubOrphanDriver) FileSystem(context.Context, driver.TargetEndpoint) (driver.TargetFS, error) {
	return nil, errors.New("not implemented")
}

func (s *stubOrphanDriver) Teardown(_ context.Context, session driver.SessionContext, _ driver.LogSink) error {
	s.teardownCalls = append(s.teardownCalls, session.SessionID)
	return s.teardownErr
}

func (s *stubOrphanDriver) DiscoverOrphans(context.Context) ([]driver.OrphanResource, error) {
	if s.discoverErr != nil {
		return nil, s.discoverErr
	}
	return s.orphans, nil
}

func TestReaperDiscoverAndCleanup(t *testing.T) {
	tmp := t.TempDir()
	st, err := store.Open(filepath.Join(tmp, "urumi.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	ctx := context.Background()

	// Session in SQLite that also has a matching driver orphan resource.
	if err := st.CreateSession(ctx, &store.SessionRecord{
		ID:               "sess-active",
		PackID:           "p1",
		PackVersion:      "1.0.0",
		PackDir:          tmp,
		Profile:          "default",
		Driver:           "stubdrv",
		Mode:             "strict",
		State:            string(StateActive),
		DurationSeconds:  600,
		RemainingSeconds: 500,
	}); err != nil {
		t.Fatalf("create sess-active: %v", err)
	}

	// Completed session should not be returned by Discover.
	if err := st.CreateSession(ctx, &store.SessionRecord{
		ID:          "sess-done",
		PackID:      "p1",
		PackVersion: "1.0.0",
		PackDir:     tmp,
		Profile:     "default",
		Driver:      "stubdrv",
		Mode:        "strict",
		State:       string(StateCompleted),
	}); err != nil {
		t.Fatalf("create sess-done: %v", err)
	}

	stub := &stubOrphanDriver{
		name: "stubdrv",
		orphans: []driver.OrphanResource{
			{Driver: "stubdrv", SessionID: "sess-active", ID: "c1", Kind: "container", Name: "web"},
			{Driver: "stubdrv", SessionID: "sess-untracked", ID: "c2", Kind: "container", Name: "db"},
		},
	}
	reg := driver.NewRegistry()
	if err := reg.Register(stub); err != nil {
		t.Fatalf("register stub driver: %v", err)
	}

	reaper := NewReaper(st, reg, filepath.Join(tmp, "sessions"))
	labs, err := reaper.Discover(ctx)
	if err != nil {
		t.Fatalf("discover: %v", err)
	}
	if len(labs) != 2 {
		t.Fatalf("expected 2 deduplicated stranded labs, got %d (%+v)", len(labs), labs)
	}
	if labs[0].SessionID != "sess-active" || len(labs[0].Resources) != 1 || labs[1].SessionID != "sess-untracked" {
		t.Fatalf("unexpected discovered labs: %+v", labs)
	}

	// Dry-run leaves database untouched and skips Teardown.
	dryResults, err := reaper.Cleanup(ctx, labs, true, nil)
	if err != nil {
		t.Fatalf("dry-run cleanup: %v", err)
	}
	if len(dryResults) != 2 || !dryResults[0].DryRun || len(stub.teardownCalls) != 0 {
		t.Fatalf("unexpected dry-run behavior: results=%+v calls=%v", dryResults, stub.teardownCalls)
	}
	rec, err := st.GetSession(ctx, "sess-active")
	if err != nil || rec.State != string(StateActive) {
		t.Fatalf("expected sess-active still active after dry-run, got %+v err=%v", rec, err)
	}

	// Real cleanup calls Teardown and marks SQLite session completed.
	results, err := reaper.Cleanup(ctx, labs, false, nil)
	if err != nil {
		t.Fatalf("real cleanup: %v", err)
	}
	if len(results) != 2 || !results[0].Cleaned || !results[1].Cleaned || len(stub.teardownCalls) != 2 {
		t.Fatalf("unexpected cleanup results=%+v calls=%v", results, stub.teardownCalls)
	}
	rec, err = st.GetSession(ctx, "sess-active")
	if err != nil || rec.State != string(StateCompleted) {
		t.Fatalf("expected sess-active completed after cleanup, got %+v err=%v", rec, err)
	}

	// Failing teardown transitions orphaned session to StateOrphaned with error message.
	if err := st.CreateSession(ctx, &store.SessionRecord{
		ID:          "sess-fail",
		PackID:      "p1",
		PackVersion: "1.0.0",
		PackDir:     tmp,
		Profile:     "default",
		Driver:      "stubdrv",
		Mode:        "strict",
		State:       string(StatePaused),
	}); err != nil {
		t.Fatalf("create sess-fail: %v", err)
	}
	stub.teardownErr = errors.New("lock held")
	failResults, cleanupErr := reaper.Cleanup(ctx, []StrandedLab{{SessionID: "sess-fail", Driver: "stubdrv"}}, false, nil)
	if cleanupErr == nil || len(failResults) != 1 || failResults[0].Cleaned {
		t.Fatalf("expected cleanup error, got err=%v results=%+v", cleanupErr, failResults)
	}
	recFail, err := st.GetSession(ctx, "sess-fail")
	if err != nil || recFail.State != string(StateOrphaned) || recFail.ErrorMessage != "lock held" {
		t.Fatalf("expected sess-fail orphaned with error message, got %+v err=%v", recFail, err)
	}
}

func TestReaperNeverRemovesUnverifiedResources(t *testing.T) {
	tmp := t.TempDir()
	st, err := store.Open(filepath.Join(tmp, "urumi.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	if err := st.CreateSession(ctx, &store.SessionRecord{
		ID: "sess-ours", PackID: "p1", PackVersion: "1.0.0", PackDir: tmp, Profile: "default",
		Driver: "stubdrv", Mode: "strict", State: string(StateCompleted),
	}); err != nil {
		t.Fatal(err)
	}
	stub := &stubOrphanDriver{name: "stubdrv", orphans: []driver.OrphanResource{
		{Driver: "stubdrv", SessionID: "sess-ours", ID: "c1", Unverified: true},
		{Driver: "stubdrv", SessionID: "sess-foreign", ID: "c2", Unverified: true},
	}}
	reg := driver.NewRegistry()
	if err := reg.Register(stub); err != nil {
		t.Fatal(err)
	}
	reaper := NewReaper(st, reg, filepath.Join(tmp, "sessions"))
	labs, err := reaper.Discover(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ours, manual := SplitManual(labs)
	if len(ours) != 1 || ours[0].SessionID != "sess-ours" || len(manual) != 1 || manual[0].SessionID != "sess-foreign" {
		t.Fatalf("ours = %+v, manual = %+v", ours, manual)
	}
	results, err := reaper.Cleanup(ctx, labs, false, nil)
	if err != nil || len(results) != 1 {
		t.Fatalf("results = %+v err = %v", results, err)
	}
	if len(stub.teardownCalls) != 1 || stub.teardownCalls[0] != "sess-ours" {
		t.Fatalf("teardown calls = %v, want only sess-ours", stub.teardownCalls)
	}
}
