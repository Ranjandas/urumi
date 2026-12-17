package engine

import (
	"os"
	"sync"

	"github.com/Ranjandas/urumi/internal/store"
	"github.com/Ranjandas/urumi/internal/supervisor"
)

// currentOwner identifies this process. The start time tells it apart from a later process that
// happens to get the same id.
var currentOwner = sync.OnceValues(func() (int, string) {
	pid := os.Getpid()
	start, ok, err := supervisor.ReadProcessStartTime(pid)
	if err != nil || !ok {
		return 0, ""
	}
	return pid, start
})

// CurrentOwner returns the process id and start time to record on sessions that this process runs.
func CurrentOwner() (pid int, startTime string) {
	return currentOwner()
}

// IsUnfinished reports whether a session in this state is still being run by some process.
func IsUnfinished(state SessionState) bool {
	switch state {
	case StatePreflight, StateProvisioning, StateActive, StatePaused, StateGrading, StateCleaningUp:
		return true
	default:
		return false
	}
}

// OwnerAlive reports whether the process that runs an unfinished session still exists. If that
// cannot be determined it answers true, because the caller may be about to destroy the lab.
func OwnerAlive(rec *store.SessionRecord) bool {
	if rec.OwnerPID == 0 || !IsUnfinished(SessionState(rec.State)) {
		return false
	}
	alive, mismatch, err := supervisor.CheckProcessAlive(rec.OwnerPID, rec.OwnerStartTime)
	return err != nil || (alive && !mismatch)
}

// OwnedElsewhere reports whether a live process other than this one runs the session.
func OwnedElsewhere(rec *store.SessionRecord) bool {
	pid, start := CurrentOwner()
	if rec.OwnerPID == pid && rec.OwnerStartTime == start {
		return false
	}
	return OwnerAlive(rec)
}
