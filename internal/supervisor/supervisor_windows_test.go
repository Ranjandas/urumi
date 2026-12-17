package supervisor

import (
	"context"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Ranjandas/urumi/pkg/schema"
	"golang.org/x/sys/windows"
)

// TERM reaches the program as Ctrl+Break, so it can shut down cleanly well before the timeout.
func TestStopSendsCtrlBreak(t *testing.T) {
	helperBin := buildTestHelper(t)
	tmp := t.TempDir()
	mgr := startLeakTestProcess(t, &schema.ProcessStopSpec{Signal: "TERM", Timeout: "1s"},
		helperBin, "--ignore-term", "--pid-file", filepath.Join(tmp, "svc.pid"))
	logPath := mgr.active["svc"].logPath

	start := time.Now()
	_ = mgr.Stop(context.Background())
	if d := time.Since(start); d < 900*time.Millisecond {
		t.Fatalf("stopped after %s, without waiting for the timeout", d)
	}
	if log := strings.Join(ReadLastLogLines(logPath, 5), "\n"); !strings.Contains(log, "ignoring stop request") {
		t.Fatalf("the program was never asked to stop, log: %q", log)
	}
}

// Ctrl+C in the terminal running `urumi ui` tears the lab down.
func TestInterruptedUrumiStopsHelperAndChild(t *testing.T) {
	urumiBin := buildRealUrumiBinary(t)
	helperBin := buildTestHelper(t)
	tmp := t.TempDir()
	pidFile, childFile := filepath.Join(tmp, "helper.pid"), filepath.Join(tmp, "child.pid")
	packDir := writeSupervisedTestPack(t, helperBin, pidFile, childFile, "2s")

	cmd, baseURL, token := startRealUrumiServer(t, urumiBin, packDir, func(a *syscall.SysProcAttr) {
		a.CreationFlags = windows.CREATE_NEW_PROCESS_GROUP
	})
	_ = createAndWaitSessionActive(t, baseURL, token)
	svc, child := trackPID(t, pidFile, "helper"), trackPID(t, childFile, "child")

	// Ctrl+C cannot be sent to a single process group. Go reports Ctrl+Break as the same signal.
	if err := windows.GenerateConsoleCtrlEvent(windows.CTRL_BREAK_EVENT, uint32(cmd.Process.Pid)); err != nil {
		t.Fatal(err)
	}
	waitForPIDsGone(t, 15*time.Second, svc, child)
}

func TestResolveExecutableAddsSuffix(t *testing.T) {
	helperBin := buildTestHelper(t)
	dir, name := filepath.Split(strings.TrimSuffix(helperBin, ".exe"))
	if got, err := ResolveExecutable(name, dir, "", ""); err != nil || !strings.EqualFold(filepath.Clean(got), helperBin) {
		t.Fatalf("ResolveExecutable(%q) = %q, %v", name, got, err)
	}
}
