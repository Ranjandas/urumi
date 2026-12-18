//go:build darwin || linux

package driver

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Ranjandas/urumi/internal/sandbox"
	"github.com/Ranjandas/urumi/pkg/driver"
)

// Terraform runs the pack's configuration and providers, so it runs in the session's sandbox. It may
// write its own work folder, which holds the lab's state, but not read the person's files.
func TestTerraformRunsInTheSandbox(t *testing.T) {
	if err := sandbox.Available(); err != nil {
		if os.Getenv("URUMI_SANDBOX_REQUIRED") != "" {
			t.Fatalf("the sandbox must run here, but %v", err)
		}
		t.Skipf("the sandbox can't run here: %v", err)
	}
	t.Setenv(sandbox.EnvVar, "on")
	base := t.TempDir()
	stateBase := filepath.Join(base, "state")
	sessionDir := filepath.Join(stateBase, "s1")
	pack := filepath.Join(base, "pack")
	if err := os.MkdirAll(filepath.Join(pack, "infra"), 0o755); err != nil {
		t.Fatal(err)
	}
	// A file the sandbox must keep from Terraform: outside the session's folders.
	secret := filepath.Join(base, "secret.txt")
	if err := os.WriteFile(secret, []byte("host-secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	// The stand-in program lives in the session's tmp folder, which the sandbox lets it read.
	tmp := filepath.Join(sessionDir, "tmp")
	if err := os.MkdirAll(tmp, 0o700); err != nil {
		t.Fatal(err)
	}
	bin, calls := filepath.Join(tmp, "terraform"), filepath.Join(tmp, "calls")
	script := `#!/bin/sh
if cat '` + secret + `' >/dev/null 2>&1; then echo "$1 read-secret" >> '` + calls + `'; else echo "$1 no-secret" >> '` + calls + `'; fi
case $1 in
version) echo '{"terraform_version":"1.9.9"}' ;;
apply) echo '{"resources":[{"type":"x"}]}' > terraform.tfstate; echo 'Apply complete' ;;
output) echo '{"host":{"sensitive":false,"value":"10.0.0.1"}}' ;;
destroy) echo '{"resources":[]}' > terraform.tfstate ;;
esac
`
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	ctx := sandbox.WithPolicy(context.Background(), sandbox.ForSession(sessionDir, pack))
	cfg := driver.DriverConfig{Config: map[string]any{"dir": "./infra", "binary": bin}}
	session := driver.SessionContext{SessionID: "s1", PackDir: pack, StateDir: sessionDir, CleanEnv: true}
	d := NewTerraformDriver(stateBase)
	res, err := d.Provision(ctx, session, cfg, nil)
	if err != nil {
		t.Fatalf("provision in the sandbox: %v", err)
	}
	if res.Outputs["host"] != "10.0.0.1" {
		t.Errorf("outputs = %+v", res.Outputs)
	}
	if _, err := os.Stat(filepath.Join(sessionDir, "tf", "terraform.tfstate")); err != nil {
		t.Errorf("terraform couldn't write its work folder: %v", err)
	}
	log, err := os.ReadFile(calls)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(log), "read-secret") || !strings.Contains(string(log), "apply no-secret") {
		t.Errorf("calls:\n%s", log)
	}
	// Teardown removes the session's folder, calls and all, once destroy succeeds.
	if err := d.Teardown(ctx, session, nil); err != nil {
		t.Fatalf("teardown in the sandbox: %v", err)
	}
}

// Without a policy, a sandboxed computer doesn't run Terraform at all.
func TestTerraformNeedsASandboxPolicy(t *testing.T) {
	t.Setenv(sandbox.EnvVar, "on")
	pack := t.TempDir()
	if err := os.Mkdir(filepath.Join(pack, "infra"), 0o755); err != nil {
		t.Fatal(err)
	}
	bin, calls := fakeTerraform(t, "terraform")
	cfg := driver.DriverConfig{Config: map[string]any{"dir": "./infra", "binary": bin}}
	_, err := NewTerraformDriver(t.TempDir()).Provision(context.Background(), driver.SessionContext{SessionID: "s1", PackDir: pack}, cfg, nil)
	if err == nil || !strings.Contains(err.Error(), "no sandbox policy") {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(calls); err == nil {
		t.Error("terraform ran without a sandbox policy")
	}
}

// A terraform in a folder the sandbox hides can't run there. Urumi says so, and where to install it.
func TestTerraformInAHiddenFolderIsExplained(t *testing.T) {
	if err := sandbox.Available(); err != nil {
		t.Skipf("the sandbox can't run here: %v", err)
	}
	t.Setenv(sandbox.EnvVar, "on")
	base := t.TempDir()
	sessionDir := filepath.Join(base, "state", "s1")
	pack := filepath.Join(base, "pack")
	if err := os.MkdirAll(filepath.Join(pack, "infra"), 0o755); err != nil {
		t.Fatal(err)
	}
	// The temporary folder is hidden in the sandbox, as the person's home folder is.
	bin, calls := fakeTerraform(t, "tofu")
	ctx := sandbox.WithPolicy(context.Background(), sandbox.ForSession(sessionDir, pack))
	cfg := driver.DriverConfig{Config: map[string]any{"dir": "./infra", "binary": bin}}
	session := driver.SessionContext{SessionID: "s1", PackDir: pack, StateDir: sessionDir}
	_, err := NewTerraformDriver(filepath.Join(base, "state")).Provision(ctx, session, cfg, nil)
	if err == nil || !strings.Contains(err.Error(), "which Urumi's sandbox hides") || !strings.Contains(err.Error(), "package manager") {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(calls); err == nil {
		t.Error("the hidden terraform ran")
	}
}
