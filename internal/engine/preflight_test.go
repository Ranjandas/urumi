package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Ranjandas/urumi/internal/sandbox"
	"github.com/Ranjandas/urumi/pkg/driver"
	"github.com/Ranjandas/urumi/pkg/schema"
)

type preflightDriver struct {
	driver.Driver
	err error
}

func (d preflightDriver) Preflight(context.Context, driver.DriverConfig) ([]driver.PreflightResult, error) {
	return []driver.PreflightResult{{Name: "docker", OK: true}}, d.err
}

func TestRunPreflightChecksSettings(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses shell scripts as programs")
	}
	bin := t.TempDir()
	ran := filepath.Join(bin, "ran")
	for name, script := range map[string]string{
		"docker":   "exit 0",
		"tool":     `[ "$1" = --version ] && echo "tool v1.10.2-linux-amd64 (2024)"`,
		"subcmd":   `[ "$1 $2" = "version --client" ] && echo "Client: 2.5"`,
		"silent":   "echo hello",
		"tampered": "touch " + ran,
	} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	t.Setenv("URUMI_TEST_SET", "x")
	optional := false

	const (
		ready = iota
		warning
		blocked
		absent
	)
	run := func(t *testing.T, pf schema.Preflight, name string) (int, driver.PreflightResult) {
		t.Helper()
		results, err := RunPreflight(context.Background(), preflightDriver{}, driver.DriverConfig{Driver: "exec", Preflight: &pf}, t.TempDir(), t.TempDir(), schema.ProfileSpec{}, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range results {
			if r.Name != name {
				continue
			}
			switch {
			case !r.OK:
				return blocked, r
			case r.Warning:
				return warning, r
			default:
				return ready, r
			}
		}
		return absent, driver.PreflightResult{}
	}

	for label, tc := range map[string]struct {
		bin  schema.BinaryReq
		want int
	}{
		"missing":                {schema.BinaryReq{Name: "does-not-exist"}, blocked},
		"missing optional":       {schema.BinaryReq{Name: "does-not-exist", Required: &optional}, warning},
		"present":                {schema.BinaryReq{Name: "tool"}, ready},
		"new enough":             {schema.BinaryReq{Name: "tool", MinVersion: "1.10.2"}, ready},
		"two part minimum":       {schema.BinaryReq{Name: "tool", MinVersion: "1.9"}, ready},
		"too old":                {schema.BinaryReq{Name: "tool", MinVersion: "1.11"}, blocked},
		"too old optional":       {schema.BinaryReq{Name: "tool", MinVersion: "2", Required: &optional}, warning},
		"versionArgs":            {schema.BinaryReq{Name: "subcmd", MinVersion: "2.5", VersionArgs: []string{"version", "--client"}}, ready},
		"unreadable version":     {schema.BinaryReq{Name: "silent", MinVersion: "1.0"}, warning},
		"unsafe versionArgs":     {schema.BinaryReq{Name: "tampered", MinVersion: "1.0", VersionArgs: []string{"-c", "anything"}}, warning},
		"reported by driver":     {schema.BinaryReq{Name: "docker"}, absent},
		"driver's, with version": {schema.BinaryReq{Name: "docker", MinVersion: "1.0"}, warning},
	} {
		t.Run(label, func(t *testing.T) {
			got, r := run(t, schema.Preflight{Binaries: []schema.BinaryReq{tc.bin}}, "binary."+tc.bin.Name)
			if got != tc.want {
				t.Errorf("got %d, want %d: %+v", got, tc.want, r)
			}
			if got == blocked && r.FixHint == "" {
				t.Error("blocking row has no fix hint")
			}
		})
	}
	if _, err := os.Stat(ran); err == nil {
		t.Error("a program ran with versionArgs that are not allowed")
	}

	env := schema.Preflight{EnvVars: []string{"URUMI_TEST_SET", "URUMI_TEST_UNSET"}}
	if got, _ := run(t, env, "env.URUMI_TEST_SET"); got != ready {
		t.Errorf("set variable: got %d", got)
	}
	if got, _ := run(t, env, "env.URUMI_TEST_UNSET"); got != blocked {
		t.Errorf("unset variable: got %d", got)
	}

	for _, tc := range []struct{ need, want int }{{1, ready}, {1 << 40, warning}} {
		res := schema.Preflight{Resources: &schema.ResourceReq{MinMemoryMB: tc.need, MinDiskMB: tc.need}}
		for _, name := range []string{"resources.memory", "resources.disk"} {
			if got, r := run(t, res, name); got != tc.want {
				t.Errorf("%s with minimum %d: got %d, want %d: %+v", name, tc.need, got, tc.want, r)
			}
		}
	}
}

// A pack chooses the program, and these checks run before anyone trusts the pack.
func TestBinaryVersionLimitsOutput(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses shell scripts as programs")
	}
	dir := t.TempDir()
	for name, tc := range map[string]struct{ script, want string }{
		"endless":         {"exec yes x", ""},
		"endless-stderr":  {"exec yes x >&2", ""},
		"version-first":   {"echo tool 1.2.3; exec yes x", "1.2.3"},
		"ignores-signals": {"trap '' PIPE TERM INT; while :; do echo xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx; done 2>/dev/null", ""},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(dir, name)
			if err := os.WriteFile(path, []byte("#!/bin/sh\n"+tc.script+"\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			got, err := binaryVersion(context.Background(), schema.BinaryReq{Name: name}, path)
			if got != tc.want || (err == nil) != (tc.want != "") {
				t.Errorf("got %q, %v; want %q", got, err, tc.want)
			}
			if err != nil && !strings.Contains(err.Error(), "first 64 KB") {
				t.Errorf("stopped for another reason: %v", err)
			}
		})
	}

	out := &versionOutput{stop: func() {}}
	for range 3 {
		_, _ = out.Write(make([]byte, 40<<10))
	}
	if !out.full || out.buf.Len() != maxVersionOutput {
		t.Errorf("kept %d bytes, full = %v", out.buf.Len(), out.full)
	}
}

// A profile that asks for Docker can't run sandboxed on Windows yet. The scenario page says so before
// Start, instead of the lab failing at its first command.
func TestRunPreflightBlocksWhatTheSandboxCantGive(t *testing.T) {
	t.Setenv(sandbox.EnvVar, "")
	prof := schema.ProfileSpec{Driver: "docker-compose", Sandbox: &schema.SandboxSpec{Docker: true}}
	results, err := RunPreflight(context.Background(), preflightDriver{}, driver.DriverConfig{}, "", "", prof, nil)
	if err != nil {
		t.Fatal(err)
	}
	var blocked *driver.PreflightResult
	for i := range results {
		if results[i].Name == "sandbox" {
			blocked = &results[i]
		}
	}
	if runtime.GOOS != "windows" {
		if blocked != nil {
			t.Fatalf("want no sandbox check where the sandbox can give Docker, got %+v", *blocked)
		}
		return
	}
	if blocked == nil || blocked.OK || !strings.Contains(blocked.Message, "Docker on Windows") {
		t.Fatalf("want a failed sandbox check, got %+v", results)
	}

	// With the sandbox off, nothing needs giving.
	t.Setenv(sandbox.EnvVar, "off")
	results, _ = RunPreflight(context.Background(), preflightDriver{}, driver.DriverConfig{}, "", "", prof, nil)
	for _, r := range results {
		if r.Name == "sandbox" {
			t.Fatalf("want no sandbox check with the sandbox off, got %+v", r)
		}
	}
}

func TestRunPreflightKeepsResultsWhenDriverFails(t *testing.T) {
	cfg := driver.DriverConfig{Preflight: &schema.Preflight{EnvVars: []string{"URUMI_TEST_UNSET"}}}
	results, err := RunPreflight(context.Background(), preflightDriver{err: errors.New("boom")}, cfg, "", "", schema.ProfileSpec{}, nil)
	if err == nil || len(results) != 1 || !strings.HasPrefix(results[0].Name, "env.") {
		t.Fatalf("results = %+v, err = %v", results, err)
	}
}

// A version check runs before the person trusts the pack. With an argument such as "version", sh, python3
// or node would run a file of that name from the current folder, which may be the pack.
func TestBinaryVersionDoesNotRunFilesFromTheCurrentFolder(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses sh")
	}
	dir := t.TempDir()
	marker := filepath.Join(t.TempDir(), "ran")
	script := "#!/bin/sh\ntouch '" + marker + "'\necho 1.0.0\n"
	if err := os.WriteFile(filepath.Join(dir, "version"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	_, _ = binaryVersion(context.Background(), schema.BinaryReq{Name: "sh", VersionArgs: []string{"version"}}, "/bin/sh")
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("the version check ran a file from the current folder")
	}
}
