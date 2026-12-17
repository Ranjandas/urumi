package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	pkgdriver "github.com/Ranjandas/urumi/pkg/driver"
	"github.com/Ranjandas/urumi/pkg/schema"
)

func TestClusterName(t *testing.T) {
	got := ClusterName("SESS_123/alpha")
	if !strings.HasPrefix(got, "urumi-") {
		t.Fatalf("expected urumi- prefix, got %q", got)
	}
	if strings.Contains(got, "/") || strings.Contains(got, "_") {
		t.Fatalf("expected sanitized cluster name, got %q", got)
	}
}

func TestKindMetadataAndOrphanParsing(t *testing.T) {
	drv := NewKindDriver()
	meta, err := drv.Metadata(context.Background())
	if err != nil {
		t.Fatalf("Metadata failed: %v", err)
	}
	if meta.Name != "kind" || meta.Builtin {
		t.Fatalf("unexpected metadata: %+v", meta)
	}

	orphans := ParseOrphanClusters("dev-cluster\nurumi-mine\nurumi-sess-0123456789abcdef\n  urumi-packtest-01234567 \n")
	if len(orphans) != 2 {
		t.Fatalf("expected 2 orphans, got %d (%+v)", len(orphans), orphans)
	}
	if orphans[0].Driver != "kind" || !orphans[0].Unverified || orphans[0].SessionID != "sess-0123456789abcdef" || orphans[1].ID != "urumi-packtest-01234567" {
		t.Fatalf("unexpected parsed orphans: %+v", orphans)
	}
}

func TestInjectKubeconfigEnv(t *testing.T) {
	ep := pkgdriver.TargetEndpoint{
		Metadata: map[string]any{"kubeconfig": "/tmp/sess/kubeconfig"},
	}
	env := injectKubeconfigEnv(ep, map[string]string{"FOO": "bar"})
	if env["KUBECONFIG"] != "/tmp/sess/kubeconfig" || env["FOO"] != "bar" {
		t.Fatalf("unexpected injected env: %+v", env)
	}
}

func TestKindPreflightRuns(t *testing.T) {
	drv := NewKindDriver()
	res, err := drv.Preflight(context.Background(), pkgdriver.DriverConfig{Driver: "kind"})
	if err != nil {
		t.Fatalf("Preflight failed: %v", err)
	}
	if len(res) < 2 {
		t.Fatalf("expected at least 2 preflight checks (docker, kind), got %+v", res)
	}
}

// Other users of the computer can read a program's arguments, so no value may be in them.
func TestEnvStaysOutOfDockerArguments(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script as docker")
	}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte("#!/bin/sh\necho \"ARGS $*\"\necho \"TOKEN $API_TOKEN\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	target := pkgdriver.TargetEndpoint{
		Transport: schema.TransportSpec{Type: "docker-exec"},
		Metadata:  map[string]any{"container": "c"},
	}
	env := map[string]string{"API_TOKEN": "SECRET"}
	drv := NewKindDriver()

	res, err := drv.Exec(context.Background(), target, pkgdriver.ExecRequest{Cmd: "true", Env: env})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := drv.OpenPTY(context.Background(), target, pkgdriver.PTYOptions{Env: env})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	pty, _ := io.ReadAll(sess)
	for _, out := range []string{res.Stdout, string(pty)} {
		args, rest, _ := strings.Cut(out, "\n")
		if strings.Contains(args, "SECRET") || !strings.Contains(rest, "TOKEN SECRET") {
			t.Errorf("want the value in docker's environment only, got:\n%s", out)
		}
	}
}
