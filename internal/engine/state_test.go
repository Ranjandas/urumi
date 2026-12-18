package engine

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/Ranjandas/urumi/internal/store"
)

func TestSessionStateMachine(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	if err := st.CreateSession(ctx, &store.SessionRecord{
		ID:               "s1",
		PackID:           "smoke",
		PackVersion:      "1.0.0",
		PackDir:          "/tmp/smoke",
		Profile:          "exec",
		Driver:           "exec",
		Mode:             "strict",
		State:            string(StatePreflight),
		DurationSeconds:  600,
		RemainingSeconds: 600,
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := TransitionSession(ctx, st, "s1", StateCompleted, ""); err == nil {
		t.Fatal("expected preflight -> completed transition to be rejected")
	}

	steps := []SessionState{
		StateProvisioning,
		StateActive,
		StatePaused,
		StateActive,
		StateGrading,
		StateCleaningUp,
		StateCompleted,
	}
	for _, next := range steps {
		rec, err := TransitionSession(ctx, st, "s1", next, "")
		if err != nil {
			t.Fatalf("transition to %s failed: %v", next, err)
		}
		if rec.State != string(next) {
			t.Fatalf("expected state %s, got %s", next, rec.State)
		}
	}

	rec, err := st.GetSession(ctx, "s1")
	if err != nil {
		t.Fatal(err)
	}
	if rec.StartedAt == nil || rec.FinishedAt == nil {
		t.Fatalf("expected StartedAt and FinishedAt timestamps to be set: %+v", rec)
	}

	if err := st.CreateSession(ctx, &store.SessionRecord{
		ID:          "s-abandon",
		PackID:      "smoke",
		PackVersion: "1.0.0",
		PackDir:     "/tmp/smoke",
		Profile:     "exec",
		Driver:      "exec",
		Mode:        "strict",
		State:       string(StateActive),
	}); err != nil {
		t.Fatal(err)
	}
	if rec, err := TransitionSession(ctx, st, "s-abandon", StateCleaningUp, ""); err != nil || rec.State != string(StateCleaningUp) {
		t.Fatalf("active -> cleaning_up failed: rec=%+v err=%v", rec, err)
	}
	abandonedRec, err := TransitionSession(ctx, st, "s-abandon", StateAbandoned, "abandoned on shutdown")
	if err != nil {
		t.Fatalf("cleaning_up -> abandoned failed: %v", err)
	}
	if abandonedRec.State != string(StateAbandoned) || abandonedRec.FinishedAt == nil {
		t.Fatalf("expected abandoned state with FinishedAt set, got %+v", abandonedRec)
	}
}
