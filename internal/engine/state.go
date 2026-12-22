package engine

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/Ranjandas/urumi/internal/store"
)

// SessionState enumerates all lifecycle states of a scenario session.
type SessionState string

const (
	StatePreflight    SessionState = "preflight"
	StateProvisioning SessionState = "provisioning"
	StateActive       SessionState = "active"
	StatePaused       SessionState = "paused"
	StateGrading      SessionState = "grading"
	StateCleaningUp   SessionState = "cleaning_up"
	// StateKept means the attempt is finished and graded, but the candidate asked for its lab to
	// keep running until they stop it.
	StateKept      SessionState = "kept"
	StateCompleted SessionState = "completed"
	StateAbandoned SessionState = "abandoned"
	StateOrphaned  SessionState = "orphaned"
	StateFailed    SessionState = "failed"
)

var validTransitions = map[SessionState]map[SessionState]bool{
	StatePreflight: {
		StateProvisioning: true,
		StateAbandoned:    true,
		StateFailed:       true,
	},
	StateProvisioning: {
		StateActive:     true,
		StateCleaningUp: true,
		StateOrphaned:   true,
		StateAbandoned:  true,
		StateFailed:     true,
	},
	StateActive: {
		StatePaused:     true,
		StateGrading:    true,
		StateCleaningUp: true,
		StateOrphaned:   true,
		StateAbandoned:  true,
	},
	StatePaused: {
		StateActive:     true,
		StateGrading:    true,
		StateCleaningUp: true,
		StateOrphaned:   true,
		StateAbandoned:  true,
	},
	StateGrading: {
		StateCleaningUp: true,
		StateKept:       true,
		StateCompleted:  true,
		StateOrphaned:   true,
		StateAbandoned:  true,
	},
	StateKept: {
		StateCleaningUp: true,
		StateOrphaned:   true,
	},
	StateCleaningUp: {
		StateCompleted: true,
		StateAbandoned: true,
		StateOrphaned:  true,
	},
	StateOrphaned: {
		StateCleaningUp: true,
		StateCompleted:  true,
		StateAbandoned:  true,
	},
}

// CanTransition returns true if moving from fromState to toState is permitted.
func CanTransition(fromState, toState SessionState) bool {
	allowed, ok := validTransitions[fromState]
	if !ok {
		return false
	}
	return allowed[toState]
}

// TransitionSession validates and persists a state transition in SQLite.
func TransitionSession(ctx context.Context, st *store.Store, sessionID string, next SessionState, errMsg string) (*store.SessionRecord, error) {
	cur, err := st.GetSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	from := SessionState(cur.State)
	if !CanTransition(from, next) {
		return nil, fmt.Errorf("invalid session state transition %q -> %q", from, next)
	}

	var startedAt, finishedAt *time.Time
	now := time.Now().UTC()
	if next == StateActive && cur.StartedAt == nil {
		startedAt = &now
	}
	// A kept attempt finished when it was submitted, not when its lab is stopped later.
	ended := next == StateKept || next == StateCompleted || next == StateFailed || next == StateAbandoned
	if ended && cur.FinishedAt == nil {
		finishedAt = &now
	}

	if err := st.CompareAndSetSessionState(ctx, sessionID, cur.State, string(next), errMsg, startedAt, finishedAt); err != nil {
		return nil, fmt.Errorf("session state transition %q -> %q: %w", from, next, err)
	}
	level, args := slog.LevelInfo, []any{"session", sessionID, "from", from, "to", next}
	if errMsg != "" {
		level, args = slog.LevelWarn, append(args, "error", errMsg)
	}
	slog.Log(ctx, level, "session state", args...)
	return st.GetSession(ctx, sessionID)
}
