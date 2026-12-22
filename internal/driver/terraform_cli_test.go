//go:build unix

package driver

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Ranjandas/urumi/internal/supervisor"
	"github.com/Ranjandas/urumi/pkg/driver"
)

// fakeTerraform writes a script that behaves like terraform and logs its calls and environment.
func fakeTerraform(t *testing.T, name string) (bin, calls string) {
	t.Helper()
	dir := t.TempDir()
	bin, calls = filepath.Join(dir, name), filepath.Join(dir, "calls")
	script := `#!/bin/sh
echo "$1 secret=$TF_VAR_secret workspace=$TF_WORKSPACE lab=$LAB" >> '` + calls + `'
case $1 in
version) echo '{"terraform_version":"1.9.9"}' ;;
apply) echo '{"resources":[{"type":"x"}]}' > terraform.tfstate; echo 'Apply complete' ;;
output) echo '{"host":{"sensitive":false,"value":"10.0.0.1"},"pass":{"sensitive":true,"value":"p"}}' ;;
state) [ -z "$FAIL_PUSH" ] && cp "$3" terraform.tfstate ;;
destroy) grep -o '"type":"[a-z]*"' terraform.tfstate >> "$0.destroyed"; echo '{"resources":[]}' > terraform.tfstate ;;
esac
`
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, calls
}

func TestTerraformUsesTheSameToolAfterRestart(t *testing.T) {
	t.Setenv("TF_VAR_secret", "host-secret")
	t.Setenv("TF_WORKSPACE", "prod")
	ctx := context.Background()
	bin, calls := fakeTerraform(t, "terraform")
	wrong, wrongCalls := fakeTerraform(t, "tofu")
	t.Setenv("PATH", filepath.Dir(wrong)+string(os.PathListSeparator)+os.Getenv("PATH"))

	pack := t.TempDir()
	if err := os.Mkdir(filepath.Join(pack, "infra"), 0o755); err != nil {
		t.Fatal(err)
	}
	state := t.TempDir()
	cfg := driver.DriverConfig{Config: map[string]any{"dir": "./infra", "binary": bin}}
	clean := driver.SessionContext{SessionID: "s1", PackDir: pack, CleanEnv: true, Env: map[string]string{"LAB": "1"}}

	var log []string
	res, err := NewTerraformDriver(state).Provision(ctx, clean, cfg, func(line string) { log = append(log, line) })
	if err != nil {
		t.Fatal(err)
	}
	if res.Outputs["host"] != "10.0.0.1" || len(res.SensitiveOutputs) != 1 || res.SensitiveOutputs[0] != "pass" {
		t.Errorf("outputs = %+v, sensitive = %v", res.Outputs, res.SensitiveOutputs)
	}
	if !strings.Contains(strings.Join(log, "\n"), "Apply complete") {
		t.Errorf("the log lacks terraform's output: %q", log)
	}

	// A new driver has no memory of the session, like after a restart.
	if err := NewTerraformDriver(state).Teardown(ctx, clean, nil); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(calls)
	if got := string(raw); !strings.Contains(got, "destroy ") || strings.Contains(got, "host-secret") ||
		strings.Contains(got, "prod") || !strings.Contains(got, "lab=1") {
		t.Errorf("calls:\n%s", got)
	}
	if _, err := os.Stat(wrongCalls); err == nil {
		t.Error("a different tool from PATH was used")
	}

	normal := driver.SessionContext{SessionID: "s2", PackDir: pack}
	if _, err := NewTerraformDriver(state).Provision(ctx, normal, cfg, nil); err != nil {
		t.Fatal(err)
	}
	if raw, _ := os.ReadFile(calls); !strings.Contains(string(raw), "apply secret=host-secret workspace= ") {
		t.Errorf("a normal environment should pass TF_VAR_ variables but no workspace:\n%s", raw)
	}
	if err := os.Remove(bin); err != nil {
		t.Fatal(err)
	}
	err = NewTerraformDriver(state).Teardown(ctx, normal, nil)
	if err == nil || !strings.Contains(err.Error(), bin) || !strings.Contains(err.Error(), "1.9.9") || !strings.Contains(err.Error(), filepath.Join(state, "s2")) {
		t.Errorf("error should name the missing tool, its version and the state folder: %v", err)
	}
	if !hasTFState(filepath.Join(state, "s2", "tf")) {
		t.Error("the state is gone although the lab was not destroyed")
	}
}

func TestDiscoverOrphansLeavesLabsOfLiveProcessesAlone(t *testing.T) {
	ctx := context.Background()
	state := t.TempDir()
	other := exec.Command("sleep", "60")
	if err := other.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Process.Kill(); _ = other.Wait() }()
	start, ok, err := supervisor.ReadProcessStartTime(other.Process.Pid)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	for name, rec := range map[string]terraformRecord{
		"live":  {OwnerPID: other.Process.Pid, OwnerStart: start},
		"ended": {OwnerPID: other.Process.Pid, OwnerStart: "another time"},
	} {
		dir := filepath.Join(state, name)
		if err := os.MkdirAll(filepath.Join(dir, "tf"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := writeTerraformRecord(dir, rec); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "tf", "terraform.tfstate"), []byte(`{"resources":[{}]}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	found, err := NewTerraformDriver(state).DiscoverOrphans(ctx)
	if err != nil || len(found) != 1 || found[0].SessionID != "ended" {
		t.Errorf("found %+v, %v", found, err)
	}
}

func TestTerraformLabWhoseStateWasNotSaved(t *testing.T) {
	bin, _ := fakeTerraform(t, "terraform")
	base := t.TempDir()
	add := func(id, file, content string) string {
		t.Helper()
		path := filepath.Join(base, id, "tf", file)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := writeTerraformRecord(filepath.Join(base, id), terraformRecord{Binary: bin}); err != nil {
			t.Fatal(err)
		}
		return path
	}
	add("empty", "terraform.tfstate", `{"resources":[]}`)
	add("no-state", "main.tf", "")
	unsaved := add("unsaved", "errored.tfstate", `{"resources":[{"type":"lost"}]}`)
	add("remote", filepath.Join(".terraform", "terraform.tfstate"), `{"backend":{"type":"s3"}}`)
	add("damaged", "terraform.tfstate", `{"resou`)

	d := NewTerraformDriver(base)
	found, err := d.DiscoverOrphans(t.Context())
	var ids []string
	for _, f := range found {
		ids = append(ids, f.SessionID)
	}
	if want := []string{"damaged", "remote", "unsaved"}; err != nil || !slices.Equal(ids, want) {
		t.Fatalf("found %v, %v; want %v", ids, err, want)
	}

	session := driver.SessionContext{SessionID: "unsaved"}
	t.Setenv("FAIL_PUSH", "1")
	failing := session
	failing.Env = map[string]string{"FAIL_PUSH": "1"}
	if err := d.Teardown(t.Context(), failing, nil); err == nil || !strings.Contains(err.Error(), unsaved) {
		t.Errorf("a state that can't be restored gave %v", err)
	}
	if _, err := os.Stat(unsaved); err != nil {
		t.Fatalf("the only record of the lab is gone: %v", err)
	}
	t.Setenv("FAIL_PUSH", "")
	if err := d.Teardown(t.Context(), session, nil); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(bin + ".destroyed"); !strings.Contains(string(got), "lost") {
		t.Errorf("destroy didn't see the resources: %q", got)
	}
}
