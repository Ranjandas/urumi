package driver

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	pkgdriver "github.com/Ranjandas/urumi/pkg/driver"
)

func TestDiscoverPluginsLoadsCompiledKindPlugin(t *testing.T) {
	pluginDir := t.TempDir()
	binName := "urumi-driver-kind"
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	binPath := filepath.Join(pluginDir, binName)

	buildCmd := exec.Command("go", "build", "-o", binPath, "../../cmd/urumi-driver-kind")
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("build urumi-driver-kind: %v\n%s", err, string(out))
	}

	// Place a fake plugin overriding a built-in name to verify built-ins win safely.
	execOverride := filepath.Join(pluginDir, "urumi-driver-exec")
	if runtime.GOOS == "windows" {
		execOverride += ".exe"
	}
	if err := os.WriteFile(execOverride, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	reg := pkgdriver.NewRegistry()
	if err := reg.Register(NewExecDriver()); err != nil {
		t.Fatal(err)
	}

	// This one is found, but nothing needs it, so it must never run.
	ran := filepath.Join(t.TempDir(), "ran")
	if runtime.GOOS != "windows" {
		script := "#!/bin/sh\ntouch '" + ran + "'\nexit 1\n"
		if err := os.WriteFile(filepath.Join(pluginDir, "urumi-driver-unused"), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	var errs []error
	cleanup := DiscoverPlugins([]string{pluginDir}, reg, func(err error) { errs = append(errs, err) })
	defer cleanup()

	listed := false
	for _, m := range reg.List() {
		listed = listed || m.Name == "kind" && m.Version == ""
	}
	if !listed {
		t.Fatalf("kind should be listed without being started: %+v", reg.List())
	}

	kindDrv, ok := reg.Get("kind")
	if !ok {
		t.Fatalf("expected kind plugin driver to be registered")
	}

	meta, err := kindDrv.Metadata(context.Background())
	if err != nil {
		t.Fatalf("kind Metadata failed: %v", err)
	}
	if meta.Name != "kind" || meta.Builtin {
		t.Fatalf("unexpected kind plugin metadata: %+v", meta)
	}

	preflight, err := kindDrv.Preflight(context.Background(), pkgdriver.DriverConfig{Driver: "kind"})
	if err != nil || len(preflight) < 2 {
		t.Fatalf("expected preflight checks over gRPC, got %+v err=%v", preflight, err)
	}

	if len(errs) != 0 {
		t.Fatalf("unexpected plugin errors: %v", errs)
	}
	if runtime.GOOS == "windows" {
		return
	}
	if _, err := os.Stat(ran); err == nil {
		t.Fatal("a plugin that nothing needs was started")
	}
	reg.LoadAll()
	if _, err := os.Stat(ran); err != nil || len(errs) != 1 {
		t.Fatalf("LoadAll should start the other plugin and report that it failed: %v, %v", err, errs)
	}
	for _, m := range reg.List() {
		if m.Name == "unused" {
			t.Fatal("a plugin that failed to start is still listed")
		}
	}
}
