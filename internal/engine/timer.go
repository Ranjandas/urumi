package engine

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/Ranjandas/urumi/internal/applog"
	"github.com/Ranjandas/urumi/internal/store"
)

// TimerSnapshot represents a point-in-time snapshot of the session clock.
type TimerSnapshot struct {
	SessionID string `json:"sessionId"`
	State     string `json:"state"`
	// RemainingSeconds is negative once a practice run goes over its duration.
	RemainingSeconds int `json:"remainingSeconds"`
	// ElapsedSeconds is the time spent outside breaks, including any time over the duration.
	ElapsedSeconds int `json:"elapsedSeconds"`
	// OverSeconds is how far a practice run is past its duration.
	OverSeconds int `json:"overSeconds,omitempty"`
	// RunsOver is true in practice mode: the clock counts on past zero and never submits the attempt.
	RunsOver              bool `json:"runsOver,omitempty"`
	BreaksUsed            int  `json:"breaksUsed"`
	MaxBreaks             int  `json:"maxBreaks"`
	BreakRemainingSeconds int  `json:"breakRemainingSeconds"`
}

// SessionTimer runs a server-authoritative monotonic countdown for one session.
type SessionTimer struct {
	// changeMu lets one change happen at a time, including its write to the database. Take it before mu.
	changeMu     sync.Mutex
	mu           sync.Mutex
	store        *store.Store
	sessionID    string
	tickInterval time.Duration
	maxBreaks    int
	breakDurSec  int
	remainingSec int
	durationSec  int
	runsOver     bool
	breaksUsed   int
	breakRemSec  int
	state        SessionState
	focusedQID   string
	saveFailed   bool // guarded by changeMu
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
	// DurationSeconds is the scenario's duration, used to report elapsed time.
	DurationSeconds int
	// RunsOver keeps the clock counting past zero instead of submitting, for practice mode.
	RunsOver         bool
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
		durationSec:  cfg.DurationSeconds,
		runsOver:     cfg.RunsOver,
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
		defer applog.Recover("run the clock", "session", t.sessionID)
		ticker := time.NewTicker(t.tickInterval)
		defer ticker.Stop()
		last := time.Now()

		for {
			select {
			case <-runCtx.Done():
				return
			case <-ticker.C:
				// A busy computer drops ticks, so count the time that went by.
				var n int
				n, last = ticksSince(last, time.Now(), t.tickInterval)
				if n > 0 && t.advance(runCtx, n) {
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

// Pause starts a scheduled break if allowed. If it can't be saved, the session stays active.
func (t *SessionTimer) Pause(ctx context.Context) (TimerSnapshot, error) {
	t.changeMu.Lock()
	defer t.changeMu.Unlock()

	t.mu.Lock()
	state, breaksUsed, breakSec := t.state, t.breaksUsed, t.breakDurSec
	t.mu.Unlock()
	if state != StateActive {
		return TimerSnapshot{}, errors.New("session can only be paused while active")
	}
	if t.maxBreaks <= 0 || breaksUsed >= t.maxBreaks {
		return TimerSnapshot{}, errors.New("no breaks remaining")
	}
	if breakSec <= 0 {
		breakSec = 15 * 60
	}
	return t.change(ctx, StatePaused, breaksUsed+1, breakSec)
}

// Resume ends a scheduled break early and resumes the active scenario timer. If it can't be saved, the
// break goes on.
func (t *SessionTimer) Resume(ctx context.Context) (TimerSnapshot, error) {
	t.changeMu.Lock()
	defer t.changeMu.Unlock()

	t.mu.Lock()
	state, breaksUsed := t.state, t.breaksUsed
	t.mu.Unlock()
	if state != StatePaused {
		return TimerSnapshot{}, errors.New("session is not paused")
	}
	return t.change(ctx, StateActive, breaksUsed, 0)
}

// change saves a new state and then takes it over, so that a failed write leaves the clock and the database
// the same. The caller holds changeMu.
func (t *SessionTimer) change(ctx context.Context, next SessionState, breaksUsed, breakRemSec int) (TimerSnapshot, error) {
	// A page that goes away must not stop this between the write and the clock.
	ctx = context.WithoutCancel(ctx)
	if t.store != nil {
		t.mu.Lock()
		remaining := t.remainingSec
		t.mu.Unlock()
		// The state goes last. If it can't be saved, the next tick puts the old break times back.
		if err := t.store.UpdateTimerCheckpoint(ctx, t.sessionID, remaining, breaksUsed, breakRemSec); err != nil {
			return TimerSnapshot{}, err
		}
		if _, err := TransitionSession(ctx, t.store, t.sessionID, next, ""); err != nil {
			return TimerSnapshot{}, err
		}
	}
	t.mu.Lock()
	t.state = next
	t.breaksUsed = breaksUsed
	t.breakRemSec = breakRemSec
	snap := t.snapshotLocked()
	t.mu.Unlock()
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
	return NewTimerSnapshot(t.sessionID, string(t.state), t.durationSec, t.remainingSec, t.runsOver,
		t.breaksUsed, t.maxBreaks, t.breakRemSec)
}

// NewTimerSnapshot builds a snapshot from stored values, working out elapsed and over time.
func NewTimerSnapshot(sessionID, state string, durationSec, remainingSec int, runsOver bool, breaksUsed, maxBreaks, breakRemSec int) TimerSnapshot {
	snap := TimerSnapshot{
		SessionID:             sessionID,
		State:                 state,
		RemainingSeconds:      remainingSec,
		ElapsedSeconds:        max(0, durationSec-remainingSec),
		RunsOver:              runsOver,
		BreaksUsed:            breaksUsed,
		MaxBreaks:             maxBreaks,
		BreakRemainingSeconds: breakRemSec,
	}
	if remainingSec < 0 {
		snap.OverSeconds = -remainingSec
	}
	return snap
}

// step advances the clock by one second.
func (t *SessionTimer) step(ctx context.Context) bool { return t.advance(ctx, 1) }

// advance moves the clock on by a number of seconds, and reports whether it is done.
func (t *SessionTimer) advance(ctx context.Context, seconds int) bool {
	t.changeMu.Lock()
	defer t.changeMu.Unlock()

	t.mu.Lock()
	var breakOver bool
	var expired bool
	var creditQID string
	var credit int

	switch t.state {
	case StateActive:
		credit = seconds
		// A practice clock keeps counting past zero, into negative remaining time.
		if !t.runsOver {
			credit = min(seconds, max(0, t.remainingSec))
		}
		t.remainingSec -= credit
		if credit > 0 {
			creditQID = t.focusedQID
		}
		if t.remainingSec <= 0 && !t.runsOver {
			t.state = StateGrading
			expired = true
		}
	case StatePaused:
		t.breakRemSec = max(0, t.breakRemSec-seconds)
		breakOver = t.breakRemSec == 0
	default:
		t.mu.Unlock()
		return true
	}
	snap := t.snapshotLocked()
	t.mu.Unlock()

	if breakOver {
		// If this can't be saved, the next tick tries again.
		if _, err := t.change(ctx, StateActive, snap.BreaksUsed, 0); err != nil && t.onTick != nil {
			t.onTick(snap)
		}
		return false
	}

	if t.store != nil {
		var err error
		if creditQID != "" {
			err = t.store.AddQuestionTime(ctx, t.sessionID, creditQID, credit)
		}
		if expired {
			_, tErr := TransitionSession(ctx, t.store, t.sessionID, StateGrading, "")
			err = errors.Join(err, tErr)
		}
		err = errors.Join(err, t.store.UpdateTimerCheckpoint(ctx, t.sessionID, snap.RemainingSeconds, snap.BreaksUsed, snap.BreakRemainingSeconds))
		// The clock ticks every second, so only the first of a run of errors goes in the log. Stop ends ctx.
		if err != nil && !t.saveFailed && ctx.Err() == nil {
			applog.Failed("save the clock", err, "session", t.sessionID)
		}
		t.saveFailed = err != nil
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

// maxCatchUp is how many ticks the clock makes up for at once. A longer gap means that the computer slept,
// and that time doesn't count: some systems include it in the time since the last tick, and others don't.
const maxCatchUp = 30

// ticksSince returns how many whole ticks went by since last, and the time up to which they count.
func ticksSince(last, now time.Time, tick time.Duration) (int, time.Time) {
	n := int(now.Sub(last) / tick)
	if n > maxCatchUp {
		return 1, now
	}
	return n, last.Add(time.Duration(n) * tick)
}
