//go:build unix

package supervisor

import (
	"context"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/Ranjandas/urumi/pkg/schema"
)

// Cleanup after both Urumi and the supervisor were killed: the leader exits on SIGTERM but a
// child in its group ignores it.
func TestStopVerifiedProcessKillsRemainingGroup(t *testing.T) {
	helperBin := buildTestHelper(t)
	childFile := filepath.Join(t.TempDir(), "child.pid")
	cmd := exec.Command("/bin/sh", "-c", `"$0" --sleep --ignore-term --pid-file "$1" & wait`, helperBin, childFile)
	setChildSysProcAttr(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { _ = cmd.Wait() }()
	child := trackPID(t, childFile, "child")
	time.Sleep(200 * time.Millisecond)

	st, _, _ := ReadProcessStartTime(cmd.Process.Pid)
	if status, err := StopVerifiedProcess(cmd.Process.Pid, cmd.Process.Pid, st, "TERM", 2*time.Second); err != nil || status != "stopped" {
		t.Fatalf("StopVerifiedProcess = %q, %v", status, err)
	}
	waitForPIDsGone(t, 2*time.Second, child)
}

func TestStopSignalHUPIsDelivered(t *testing.T) {
	mgr := startLeakTestProcess(t, &schema.ProcessStopSpec{Signal: "HUP", Timeout: "8s"}, "sleep", "60")
	start := time.Now()
	_ = mgr.Stop(context.Background())
	if d := time.Since(start); d > 4*time.Second {
		t.Fatalf("stop with HUP took %s: signal was ignored and escalated to SIGKILL", d)
	}
}
