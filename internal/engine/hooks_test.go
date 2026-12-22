package engine

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/Ranjandas/urumi/pkg/schema"
)

func TestRunHooksEnvOutputRetriesAndSmokeScript(t *testing.T) {
	ctx := context.Background()
	smokeDir := filepath.Join("..", "..", "packs", "smoke-local")
	sessID := "hooktest-" + t.Name()
	sessID = strings.ReplaceAll(sessID, "/", "-")
	workdir := "/tmp/urumi-smoke-" + sessID
	defer os.RemoveAll(workdir)

	var logs []string
	out, err := RunHooks(ctx, "post_start", sessID, smokeDir, []schema.HookSpec{
		{
			Name:    "smoke post-start",
			Run:     "./hooks/post-start.sh",
			Where:   "host",
			Timeout: "10s",
		},
	}, nil, nil, nil, func(line string) {
		logs = append(logs, line)
	})
	if err != nil {
		t.Fatalf("RunHooks smoke script failed: %v (logs=%v)", err, logs)
	}
	if out.Env["SMOKE_SEEDED"] != "1" {
		t.Fatalf("expected SMOKE_SEEDED=1 in env, got %+v", out.Env)
	}
	if _, err := os.Stat(filepath.Join(workdir, ".smoke-secret")); err != nil {
		t.Fatalf("expected .smoke-secret to be created: %v", err)
	}

	// Test retries, JSON output file, continueOnError, and target exec.
	tmpPack := t.TempDir()
	counterFile := filepath.Join(tmpPack, "attempts.txt")
	retryHook := `#!/usr/bin/env sh
set -eu
echo x >> "` + counterFile + `"
COUNT=$(wc -l < "` + counterFile + `" | tr -d ' ')
if [ "$COUNT" -lt 2 ]; then
  exit 1
fi
printf '{"vpc_id":"vpc-999"}\n' > "$URUMI_OUTPUT_FILE"
printf 'HOOK_VAR=ok\n' >> "$URUMI_ENV_FILE"
`
	if err := os.MkdirAll(filepath.Join(tmpPack, "hooks"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmpPack, "hooks", "retry.sh"), []byte(retryHook), 0o755); err != nil {
		t.Fatal(err)
	}

	var targetCalled bool
	out2, err := RunHooks(ctx, "post_start", "s2", tmpPack, []schema.HookSpec{
		{Name: "retryable", Run: "./hooks/retry.sh", Where: "host", Retries: 2, Timeout: "5s"},
		{Name: "optional-fail", Run: "exit 42", Where: "host", ContinueOnError: true, Timeout: "5s"},
		{Name: "target-step", Run: "echo hi-target", Where: "target", Target: "ws", Timeout: "5s"},
	}, nil, nil, func(_ context.Context, targetID, cmd string, env map[string]string) (string, string, int, error) {
		if sep := regexp.MustCompile(`--urumi-[0-9a-f]+--`).FindString(cmd); sep != "" && strings.HasPrefix(cmd, `d="${TMPDIR`) && strings.Contains(cmd, "rm -f") {
			// Urumi reading back the hook's output and variable files, which this hook leaves empty.
			return "\n" + sep + "\n", "", 0, nil
		}
		targetCalled = true
		if targetID != "ws" || env["HOOK_VAR"] != "ok" || env["URUMI_OUTPUT_VPC_ID"] != "vpc-999" {
			t.Fatalf("unexpected target hook args: target=%s env=%+v", targetID, env)
		}
		return "ok", "", 0, nil
	}, nil)
	if err != nil {
		t.Fatalf("RunHooks retry/target failed: %v", err)
	}
	if !targetCalled || out2.Outputs["vpc_id"] != "vpc-999" || out2.Env["HOOK_VAR"] != "ok" {
		t.Fatalf("unexpected hook outputs: targetCalled=%v out=%+v", targetCalled, out2)
	}

	// Timeout enforcement.
	_, err = RunHooks(ctx, "pre_start", "s3", tmpPack, []schema.HookSpec{
		{Name: "slow", Run: "sleep 2", Where: "host", Timeout: "50ms"},
	}, nil, nil, nil, nil)
	if err == nil {
		t.Fatal("expected slow hook to fail due to timeout")
	}
}

func TestHookFilesDoNotLeadOutOfTheirFolder(t *testing.T) {
	secret := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(secret, []byte("TOKEN=canary\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "out")
	if err := os.Symlink(secret, path); err != nil {
		t.Skipf("can't make links here: %v", err)
	}
	if got, err := parseKeyValueFile(path); err == nil {
		t.Errorf("read %v through a link", got)
	}
	if got, err := parseOutputsFile(path); err == nil {
		t.Errorf("read %v through a link", got)
	}
}

func TestHookOutputWithLongLines(t *testing.T) {
	long := strings.Repeat("x", 100<<10)
	got, err := parseKeyValue([]byte("A=" + long + "\nB=2\n"))
	if err != nil || got["A"] != long || got["B"] != "2" {
		t.Errorf("lost part of the values: %v", err)
	}
	var lines []string
	emitLines(func(line string) { lines = append(lines, line) }, "first\r\n"+long+"\n\nlast")
	if !slices.Equal(lines, []string{"first", long, "", "last"}) {
		t.Errorf("the log has %d lines", len(lines))
	}
}
