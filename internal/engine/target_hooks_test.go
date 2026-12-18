//go:build unix

package engine

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/Ranjandas/urumi/pkg/schema"
)

// shellTarget stands in for a target: it runs commands with sh in an environment of their own, with its
// own temporary folder, as docker exec or SSH would.
func shellTarget(t *testing.T) (TargetExecFunc, string) {
	t.Helper()
	tmp := t.TempDir()
	return func(ctx context.Context, targetID, cmd string, env map[string]string) (string, string, int, error) {
		c := exec.CommandContext(ctx, "sh", "-c", cmd)
		c.Env = []string{"PATH=/usr/bin:/bin", "TMPDIR=" + tmp}
		for k, v := range env {
			c.Env = append(c.Env, k+"="+v)
		}
		var stdout, stderr strings.Builder
		c.Stdout, c.Stderr = &stdout, &stderr
		err := c.Run()
		if ee, ok := err.(*exec.ExitError); ok {
			return stdout.String(), stderr.String(), ee.ExitCode(), nil
		}
		return stdout.String(), stderr.String(), 0, err
	}, tmp
}

func TestTargetHooksReportOutputsAndVariables(t *testing.T) {
	run, tmp := shellTarget(t)
	var log []string
	out, err := RunHooks(context.Background(), "post_start", "s1", t.TempDir(), []schema.HookSpec{
		{Name: "report", Where: "target", Target: "box", Run: `echo seeding
printf 'workdir=/workspace\nmarker=ok\n' >> "$URUMI_OUTPUT_FILE"
echo 'GREETING=hello' >> "$URUMI_ENV_FILE"`},
		{Name: "json", Where: "target", Target: "box", Run: `printf '{"port": 8080, "seen": "%s %s"}' "$URUMI_OUTPUT_WORKDIR" "$GREETING" > "$URUMI_OUTPUT_FILE"`},
		{Name: "nothing", Where: "target", Target: "box", Run: `true`},
	}, nil, nil, run, func(line string) { log = append(log, line) })
	if err != nil {
		t.Fatal(err)
	}
	if out.Outputs["workdir"] != "/workspace" || out.Outputs["marker"] != "ok" || out.Outputs["port"] != float64(8080) {
		t.Errorf("outputs = %v", out.Outputs)
	}
	if out.Outputs["seen"] != "/workspace hello" {
		t.Errorf("a later hook didn't see the earlier one's output and variable: %v", out.Outputs["seen"])
	}
	if out.Env["GREETING"] != "hello" {
		t.Errorf("env = %v", out.Env)
	}
	if joined := strings.Join(log, "\n"); !strings.Contains(joined, "seeding") || strings.Contains(joined, "--urumi-") {
		t.Errorf("log shows the hook's output, and only that:\n%s", joined)
	}
	if left, _ := os.ReadDir(tmp); len(left) != 0 {
		t.Errorf("the hooks' files were left in the target: %v", left)
	}
}

func TestAFailedTargetHookReportsNothing(t *testing.T) {
	run, tmp := shellTarget(t)
	out, err := RunHooks(context.Background(), "post_start", "s1", t.TempDir(), []schema.HookSpec{
		{Name: "fails", Where: "target", Target: "box", Run: `echo half=done >> "$URUMI_OUTPUT_FILE"; exit 3`},
	}, nil, nil, run, nil)
	if err == nil || !strings.Contains(err.Error(), "status 3") {
		t.Fatalf("err = %v", err)
	}
	if _, ok := out.Outputs["half"]; ok {
		t.Errorf("a failed hook's outputs were kept: %v", out.Outputs)
	}
	if left, _ := os.ReadDir(tmp); len(left) != 0 {
		t.Errorf("the hook's files were left in the target: %v", left)
	}
}
