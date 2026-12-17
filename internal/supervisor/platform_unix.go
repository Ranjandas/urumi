//go:build unix

package supervisor

import (
	"errors"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

// surviveHangup keeps the supervisor alive when its terminal closes (SIGHUP) or when Urumi
// dies and stdout becomes a broken pipe (SIGPIPE, which Go treats as fatal on fd 1). The signals
// are caught and dropped rather than ignored, because lab processes would inherit an ignored
// signal and `stop.signal: HUP` would then do nothing.
func surviveHangup() {
	signal.Notify(make(chan os.Signal, 1), syscall.SIGHUP, syscall.SIGPIPE)
}

// killGroup sends SIGKILL to whatever is left in a process group whose leader has just exited.
func killGroup(pgid int) {
	if pgid > 1 {
		_ = syscall.Kill(-pgid, syscall.SIGKILL)
	}
}

func stopSignals() []os.Signal {
	return []os.Signal{syscall.SIGTERM, os.Interrupt}
}

func setSupervisorSysProcAttr(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}

func setChildSysProcAttr(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// adoptChild does nothing: setChildSysProcAttr already put the child in its own process group.
func adoptChild(int) error { return nil }

func currentProcessInfo() (pid, pgid int, startTime string) {
	pid = os.Getpid()
	pgid, err := syscall.Getpgid(pid)
	if err != nil || pgid <= 0 {
		pgid = pid
	}
	st, _, _ := ReadProcessStartTime(pid)
	return pid, pgid, st
}

func childProcessGroup(pid int) int {
	if pgid, err := syscall.Getpgid(pid); err == nil && pgid > 0 {
		return pgid
	}
	return pid
}

func parseSignal(name string) syscall.Signal {
	switch strings.ToUpper(strings.TrimSpace(name)) {
	case "", "TERM", "SIGTERM":
		return syscall.SIGTERM
	case "INT", "SIGINT":
		return syscall.SIGINT
	case "HUP", "SIGHUP":
		return syscall.SIGHUP
	case "KILL", "SIGKILL":
		return syscall.SIGKILL
	default:
		return syscall.SIGTERM
	}
}

func sendGroupSignal(pid, pgid int, sig syscall.Signal) error {
	target := pid
	if pgid > 1 {
		if err := syscall.Kill(-pgid, sig); err == nil || !errors.Is(err, syscall.ESRCH) {
			return err
		}
	}
	if target > 1 {
		return syscall.Kill(target, sig)
	}
	return nil
}

func waitOrEscalateDone(pid, pgid int, sigName string, timeout time.Duration, done <-chan struct{}) {
	sig := parseSignal(sigName)
	_ = sendGroupSignal(pid, pgid, sig)
	if sig == syscall.SIGKILL {
		killGroup(pgid)
		select {
		case <-done:
		case <-time.After(2 * time.Second):
		}
		return
	}
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	select {
	case <-done:
		// The leader is gone; children must not outlive it.
		killGroup(pgid)
		return
	case <-time.After(timeout):
		_ = sendGroupSignal(pid, pgid, syscall.SIGKILL)
		select {
		case <-done:
		case <-time.After(2 * time.Second):
		}
	}
}

// StopVerifiedProcess stops a process group only if pid's start time still matches expectedStartTime.
// Returns one of "stopped", "killed", "gone", or "mismatch".
func StopVerifiedProcess(pid, pgid int, expectedStartTime, sigName string, timeout time.Duration) (string, error) {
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

	sig := parseSignal(sigName)
	if timeout <= 0 {
		timeout = 10 * time.Second
	}

	if err := sendGroupSignal(pid, pgid, sig); err != nil {
		if errors.Is(err, syscall.ESRCH) {
			return "gone", nil
		}
		return "", err
	}

	pollUntilGone := func(limit time.Duration) bool {
		deadline := time.Now().Add(limit)
		for time.Now().Before(deadline) {
			cur, stillAlive, rErr := ReadProcessStartTime(pid)
			if rErr != nil || !stillAlive || cur != expectedStartTime {
				return true
			}
			time.Sleep(25 * time.Millisecond)
		}
		cur, stillAlive, rErr := ReadProcessStartTime(pid)
		return rErr != nil || !stillAlive || cur != expectedStartTime
	}

	if sig == syscall.SIGKILL {
		pollUntilGone(2 * time.Second)
		return "killed", nil
	}

	if pollUntilGone(timeout) {
		// Children must not outlive the leader. Skip the signal if the PID is already in use
		// again, because the group could then belong to an unrelated process.
		if _, inUse, rErr := ReadProcessStartTime(pid); rErr == nil && !inUse {
			killGroup(pgid)
		}
		return "stopped", nil
	}

	cur, stillAlive, rErr := ReadProcessStartTime(pid)
	if rErr != nil || !stillAlive || cur != expectedStartTime {
		return "stopped", nil
	}
	_ = sendGroupSignal(pid, pgid, syscall.SIGKILL)
	pollUntilGone(2 * time.Second)
	return "killed", nil
}
