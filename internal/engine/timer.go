package engine

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/Ranjandas/urumi/internal/store"
)

// TimerSnapshot represents a point-in-time snapshot of the session clock.
type TimerSnapshot struct {
	SessionID             string `json:"sessionId"`
	State                 string `json:"state"`
	RemainingSeconds      int    `json:"remainingSeconds"`
	BreaksUsed            int    `json:"breaksUsed"`
	MaxBreaks             int    `json:"maxBreaks"`
	BreakRemainingSeconds int    `json:"breakRemainingSeconds"`
}

// SessionTimer runs a server-authoritative monotonic countdown for one session.
type SessionTimer struct {
	mu           sync.Mutex
	store        *store.Store
	sessionID    string
	tickInterval time.Duration
	maxBreaks    int
	breakDurSec  int
	remainingSec int
	breaksUsed   int
	breakRemSec  int
	state        SessionState
	focusedQID   string
	onTick       func(TimerSnapshot)
	onExpire     func(context.Context, string)

	cancel context.CancelFunc
	done   chan struct{}
}

// TimerConfig configures a SessionTimer.
type TimerConfig struct {
	Store            *store.Store
	SessionID        string
	InitialState     SessionState
	RemainingSeconds int
	BreaksUsed       int
	MaxBreaks        int
	BreakDurationSec int
	BreakRemSeconds  int
	FocusedQuestion  string // question credited with time until SetFocus is called
	TickInterval     time.Duration
	OnTick           func(TimerSnapshot)
	OnExpire         func(context.Context, string)
}

// NewSessionTimer constructs a SessionTimer from persisted or initial values.
func NewSessionTimer(cfg TimerConfig) *SessionTimer {
	tick := cfg.TickInterval
	if tick <= 0 {
		tick = time.Second
	}
	state := cfg.InitialState
	if state == "" {
		state = StateActive
	}
	return &SessionTimer{
		store:        cfg.Store,
		sessionID:    cfg.SessionID,
		tickInterval: tick,
		maxBreaks:    cfg.MaxBreaks,
		breakDurSec:  cfg.BreakDurationSec,
		remainingSec: cfg.RemainingSeconds,
		breaksUsed:   cfg.BreaksUsed,
		breakRemSec:  cfg.BreakRemSeconds,
		state:        state,
		focusedQID:   cfg.FocusedQuestion,
		onTick:       cfg.OnTick,
		onExpire:     cfg.OnExpire,
	}
}

// Start begins ticking monotonically until ctx is canceled, Stop is called, or the timer expires.
func (t *SessionTimer) Start(ctx context.Context) {
	t.mu.Lock()
	if t.cancel != nil {
		t.mu.Unlock()
		return
	}
	runCtx, cancel := context.WithCancel(ctx)
	t.cancel = cancel
	done := make(chan struct{})
	t.done = done
	t.mu.Unlock()

	go func() {
		defer close(done)
		ticker := time.NewTicker(t.tickInterval)
		defer ticker.Stop()

		for {
			select {
			case <-runCtx.Done():
				return
			case <-ticker.C:
				if expired := t.step(runCtx); expired {
					return
				}
			}
		}
	}()
}

// Stop halts the timer goroutine and waits for it to exit.
func (t *SessionTimer) Stop() {
	t.mu.Lock()
	cancel := t.cancel
	done := t.done
	t.cancel = nil
	t.done = nil
	t.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
}

// Pause starts a scheduled break if allowed.
func (t *SessionTimer) Pause(ctx context.Context) (TimerSnapshot, error) {
	t.mu.Lock()
	if t.state != StateActive {
		t.mu.Unlock()
		return TimerSnapshot{}, errors.New("session can only be paused while active")
	}
	if t.maxBreaks <= 0 || t.breaksUsed >= t.maxBreaks {
		t.mu.Unlock()
		return TimerSnapshot{}, errors.New("no breaks remaining")
	}
	breakSec := t.breakDurSec
	if breakSec <= 0 {
		breakSec = 15 * 60
	}
	t.breaksUsed++
	t.breakRemSec = breakSec
	t.state = StatePaused
	snap := t.snapshotLocked()
	t.mu.Unlock()

	if t.store != nil {
		_, err := TransitionSession(ctx, t.store, t.sessionID, StatePaused, "")
		if err != nil {
			return snap, err
		}
		if err := t.store.UpdateTimerCheckpoint(ctx, t.sessionID, snap.RemainingSeconds, snap.BreaksUsed, snap.BreakRemainingSeconds); err != nil {
			return snap, err
		}
	}
	if t.onTick != nil {
		t.onTick(snap)
	}
	return snap, nil
}

// Resume ends a scheduled break early and resumes the active scenario timer.
func (t *SessionTimer) Resume(ctx context.Context) (TimerSnapshot, error) {
	t.mu.Lock()
	if t.state != StatePaused {
		t.mu.Unlock()
		return TimerSnapshot{}, errors.New("session is not paused")
	}
	t.breakRemSec = 0
	t.state = StateActive
	snap := t.snapshotLocked()
	t.mu.Unlock()

	if t.store != nil {
		if _, err := TransitionSession(ctx, t.store, t.sessionID, StateActive, ""); err != nil {
			return snap, err
		}
		if err := t.store.UpdateTimerCheckpoint(ctx, t.sessionID, snap.RemainingSeconds, snap.BreaksUsed, 0); err != nil {
			return snap, err
		}
	}
	if t.onTick != nil {
		t.onTick(snap)
	}
	return snap, nil
}

// SetFocus records which question the candidate is working on. Every active second counts towards
// the last focused question, so question times add up to the scenario time without breaks.
func (t *SessionTimer) SetFocus(questionID string) {
	t.mu.Lock()
	t.focusedQID = questionID
	t.mu.Unlock()
}

// Snapshot returns the current timer state safely.
func (t *SessionTimer) Snapshot() TimerSnapshot {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.snapshotLocked()
}

func (t *SessionTimer) snapshotLocked() TimerSnapshot {
	return TimerSnapshot{
		SessionID:             t.sessionID,
		State:                 string(t.state),
		RemainingSeconds:      t.remainingSec,
		BreaksUsed:            t.breaksUsed,
		MaxBreaks:             t.maxBreaks,
		BreakRemainingSeconds: t.breakRemSec,
	}
}

func (t *SessionTimer) step(ctx context.Context) bool {
	t.mu.Lock()
	var autoResumed bool
	var expired bool
	var creditQID string

	switch t.state {
	case StateActive:
		if t.remainingSec > 0 {
			t.remainingSec--
			creditQID = t.focusedQID
		}
		if t.remainingSec == 0 {
			t.state = StateGrading
			expired = true
		}
	case StatePaused:
		if t.breakRemSec > 0 {
			t.breakRemSec--
		}
		if t.breakRemSec == 0 {
			t.state = StateActive
			autoResumed = true
		}
	default:
		t.mu.Unlock()
		return true
	}

	snap := t.snapshotLocked()
	t.mu.Unlock()

	if t.store != nil {
		if creditQID != "" {
			_ = t.store.AddQuestionTime(ctx, t.sessionID, creditQID, 1)
		}
		if autoResumed {
			_, _ = TransitionSession(ctx, t.store, t.sessionID, StateActive, "")
		}
		if expired {
			_, _ = TransitionSession(ctx, t.store, t.sessionID, StateGrading, "")
		}
		_ = t.store.UpdateTimerCheckpoint(ctx, t.sessionID, snap.RemainingSeconds, snap.BreaksUsed, snap.BreakRemainingSeconds)
	}

	if t.onTick != nil {
		t.onTick(snap)
	}
	if expired && t.onExpire != nil {
		// Submitting calls Stop, which cancels ctx and waits for this goroutine, so it must not
		// run here or depend on ctx.
		go t.onExpire(context.WithoutCancel(ctx), t.sessionID)
	}
	return expired
}
