package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/Ranjandas/urumi/internal/fsperm"
)

func TestStoreLifecycleAndWAL(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "state.db")

	s, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer s.Close()

	mode, err := s.JournalMode(ctx)
	if err != nil {
		t.Fatalf("JournalMode failed: %v", err)
	}
	if mode != "wal" {
		t.Fatalf("expected WAL journal mode, got %q", mode)
	}

	// Re-opening should verify migration idempotency.
	_ = s.Close()
	s, err = Open(dbPath)
	if err != nil {
		t.Fatalf("re-open failed: %v", err)
	}

	sess := &SessionRecord{
		ID:               "sess-1",
		PackID:           "smoke-local",
		PackVersion:      "1.0.0",
		PackDir:          "/packs/smoke-local",
		Profile:          "exec",
		Driver:           "exec",
		Mode:             "strict",
		State:            "active",
		DurationSeconds:  900,
		RemainingSeconds: 900,
		MaxBreaks:        1,
	}
	if err := s.CreateSession(ctx, sess); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	got, err := s.GetSession(ctx, "sess-1")
	if err != nil {
		t.Fatalf("GetSession: %v", err)
	}
	if got.PackID != "smoke-local" || got.RemainingSeconds != 900 {
		t.Fatalf("unexpected session: %+v", got)
	}

	if err := s.UpdateTimerCheckpoint(ctx, "sess-1", 840, 1, 300); err != nil {
		t.Fatalf("UpdateTimerCheckpoint: %v", err)
	}
	if err := s.SaveTopology(ctx, "sess-1", `{"outputs":{"workdir":"/tmp/x"}}`); err != nil {
		t.Fatalf("SaveTopology: %v", err)
	}

	ans := &AnswerRecord{
		SessionID:        "sess-1",
		QuestionID:       "q02",
		Selected:         []string{"b"},
		Flagged:          true,
		Notes:            "double-check raft",
		Steps:            []bool{true, false},
		TimeSpentSeconds: 42,
	}
	if err := s.UpsertAnswer(ctx, ans); err != nil {
		t.Fatalf("UpsertAnswer: %v", err)
	}
	ans.Selected = []string{"c"}
	if err := s.UpsertAnswer(ctx, ans); err != nil {
		t.Fatalf("UpsertAnswer update: %v", err)
	}
	answers, err := s.ListAnswers(ctx, "sess-1")
	if err != nil || len(answers) != 1 || answers[0].Selected[0] != "c" {
		t.Fatalf("unexpected answers: %+v err=%v", answers, err)
	}

	active, err := s.ListActiveOrOrphanedSessions(ctx)
	if err != nil || len(active) != 1 {
		t.Fatalf("expected 1 active session, got %d err=%v", len(active), err)
	}

	if err := s.SaveReport(ctx, &ReportRecord{
		SessionID:     "sess-1",
		SchemaVersion: "report.v1",
		Passed:        true,
		Score:         85,
		MaxScore:      100,
		Percentage:    85,
		ReportJSON:    `{"passed":true}`,
	}); err != nil {
		t.Fatalf("SaveReport: %v", err)
	}
	rep, err := s.GetReport(ctx, "sess-1")
	if err != nil || !rep.Passed || rep.Score != 85 {
		t.Fatalf("unexpected report: %+v err=%v", rep, err)
	}

	if err := s.UpsertInstalledPack(ctx, &InstalledPackRecord{
		ID:         "smoke-local",
		Title:      "Smoke",
		Version:    "1.0.0",
		SourceType: "local",
		LocalPath:  "/packs/smoke-local",
	}); err != nil {
		t.Fatalf("UpsertInstalledPack: %v", err)
	}
	packs, err := s.ListInstalledPacks(ctx)
	if err != nil || len(packs) != 1 {
		t.Fatalf("unexpected packs: %+v err=%v", packs, err)
	}

	if _, err := s.GetSession(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

func TestSessionProcessCRUD(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer s.Close()

	// Note: intentionally no sessions row for sess-detached to verify packtest --keep-on-fail support.
	if err := s.UpsertSessionProcess(ctx, &SessionProcessRecord{
		SessionID: "sess-detached",
		Name:      "gopherstack",
		Role:      "process",
		PID:       12345,
		PGID:      12345,
		StartTime: "darwin:100.200",
		Command:   "gopherstack",
		LogPath:   "/tmp/gopherstack.log",
		State:     "running",
	}); err != nil {
		t.Fatalf("UpsertSessionProcess: %v", err)
	}
	if err := s.UpsertSessionProcess(ctx, &SessionProcessRecord{
		SessionID: "sess-other",
		Name:      "api",
		PID:       54321,
		PGID:      54321,
		StartTime: "darwin:101.000",
		Command:   "api",
		State:     "stopped",
	}); err != nil {
		t.Fatalf("UpsertSessionProcess 2: %v", err)
	}

	active, err := s.ListActiveSessionProcesses(ctx)
	if err != nil || len(active) != 1 || active[0].Name != "gopherstack" {
		t.Fatalf("expected 1 active process, got %+v err=%v", active, err)
	}

	code := 143
	if err := s.UpdateSessionProcessState(ctx, "sess-detached", "gopherstack", "exited", &code, "signal: terminated"); err != nil {
		t.Fatalf("UpdateSessionProcessState: %v", err)
	}
	list, err := s.ListSessionProcesses(ctx, "sess-detached")
	if err != nil || len(list) != 1 || list[0].State != "exited" || list[0].ExitCode == nil || *list[0].ExitCode != 143 {
		t.Fatalf("unexpected ListSessionProcesses: %+v err=%v", list, err)
	}
	if err := s.UpdateSessionProcessState(ctx, "missing", "none", "stopped", nil, ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

func TestSaveReportKeepsFirstResult(t *testing.T) {
	s, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	if err := s.CreateSession(ctx, &SessionRecord{ID: "s1", State: "grading"}); err != nil {
		t.Fatal(err)
	}
	for _, pct := range []float64{100, 0} {
		if err := s.SaveReport(ctx, &ReportRecord{SessionID: "s1", Percentage: pct, ReportJSON: "{}"}); err != nil {
			t.Fatal(err)
		}
	}
	if rep, err := s.GetReport(ctx, "s1"); err != nil || rep.Percentage != 100 {
		t.Errorf("report = %+v, %v, want the first one", rep, err)
	}
}

func TestCompareAndSetSessionStateHasOneWinner(t *testing.T) {
	s, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	if err := s.CreateSession(ctx, &SessionRecord{ID: "s1", State: "active"}); err != nil {
		t.Fatal(err)
	}
	if err := s.CompareAndSetSessionState(ctx, "s1", "active", "grading", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.CompareAndSetSessionState(ctx, "s1", "active", "grading", "", nil, nil); !errors.Is(err, ErrStateChanged) {
		t.Errorf("second transition = %v, want ErrStateChanged", err)
	}
}

func TestOpenFilePermissionsAndRepair(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix permission bits not enforced on Windows")
	}

	dir := filepath.Join(t.TempDir(), "db-dir")
	dbPath := filepath.Join(dir, "urumi.db")

	s, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open fresh: %v", err)
	}
	_ = s.CreateSession(context.Background(), &SessionRecord{ID: "s1", State: "active"})
	_ = s.Close()

	if info, err := os.Stat(dir); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("fresh dir mode = %v, err=%v, want 0700", info.Mode().Perm(), err)
	}
	for _, f := range []string{dbPath, dbPath + "-wal", dbPath + "-shm"} {
		if info, err := os.Stat(f); err == nil && info.Mode().Perm() != 0o600 {
			t.Fatalf("fresh file %s mode = %04o, want 0600", f, info.Mode().Perm())
		}
	}

	// Loosen permissions and verify Open repairs them.
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{dbPath, dbPath + "-wal", dbPath + "-shm"} {
		if _, err := os.Stat(f); os.IsNotExist(err) {
			if err := os.WriteFile(f, []byte("stub"), 0o644); err != nil {
				t.Fatal(err)
			}
		} else {
			if err := os.Chmod(f, 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}

	s2, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open repair: %v", err)
	}
	defer s2.Close()

	if info, err := os.Stat(dir); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("repaired dir mode = %04o, err=%v, want 0700", info.Mode().Perm(), err)
	}
	for _, f := range []string{dbPath, dbPath + "-wal", dbPath + "-shm"} {
		if info, err := os.Stat(f); err == nil && info.Mode().Perm() != 0o600 {
			t.Fatalf("repaired file %s mode = %04o, want 0600", f, info.Mode().Perm())
		}
	}

	if !fsperm.IsSharedBaseDir(os.TempDir()) {
		t.Fatalf("expected os.TempDir() to be treated as shared base dir")
	}
	home, _ := os.UserHomeDir()
	if home != "" && !fsperm.IsSharedBaseDir(home) {
		t.Fatalf("expected user home %q to be treated as shared base dir", home)
	}
}
