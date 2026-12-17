package supervisor

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/Ranjandas/urumi/pkg/schema"
)

type pidCheck = struct {
	pid       int
	startTime string
	label     string
}

func trackPID(t *testing.T, pidFile, label string) pidCheck {
	t.Helper()
	pid := readPIDFile(t, pidFile, 5*time.Second)
	st, alive, err := ReadProcessStartTime(pid)
	if err != nil || !alive {
		t.Fatalf("expected %s (pid=%d) to be running: err=%v", label, pid, err)
	}
	t.Cleanup(func() { _, _ = StopVerifiedProcess(pid, 0, st, "KILL", time.Second) })
	return pidCheck{pid, st, label}
}

func startLeakTestProcess(t *testing.T, stop *schema.ProcessStopSpec, command ...string) *Manager {
	t.Helper()
	dir := t.TempDir()
	mgr, _, err := StartProcesses(context.Background(), StartOptions{
		SessionID: "leak", PackDir: dir, Workspace: dir, StateDir: dir,
		Processes: []schema.ProcessSpec{{Name: "svc", Command: command, Stop: stop}},
	})
	if err != nil {
		t.Fatalf("StartProcesses: %v", err)
	}
	t.Cleanup(func() { _ = mgr.Stop(context.Background()) })
	return mgr
}

// When Urumi dies, both supervisor pipes break. Output written by a process during shutdown
// must not kill the supervisor with SIGPIPE before it has escalated to SIGKILL.
func TestSupervisorSurvivesBrokenStdoutDuringShutdown(t *testing.T) {
	helperBin := buildTestHelper(t)
	tmp := t.TempDir()
	pidFile := filepath.Join(tmp, "svc.pid")

	sup := exec.Command(os.Args[0], "internal-supervise")
	setSupervisorSysProcAttr(sup)
	stdin, err := sup.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := sup.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := sup.Start(); err != nil {
		t.Fatal(err)
	}
	if err := json.NewEncoder(stdin).Encode(supervisorCmd{
		Type: "start", Name: "svc", StopTimeoutMs: 1000,
		// Logs a line on SIGTERM and keeps running, so SIGKILL is required.
		Command: []string{helperBin, "--ignore-term", "--pid-file", pidFile},
	}); err != nil {
		t.Fatal(err)
	}
	svc := trackPID(t, pidFile, "svc")
	time.Sleep(200 * time.Millisecond) // let the helper install its SIGTERM handler

	_ = stdout.Close()
	_ = stdin.Close()
	if err := sup.Wait(); err != nil {
		t.Errorf("supervisor did not exit cleanly: %v", err)
	}
	waitForPIDsGone(t, time.Second, svc)
}

func TestCrashedProcessDoesNotLeaveChildrenBehind(t *testing.T) {
	helperBin := buildTestHelper(t)
	tmp := t.TempDir()
	pidFile, childFile := filepath.Join(tmp, "svc.pid"), filepath.Join(tmp, "child.pid")
	mgr := startLeakTestProcess(t, nil, helperBin, "--pid-file", pidFile, "--child-pid-file", childFile)
	svc, child := trackPID(t, pidFile, "svc"), trackPID(t, childFile, "child")

	if err := forceKill(svc.pid); err != nil {
		t.Fatal(err)
	}
	waitForPIDsGone(t, 2*time.Second, svc)
	_ = mgr.Stop(context.Background())
	waitForPIDsGone(t, 2*time.Second, child)
}

func TestStopAfterSupervisorDiedStopsProcesses(t *testing.T) {
	helperBin := buildTestHelper(t)
	tmp := t.TempDir()
	pidFile, childFile := filepath.Join(tmp, "svc.pid"), filepath.Join(tmp, "child.pid")
	mgr := startLeakTestProcess(t, nil, helperBin, "--pid-file", pidFile, "--child-pid-file", childFile)
	svc, child := trackPID(t, pidFile, "svc"), trackPID(t, childFile, "child")

	if err := forceKill(mgr.supPID); err != nil {
		t.Fatal(err)
	}
	<-mgr.readLoopDone
	_ = mgr.Stop(context.Background())
	waitForPIDsGone(t, 2*time.Second, svc, child)
}

// A kept lab outlives Urumi. Stopping it later must also stop what its processes started.
func TestDetachedProcessSurvivesAndCanBeStopped(t *testing.T) {
	helperBin := buildTestHelper(t)
	tmp := t.TempDir()
	pidFile, childFile := filepath.Join(tmp, "svc.pid"), filepath.Join(tmp, "child.pid")
	mgr := startLeakTestProcess(t, nil, helperBin, "--pid-file", pidFile, "--child-pid-file", childFile)
	svc, child := trackPID(t, pidFile, "svc"), trackPID(t, childFile, "child")

	if err := mgr.Detach(context.Background()); err != nil {
		t.Fatal(err)
	}
	time.Sleep(500 * time.Millisecond)
	for _, p := range []pidCheck{svc, child} {
		if alive, mismatch, err := CheckProcessAlive(p.pid, p.startTime); !alive || mismatch || err != nil {
			t.Fatalf("%s did not survive detach: alive=%v mismatch=%v err=%v", p.label, alive, mismatch, err)
		}
	}
	if status, err := StopVerifiedProcess(svc.pid, svc.pid, svc.startTime, "TERM", 5*time.Second); err != nil || (status != "stopped" && status != "killed") {
		t.Fatalf("StopVerifiedProcess = %q, %v", status, err)
	}
	waitForPIDsGone(t, 3*time.Second, svc, child)
}
