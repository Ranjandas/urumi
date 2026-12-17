package main

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	pkgdriver "github.com/Ranjandas/urumi/pkg/driver"
	"github.com/Ranjandas/urumi/pkg/schema"
)

const session = "sess-0123456789abcdef"

func TestParseOptions(t *testing.T) {
	opts, err := parseOptions(map[string]any{
		"memoryMB": float64(3072), "cpus": float64(4), "vmDriver": "qemu",
		"copy": map[string]any{"/opt/hooks": "./hooks"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if opts.memoryMB != 3072 || opts.cpus != "4" || opts.vmDriver != "qemu" || opts.disk != defaultDisk || opts.copyDirs["/opt/hooks"] != "hooks" {
		t.Fatalf("got %+v", opts)
	}

	for name, cfg := range map[string]map[string]any{
		"containers":         {"vmDriver": "docker"},
		"the host itself":    {"vmDriver": "none"},
		"too little memory":  {"memoryMB": 512},
		"a typing mistake":   {"memory": 4096},
		"the whole pack":     {"copy": map[string]any{"/opt/pack": "./"}},
		"outside the pack":   {"copy": map[string]any{"/opt/x": "../x"}},
		"a full host path":   {"copy": map[string]any{"/opt/x": "/etc"}},
		"over the root":      {"copy": map[string]any{"/": "./hooks"}},
		"a relative machine": {"copy": map[string]any{"opt": "./hooks"}},
	} {
		if _, err := parseOptions(cfg); err == nil {
			t.Errorf("%s: %v was accepted", name, cfg)
		}
	}
}

func TestMinikubeEnvIgnoresPersonalSettings(t *testing.T) {
	t.Setenv("MINIKUBE_DRIVER", "docker")
	t.Setenv("MINIKUBE_HOME", "/personal")
	t.Setenv("KUBECONFIG", "/personal/config")
	env := "\n" + strings.Join(minikubeEnv("/urumi/.minikube", "/lab/kubeconfig"), "\n") + "\n"
	if strings.Contains(env, "/personal") || strings.Contains(env, "MINIKUBE_DRIVER") {
		t.Errorf("personal settings reach minikube")
	}
	if !strings.Contains(env, "\nMINIKUBE_HOME=/urumi/.minikube\n") || !strings.Contains(env, "\nKUBECONFIG=/lab/kubeconfig\n") {
		t.Errorf("Urumi's own settings are missing")
	}
}

func TestClusterNameRefusesOddSessions(t *testing.T) {
	if name, err := clusterName(session); err != nil || name != "urumi-"+session {
		t.Fatalf("got %q, %v", name, err)
	}
	for _, id := range []string{"", "x", "../minikube", "sess-0123456789abcdef --all"} {
		if _, err := clusterName(id); err == nil {
			t.Errorf("%q was accepted", id)
		}
	}
}

// fakeMinikube puts a minikube on PATH that runs script, and gives the test its own home folder.
func fakeMinikube(t *testing.T, script string) (minikubeHome string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script as minikube")
	}
	bin, home := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "minikube"), []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	t.Setenv("HOME", home)
	return filepath.Join(home, ".urumi", ".minikube")
}

func TestTeardown(t *testing.T) {
	ctx := context.Background()
	lab := pkgdriver.SessionContext{SessionID: session, StateDir: t.TempDir()}
	name := "urumi-" + session

	home := fakeMinikube(t, `echo "$*" >> "$MINIKUBE_HOME/calls"; rm -rf "$MINIKUBE_HOME/machines/`+name+`"`)
	if err := NewMinikubeDriver().Teardown(ctx, lab, nil); err != nil {
		t.Fatalf("nothing to remove: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, "calls")); err == nil {
		t.Fatal("called minikube for a lab that doesn't exist")
	}

	machine := filepath.Join(home, "machines", name)
	if err := os.MkdirAll(machine, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := NewMinikubeDriver().Teardown(ctx, lab, nil); err != nil {
		t.Fatal(err)
	}
	if calls, _ := os.ReadFile(filepath.Join(home, "calls")); string(calls) != "delete --profile="+name+"\n" {
		t.Errorf("calls = %q", calls)
	}

	// minikube ends without an error, but the machine is still there.
	home = fakeMinikube(t, "exit 0")
	if err := os.MkdirAll(filepath.Join(home, "machines", name), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := NewMinikubeDriver().Teardown(ctx, lab, nil); err == nil {
		t.Error("a machine that is still there must be an error")
	}
}

func TestDiscoverOrphans(t *testing.T) {
	home := fakeMinikube(t, "")
	drv := NewMinikubeDriver()
	if found, err := drv.DiscoverOrphans(context.Background()); err != nil || len(found) != 0 {
		t.Fatalf("no folder yet: %v, %v", found, err)
	}
	for _, dir := range []string{"machines/urumi-" + session, "profiles/urumi-" + session, "profiles/urumi-packtest-01234567", "machines/mine"} {
		if err := os.MkdirAll(filepath.Join(home, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	found, err := drv.DiscoverOrphans(context.Background())
	if err != nil || len(found) != 2 {
		t.Fatalf("got %+v, %v", found, err)
	}
	for _, lab := range found {
		if !lab.Unverified || lab.Driver != "minikube" || strings.HasPrefix(lab.SessionID, "urumi-") {
			t.Errorf("got %+v", lab)
		}
	}
}

func TestProvisionOnlyAllowsTheMachine(t *testing.T) {
	fakeMinikube(t, "echo started >&2; exit 1")
	_, err := NewMinikubeDriver().Provision(context.Background(),
		pkgdriver.SessionContext{SessionID: session, StateDir: t.TempDir()},
		pkgdriver.DriverConfig{Targets: []schema.TargetSpec{{ID: "host", Transport: schema.TransportSpec{Type: "local-pty"}}}}, nil)
	if err == nil || !strings.Contains(err.Error(), "only supports the ssh transport") {
		t.Fatalf("a shell on the person's computer was accepted: %v", err)
	}
}

func TestReadMachine(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "machines", "m")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := readMachine(home, "m"); err == nil {
		t.Error("a missing file must be an error")
	}
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(`{"Driver":{"IPAddress":"127.0.0.1","SSHPort":52060,"SSHUser":"docker"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	m, err := readMachine(home, "m")
	if err != nil || m.Host != "127.0.0.1" || m.Port != 52060 || m.User != "docker" || m.keyPath != filepath.Join(dir, "id_rsa") {
		t.Errorf("got %+v, %v", m, err)
	}
}
