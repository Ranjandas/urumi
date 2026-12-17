package driver

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"

	"github.com/Ranjandas/urumi/pkg/driver"
	"github.com/Ranjandas/urumi/pkg/schema"
)

func TestTerraformDriverHelpersAndOrphans(t *testing.T) {
	ctx := context.Background()
	baseDir := t.TempDir()
	d := NewTerraformDriver(baseDir)

	// Verify Preflight reports costWarning. The engine checks envVars for every driver.
	pre, err := d.Preflight(ctx, driver.DriverConfig{
		Preflight: &schema.Preflight{
			CostWarning: "Provisions billable AWS EC2 instances.",
		},
	})
	if err != nil {
		t.Fatalf("Preflight: %v", err)
	}
	var sawCost bool
	for _, r := range pre {
		if r.Name == "cloud.costWarning" && r.Message != "" {
			sawCost = true
		}
	}
	if !sawCost {
		t.Fatalf("expected costWarning in preflight: %+v", pre)
	}

	// Verify stageInfraDir excludes graders/solutions.
	src := t.TempDir()
	_ = os.MkdirAll(filepath.Join(src, "graders"), 0o755)
	_ = os.MkdirAll(filepath.Join(src, "solutions"), 0o755)
	_ = os.WriteFile(filepath.Join(src, "main.tf"), []byte(`# ok`), 0o600)
	_ = os.WriteFile(filepath.Join(src, "graders", "secret.sh"), []byte(`secret`), 0o600)
	_ = os.WriteFile(filepath.Join(src, "solutions", "solve.sh"), []byte(`solve`), 0o600)

	dst := filepath.Join(baseDir, "s1", "tf")
	if err := stageInfraDir(src, dst); err != nil {
		t.Fatalf("stageInfraDir: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dst, "main.tf")); err != nil {
		t.Fatalf("expected main.tf staged: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dst, "graders")); !os.IsNotExist(err) {
		t.Fatal("graders dir must not be staged")
	}
	if _, err := os.Stat(filepath.Join(dst, "solutions")); !os.IsNotExist(err) {
		t.Fatal("solutions dir must not be staged")
	}

	// Verify outputMapping and urumi_targets target resolution.
	prov := resolveTerraformTargets(driver.DriverConfig{
		Targets: []schema.TargetSpec{
			{ID: "ws", Label: "Workstation", Transport: schema.TransportSpec{Type: "ssh", User: "ubuntu", Port: 22}},
		},
		OutputMapping: map[string]string{
			"targets.ws.publicHost": "bastion_ip",
		},
	}, map[string]any{
		"bastion_ip": "54.183.10.2",
		"urumi_targets": map[string]any{
			"ws": map[string]any{"host": "10.0.1.5", "port": float64(2222)},
		},
	})
	if prov.Targets["ws"].Host != "10.0.1.5" || prov.Targets["ws"].PublicHost != "54.183.10.2" || prov.Targets["ws"].Transport.Port != 2222 {
		t.Fatalf("unexpected resolved target: %+v", prov.Targets["ws"])
	}

	// Verify DiscoverOrphans detects non-empty terraform.tfstate.
	if err := os.WriteFile(filepath.Join(dst, "terraform.tfstate"), []byte(`{"version":4,"resources":[{"type":"null_resource"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	orphans, err := d.DiscoverOrphans(ctx)
	if err != nil || len(orphans) != 1 || orphans[0].SessionID != "s1" {
		t.Fatalf("expected 1 orphan session s1, got %+v err=%v", orphans, err)
	}
}

func TestTerraformDriverLiveOptional(t *testing.T) {
	if _, err := exec.LookPath("tofu"); err != nil {
		if _, err2 := exec.LookPath("terraform"); err2 != nil {
			t.Skip("neither tofu nor terraform installed locally; skipping live apply/destroy test")
		}
	}

	ctx := context.Background()
	packDir := t.TempDir()
	infraDir := filepath.Join(packDir, "infra")
	_ = os.MkdirAll(infraDir, 0o755)
	_ = os.WriteFile(filepath.Join(infraDir, "main.tf"), []byte(`
output "greeting" {
  value = "hello-urumi"
}
`), 0o600)

	d := NewTerraformDriver(t.TempDir())
	sess := driver.SessionContext{
		SessionID: "tf-live-1",
		PackID:    "test",
		PackDir:   packDir,
	}
	cfg := driver.DriverConfig{
		Driver: "terraform",
		Config: map[string]any{"dir": "./infra"},
		Targets: []schema.TargetSpec{
			{ID: "local", Label: "Local", Transport: schema.TransportSpec{Type: "local-pty"}},
		},
	}

	res, err := d.Provision(ctx, sess, cfg, nil)
	if err != nil {
		t.Fatalf("Provision: %v", err)
	}
	if res.Outputs["greeting"] != "hello-urumi" {
		t.Fatalf("unexpected outputs: %+v", res.Outputs)
	}
	if err := d.Teardown(ctx, sess, nil); err != nil {
		t.Fatalf("Teardown: %v", err)
	}
}

func TestTerraformTeardownBeforeStateCreatedNeedsNoBinary(t *testing.T) {
	baseDir := t.TempDir()
	sessDir := filepath.Join(baseDir, "tf-no-state")
	workDir := filepath.Join(sessDir, "tf")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "main.tf"), []byte("# staged\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("PATH", t.TempDir())

	d := NewTerraformDriver(baseDir)
	sess := driver.SessionContext{SessionID: "tf-no-state"}
	if err := d.Teardown(context.Background(), sess, nil); err != nil {
		t.Fatalf("Teardown without state failed: %v", err)
	}
	if _, err := os.Stat(sessDir); !os.IsNotExist(err) {
		t.Fatalf("expected session state dir %s removed, stat err=%v", sessDir, err)
	}
}

func TestTerraformPermissionsAndSensitiveOutputs(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix permission bits not enforced on Windows")
	}

	baseDir := filepath.Join(t.TempDir(), "terraform-state")
	sessDir := filepath.Join(baseDir, "s-perm")
	tfDir := filepath.Join(sessDir, "tf")
	if err := os.MkdirAll(tfDir, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.Chmod(baseDir, 0o755)
	_ = os.Chmod(sessDir, 0o755)
	_ = os.Chmod(tfDir, 0o755)
	stateFile := filepath.Join(tfDir, "terraform.tfstate")
	if err := os.WriteFile(stateFile, []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Chmod(stateFile, 0o644)

	_ = NewTerraformDriver(baseDir)

	for _, d := range []string{baseDir, sessDir, tfDir} {
		if info, err := os.Stat(d); err != nil || info.Mode().Perm() != 0o700 {
			t.Fatalf("repaired dir %s mode = %04o err=%v, want 0700", d, info.Mode().Perm(), err)
		}
	}
	if info, err := os.Stat(stateFile); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("repaired state file mode = %04o err=%v, want 0600", info.Mode().Perm(), err)
	}

	src := t.TempDir()
	_ = os.WriteFile(filepath.Join(src, "main.tf"), []byte("# ok\n"), 0o644)
	_ = os.WriteFile(filepath.Join(src, "helper.sh"), []byte("#!/bin/sh\n"), 0o755)
	_ = os.Chmod(filepath.Join(src, "helper.sh"), 0o755)
	staged := filepath.Join(baseDir, "s-stage", "tf")
	if err := stageInfraDir(src, staged); err != nil {
		t.Fatalf("stageInfraDir: %v", err)
	}
	if info, err := os.Stat(filepath.Join(staged, "main.tf")); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("staged main.tf mode = %04o err=%v, want 0600", info.Mode().Perm(), err)
	}
	if info, err := os.Stat(filepath.Join(staged, "helper.sh")); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("staged helper.sh mode = %04o err=%v, want 0700", info.Mode().Perm(), err)
	}

	gotSens := collectSensitiveOutputKeys(
		map[string]terraformOutput{
			"db_pass":   {Sensitive: true},
			"public_ip": {Sensitive: false},
		},
		map[string]string{
			"targets.ws.sshPrivateKey": "pem_key",
			"targets.ws.host":          "public_ip",
		},
	)
	wantSens := []string{"db_pass", "pem_key"}
	if !reflect.DeepEqual(gotSens, wantSens) {
		t.Fatalf("collectSensitiveOutputKeys = %v, want %v", gotSens, wantSens)
	}
}
