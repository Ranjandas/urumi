package engine

import (
	"context"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Ranjandas/urumi/internal/store"
)

func TestSessionTimerPauseAutoResumeAndExpire(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	if err := st.CreateSession(ctx, &store.SessionRecord{
		ID:               "s-timer",
		PackID:           "smoke",
		PackVersion:      "1.0.0",
		PackDir:          "/tmp/smoke",
		Profile:          "exec",
		Driver:           "exec",
		Mode:             "strict",
		State:            string(StateActive),
		DurationSeconds:  4,
		RemainingSeconds: 4,
		MaxBreaks:        1,
	}); err != nil {
		t.Fatal(err)
	}

	var expired atomic.Bool
	expiredCh := make(chan struct{})

	timer := NewSessionTimer(TimerConfig{
		Store:            st,
		SessionID:        "s-timer",
		InitialState:     StateActive,
		RemainingSeconds: 4,
		MaxBreaks:        1,
		BreakDurationSec: 2,
		TickInterval:     10 * time.Millisecond,
		OnExpire: func(_ context.Context, _ string) {
			if expired.CompareAndSwap(false, true) {
				close(expiredCh)
			}
		},
	})

	// Pause for a 2-tick break, confirm break auto-resumes, then expires cleanly.
	snap, err := timer.Pause(ctx)
	if err != nil {
		t.Fatalf("Pause failed: %v", err)
	}
	if snap.State != string(StatePaused) || snap.BreaksUsed != 1 || snap.BreakRemainingSeconds != 2 {
		t.Fatalf("unexpected pause snapshot: %+v", snap)
	}
	if _, err := timer.Pause(ctx); err == nil {
		t.Fatal("expected second Pause while already paused to fail")
	}

	timer.Start(ctx)
	defer timer.Stop()

	select {
	case <-expiredCh:
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for timer expiration; snapshot=%+v", timer.Snapshot())
	}

	rec, err := st.GetSession(ctx, "s-timer")
	if err != nil {
		t.Fatal(err)
	}
	if rec.State != string(StateGrading) || rec.RemainingSeconds != 0 || rec.BreaksUsed != 1 {
		t.Fatalf("unexpected persisted session after expiry: %+v", rec)
	}
}

func TestSessionTimerCreditsFocusedQuestion(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.CreateSession(ctx, &store.SessionRecord{
		ID: "s", PackID: "p", Mode: "strict", State: string(StateActive),
		DurationSeconds: 8, RemainingSeconds: 8, MaxBreaks: 1,
	}); err != nil {
		t.Fatal(err)
	}
	timer := NewSessionTimer(TimerConfig{
		Store: st, SessionID: "s", RemainingSeconds: 8, MaxBreaks: 1, BreakDurationSec: 3,
		FocusedQuestion: "q1",
	})
	steps := func(n int) {
		for range n {
			timer.step(ctx)
		}
	}

	steps(2) // q1
	if _, err := timer.Pause(ctx); err != nil {
		t.Fatal(err)
	}
	timer.SetFocus("q2")
	steps(3) // break, then resumes by itself
	steps(1) // q2
	// Saving an answer must not change the time spent.
	ans := &store.AnswerRecord{SessionID: "s", QuestionID: "q2", TextAnswer: "x"}
	if err := st.UpsertAnswer(ctx, ans); err != nil {
		t.Fatal(err)
	}
	if ans.TimeSpentSeconds != 1 {
		t.Errorf("UpsertAnswer returned %d seconds, want 1", ans.TimeSpentSeconds)
	}
	timer.SetFocus("q1")
	steps(5) // q1 until the scenario expires
	steps(2) // after the scenario

	got := map[string]int{}
	answers, err := st.ListAnswers(ctx, "s")
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range answers {
		got[a.QuestionID] = a.TimeSpentSeconds
	}
	if got["q1"] != 7 || got["q2"] != 1 {
		t.Fatalf("time spent = %v, want q1=7 q2=1 (8 scenario seconds, break excluded)", got)
	}
}

func TestSessionTimerPracticeRunsOverWithoutExpiring(t *testing.T) {
	var expired atomic.Bool
	timer := NewSessionTimer(TimerConfig{
		SessionID:        "s-practice",
		InitialState:     StateActive,
		RemainingSeconds: 2,
		DurationSeconds:  2,
		RunsOver:         true,
		OnExpire: func(context.Context, string) {
			expired.Store(true)
		},
	})
	ctx := context.Background()
	for range 5 {
		if timer.step(ctx) {
			t.Fatal("a practice clock must not expire")
		}
	}
	snap := timer.Snapshot()
	if snap.RemainingSeconds != -3 || snap.ElapsedSeconds != 5 || snap.OverSeconds != 3 || !snap.RunsOver {
		t.Fatalf("unexpected snapshot: %+v", snap)
	}
	if expired.Load() {
		t.Fatal("OnExpire ran for a practice clock")
	}
}

func TestSessionTimerStrictStillExpiresAtZero(t *testing.T) {
	timer := NewSessionTimer(TimerConfig{
		SessionID:        "s-strict",
		InitialState:     StateActive,
		RemainingSeconds: 2,
		DurationSeconds:  2,
	})
	ctx := context.Background()
	if timer.step(ctx) {
		t.Fatal("expired one second early")
	}
	if !timer.step(ctx) {
		t.Fatal("a strict clock must expire at zero")
	}
	if snap := timer.Snapshot(); snap.RemainingSeconds != 0 || snap.OverSeconds != 0 || snap.ElapsedSeconds != 2 {
		t.Fatalf("unexpected snapshot: %+v", snap)
	}
}
