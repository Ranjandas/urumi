//go:build windows

package supervisor

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Ranjandas/urumi/internal/winjob"
	"golang.org/x/sys/windows"
)

// childJobs holds the Job Object of every lab process this supervisor started, keyed by PID. The
// supervisor keeps the only handles, so Windows ends all lab processes if it dies for any reason.
var childJobs sync.Map // int -> windows.Handle

func surviveHangup() {}

// killGroup ends a lab process and everything it started.
func killGroup(pid int) {
	if job, ok := childJobs.LoadAndDelete(pid); ok {
		_ = windows.TerminateJobObject(job.(windows.Handle), 1)
		_ = windows.CloseHandle(job.(windows.Handle))
	}
}

func stopSignals() []os.Signal {
	return []os.Signal{os.Interrupt}
}

// setSupervisorSysProcAttr gives the supervisor its own invisible console, so that Ctrl+C or closing
// the window Urumi runs in does not reach it or the lab processes.
func setSupervisorSysProcAttr(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windows.CREATE_NO_WINDOW | windows.CREATE_NEW_PROCESS_GROUP,
	}
}

// setChildSysProcAttr starts a lab process suspended, so that adoptChild can put it in a Job Object
// before it has a chance to start processes of its own.
func setChildSysProcAttr(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windows.CREATE_SUSPENDED | windows.CREATE_NEW_PROCESS_GROUP,
	}
}

// adoptChild puts a suspended process in a new Job Object and lets it run.
func adoptChild(pid int) error {
	job, err := winjob.Adopt(pid)
	if err != nil {
		return err
	}
	childJobs.Store(pid, job)
	return nil
}

func currentProcessInfo() (pid, pgid int, startTime string) {
	pid = os.Getpid()
	st, _, _ := ReadProcessStartTime(pid)
	return pid, pid, st
}

// childProcessGroup returns pid: every lab process leads its own console process group.
func childProcessGroup(pid int) int {
	return pid
}

// waitOrEscalateDone asks a lab process to stop, then ends its whole Job Object. Windows has no
// SIGTERM. The one request that can be sent to a single process group is Ctrl+Break, so TERM, INT
// and HUP all send that, and KILL ends the process at once.
func waitOrEscalateDone(pid, _ int, sigName string, timeout time.Duration, done <-chan struct{}) {
	switch strings.ToUpper(strings.TrimSpace(sigName)) {
	case "KILL", "SIGKILL":
	default:
		if timeout <= 0 {
			timeout = 10 * time.Second
		}
		// This fails for a process without a console, which then gets no chance to stop by itself.
		if windows.GenerateConsoleCtrlEvent(windows.CTRL_BREAK_EVENT, uint32(pid)) == nil {
			select {
			case <-done:
			case <-time.After(timeout):
			}
		}
	}
	killGroup(pid)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
	}
}

// ReadProcessStartTime returns the time pid was created, and whether it is still running.
func ReadProcessStartTime(pid int) (string, bool, error) {
	if pid <= 0 {
		return "", false, nil
	}
	proc, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
			return "", false, nil
		}
		if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			// Lab processes run as this user, so this PID now belongs to something else.
			return "windows:inaccessible", true, nil
		}
		return "", false, err
	}
	defer windows.CloseHandle(proc)
	return startTimeOf(proc)
}

func startTimeOf(proc windows.Handle) (string, bool, error) {
	// A PID stays valid after exit while anything holds a handle, so check that it has not exited.
	if state, err := windows.WaitForSingleObject(proc, 0); err != nil {
		return "", false, err
	} else if state == windows.WAIT_OBJECT_0 {
		return "", false, nil
	}
	var created, exited, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(proc, &created, &exited, &kernel, &user); err != nil {
		return "", false, err
	}
	return fmt.Sprintf("windows:%d", uint64(created.HighDateTime)<<32|uint64(created.LowDateTime)), true, nil
}

// StopVerifiedProcess ends pid only if its start time still matches expectedStartTime. Returns one
// of "killed", "gone", or "mismatch".
//
// It cannot ask the process to stop first, because Ctrl+Break only reaches processes that share the
// caller's console. Children do not outlive pid: the supervisor ends their Job Object when pid
// exits, and Windows does so if the supervisor is gone.
func StopVerifiedProcess(pid, _ int, expectedStartTime, _ string, _ time.Duration) (string, error) {
	if pid <= 1 {
		return "gone", nil
	}
	actual, alive, err := ReadProcessStartTime(pid)
	if err != nil {
		return "mismatch", err
	}
	if !alive {
		return "gone", nil
	}
	if expectedStartTime == "" || actual != expectedStartTime {
		return "mismatch", nil
	}

	proc, err := windows.OpenProcess(
		windows.PROCESS_TERMINATE|windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
			return "gone", nil
		}
		return "", err
	}
	defer windows.CloseHandle(proc)
	// Check again through the handle that is about to be used: it cannot change to another process.
	if cur, alive, err := startTimeOf(proc); err != nil {
		return "mismatch", err
	} else if !alive {
		return "gone", nil
	} else if cur != expectedStartTime {
		return "mismatch", nil
	}
	if err := windows.TerminateProcess(proc, 1); err != nil {
		return "", err
	}
	_, _ = windows.WaitForSingleObject(proc, 2000)
	return "killed", nil
}
