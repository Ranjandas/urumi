//go:build unix

package engine

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Ranjandas/urumi/internal/sandbox"
	"github.com/Ranjandas/urumi/internal/store"
	"github.com/Ranjandas/urumi/internal/supervisor"
	"github.com/Ranjandas/urumi/pkg/driver"
	"github.com/Ranjandas/urumi/pkg/schema"
)

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "internal-supervise" {
		if err := supervisor.RunDaemon(os.Stdin, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func buildEngineTestHelper(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "test-helper")
	src := filepath.Join("..", "supervisor", "testdata", "helper")
	cmd := exec.Command("go", "build", "-o", bin, src)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build helper binary: %v\n%s", err, string(out))
	}
	return bin
}

func TestPreflightProcessesRespectsEnvPATH(t *testing.T) {
	toolDir := t.TempDir()
	fakeBin := filepath.Join(toolDir, "my-lab-daemon")
	if err := os.WriteFile(fakeBin, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	packDir := t.TempDir()
	localScript := filepath.Join(packDir, "tools", "run.sh")
	_ = os.MkdirAll(filepath.Dir(localScript), 0o755)
	_ = os.WriteFile(localScript, []byte("#!/bin/sh\nexit 0\n"), 0o755)

	t.Setenv("PATH", toolDir)
	// The tool is in a temporary folder, which the sandbox hides. This test is about PATH and env;
	// TestPreflightCatchesProgramsTheSandboxHides covers the sandbox.
	t.Setenv(sandbox.EnvVar, "off")

	// Allowlist without PATH fails command lookup for bare binary.
	profMissingPath := schema.ProfileSpec{
		Driver: "exec",
		Env: &schema.EnvPolicy{
			Inherit: "allowlist",
			Allow:   []string{"LANG"},
		},
		Processes: []schema.ProcessSpec{
			{Name: "daemon", Command: []string{"my-lab-daemon"}},
		},
	}
	resFail := PreflightProcesses(packDir, profMissingPath)
	if len(resFail) != 1 || resFail[0].OK {
		t.Fatalf("expected missing PATH preflight failure, got %+v", resFail)
	}

	// Allowlist with PATH + relative script succeeds.
	profAllowed := schema.ProfileSpec{
		Driver: "exec",
		Env: &schema.EnvPolicy{
			Inherit: "allowlist",
			Allow:   []string{"PATH"},
		},
		Processes: []schema.ProcessSpec{
			{Name: "daemon", Command: []string{"my-lab-daemon"}},
			{Name: "rel", Command: []string{"./tools/run.sh"}},
		},
	}
	resOK := PreflightProcesses(packDir, profAllowed)
	if len(resOK) != 2 || !resOK[0].OK || !resOK[1].OK {
		t.Fatalf("expected both preflight checks OK, got %+v", resOK)
	}
}

func TestKillSupervisorAndCleanupViaReaper(t *testing.T) {
	ctx := context.Background()
	helperBin := buildEngineTestHelper(t)

	tmp := t.TempDir()
	st, err := store.Open(filepath.Join(tmp, "urumi.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	stateDir := filepath.Join(tmp, "sessions")
	sessDir := filepath.Join(stateDir, "sess-orphan-1")
	pidFile := filepath.Join(tmp, "helper.pid")
	childPIDFile := filepath.Join(tmp, "child.pid")

	mgr, _, err := supervisor.StartProcesses(ctx, supervisor.StartOptions{
		SessionID: "sess-orphan-1",
		StateDir:  sessDir,
		Store:     st,
		Processes: []schema.ProcessSpec{
			{
				Name:    "helper",
				Command: []string{helperBin, "--port", "${{ .ports.http }}", "--pid-file", pidFile, "--child-pid-file", childPIDFile},
				Ports:   []string{"http"},
				Healthcheck: &schema.ProcessHealthcheck{
					HTTP:     "http://127.0.0.1:${{ .ports.http }}/health",
					Interval: "50ms",
					Timeout:  "5s",
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("StartProcesses: %v", err)
	}

	// Simulate detached/crashed supervisor: detach or fetch __supervisor__ PID and SIGKILL it.
	_ = mgr.Detach(ctx)

	recs, err := st.ListSessionProcesses(ctx, "sess-orphan-1")
	if err != nil || len(recs) < 2 {
		t.Fatalf("expected supervisor and helper rows in DB, got %+v err=%v", recs, err)
	}
	var supPID int
	for _, r := range recs {
		if r.Role == "supervisor" {
			supPID = r.PID
		}
	}
	if supPID <= 1 {
		t.Fatalf("expected valid supervisor PID in DB, got %d", supPID)
	}
	_ = syscall.Kill(supPID, syscall.SIGKILL)

	readPID := func(p string) int {
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if raw, err := os.ReadFile(p); err == nil {
				if v, err := strconv.Atoi(strings.TrimSpace(string(raw))); err == nil && v > 1 {
					return v
				}
			}
			time.Sleep(25 * time.Millisecond)
		}
		t.Fatalf("timed out reading PID file %s", p)
		return 0
	}
	hPID := readPID(pidFile)
	cPID := readPID(childPIDFile)
	t.Cleanup(func() {
		_ = syscall.Kill(hPID, syscall.SIGKILL)
		_ = syscall.Kill(cPID, syscall.SIGKILL)
	})

	// Helper and child are still running as orphans.
	if alive, _, _ := supervisor.CheckProcessAlive(hPID, ""); !alive {
		t.Fatalf("expected helper (%d) still running after killing detached supervisor", hPID)
	}
	if alive, _, _ := supervisor.CheckProcessAlive(cPID, ""); !alive {
		t.Fatalf("expected child (%d) still running after killing detached supervisor", cPID)
	}

	// Run Reaper.Discover -> sees orphan process resource -> Reaper.Cleanup -> stops helper and child!
	reaper := NewReaper(st, driver.NewRegistry(), stateDir)
	labs, err := reaper.Discover(ctx)
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if len(labs) != 1 || labs[0].SessionID != "sess-orphan-1" || len(labs[0].Resources) == 0 {
		t.Fatalf("expected discovered orphan process lab, got %+v", labs)
	}

	cleanRes, err := reaper.Cleanup(ctx, labs, false, nil)
	if err != nil {
		t.Fatalf("Reaper Cleanup: %v", err)
	}
	if len(cleanRes) != 1 || !cleanRes[0].Cleaned {
		t.Fatalf("expected Cleaned=true, got %+v", cleanRes)
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		a1, _, _ := supervisor.CheckProcessAlive(hPID, "")
		a2, _, _ := supervisor.CheckProcessAlive(cPID, "")
		if !a1 && !a2 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if a1, _, _ := supervisor.CheckProcessAlive(hPID, ""); a1 {
		t.Fatalf("expected helper (%d) stopped by Reaper cleanup", hPID)
	}
	if a2, _, _ := supervisor.CheckProcessAlive(cPID, ""); a2 {
		t.Fatalf("expected child (%d) stopped by Reaper cleanup", cPID)
	}

	afterRecs, _ := st.ListActiveSessionProcesses(ctx)
	if len(afterRecs) != 0 {
		t.Fatalf("expected 0 running processes after cleanup, got %+v", afterRecs)
	}

	// Verify CleanupSessionProcesses never kills a live process whose start time differs.
	unrelatedPIDFile := filepath.Join(tmp, "unrelated.pid")
	unrelCmd := exec.Command(helperBin, "--sleep", "--pid-file", unrelatedPIDFile)
	if err := unrelCmd.Start(); err != nil {
		t.Fatalf("start unrelated process: %v", err)
	}
	t.Cleanup(func() {
		if unrelCmd.Process != nil {
			_ = unrelCmd.Process.Kill()
			_ = unrelCmd.Wait()
		}
	})
	var unrelPID int
	for i := 0; i < 100; i++ {
		if raw, err := os.ReadFile(unrelatedPIDFile); err == nil {
			if v, err := strconv.Atoi(strings.TrimSpace(string(raw))); err == nil && v > 1 {
				unrelPID = v
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	if unrelPID <= 1 {
		t.Fatal("failed reading unrelated PID")
	}
	_ = st.UpsertSessionProcess(ctx, &store.SessionProcessRecord{
		SessionID: "sess-mismatch",
		Name:      "reused",
		Role:      "process",
		PID:       unrelPID,
		PGID:      unrelPID,
		StartTime: "bogus:0.000",
		Command:   "test-helper",
		State:     "running",
	})
	if err := CleanupSessionProcesses(ctx, st, "sess-mismatch", nil); err != nil {
		t.Fatalf("CleanupSessionProcesses mismatch: %v", err)
	}
	if alive, _, _ := supervisor.CheckProcessAlive(unrelPID, ""); !alive {
		t.Fatalf("unrelated process (%d) MUST NOT be signaled on start time mismatch", unrelPID)
	}
}

func TestApplyProcessTargetBindings(t *testing.T) {
	prof := schema.ProfileSpec{
		Targets: []schema.TargetSpec{
			{
				ID:    "api-ui",
				Label: "Local Dashboard",
				Transport: schema.TransportSpec{
					Type: "http-proxy",
					Port: 4566,
					Path: "/ui",
				},
				Capabilities: schema.TargetCapabilities{WebTab: true},
			},
		},
	}
	out := ApplyProcessTargetBindings(prof, nil, []supervisor.TargetPortBinding{
		{Target: "api-ui", PortName: "http", PortNumber: 54321},
	})
	ep, ok := out["api-ui"]
	if !ok {
		t.Fatal("expected api-ui endpoint created from profile target")
	}
	if ep.Ports["http"] != 54321 || ep.URLs["web"] != "http://127.0.0.1:54321/ui" {
		t.Fatalf("unexpected bound endpoint: %+v", ep)
	}
}
