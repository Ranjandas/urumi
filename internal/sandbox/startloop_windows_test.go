package sandbox

// Experiment for #81. Lives only on a research branch; not for main.
// Starts a program in the sandbox many times and counts how each start ends.

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"testing"
	"time"
)

func TestStartLoop(t *testing.T) {
	n, _ := strconv.Atoi(os.Getenv("URUMI_START_LOOP"))
	if n == 0 {
		t.Skip("URUMI_START_LOOP isn't set")
	}
	needSandbox(t)
	t.Setenv(EnvVar, "on")
	l := newLab(t)
	must(t, os.MkdirAll(l.policy.Workspace, 0o700))
	argv := []string{"sh", "-c", "exit 7"}
	if os.Getenv("URUMI_START_KIND") == "native" {
		argv = []string{"cmd.exe", "/c", "exit 7"}
	}
	codes := map[string]int{}
	retryOK, retryBad, shellCheck := 0, 0, 0
	once := func() string {
		cmd := exec.Command(argv[0], argv[1:]...)
		cmd.Dir = l.policy.Workspace
		if err := Wrap(WithPolicy(context.Background(), l.policy), cmd); err != nil {
			// Urumi's own one-time check of sh failed. Forget it, or every later start fails too.
			shellCheck++
			shellMu.Lock()
			shellChecks = map[string]error{}
			shellMu.Unlock()
			return "wrap: " + err.Error()
		}
		out, err := cmd.CombinedOutput()
		if cmd.ProcessState == nil {
			return fmt.Sprint(err)
		}
		if c := cmd.ProcessState.ExitCode(); c != 7 {
			return fmt.Sprintf("0x%x out=%.80q", uint32(c), out)
		}
		return "ok"
	}
	start := time.Now()
	for i := 0; i < n; i++ {
		r := once()
		codes[r]++
		if r != "ok" {
			if once() == "ok" {
				retryOK++
			} else {
				retryBad++
			}
		}
	}
	t.Logf("RESULT starts=%d ok=%d results=%v retryOK=%d retryBad=%d shellCheckFailures=%d took=%v", n, codes["ok"], codes, retryOK, retryBad, shellCheck, time.Since(start).Round(time.Second))
}
