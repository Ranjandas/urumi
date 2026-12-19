package driver

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Ranjandas/urumi/internal/pack"
	"github.com/Ranjandas/urumi/pkg/driver"
)

func TestComposeHelpers(t *testing.T) {
	if got := ComposeProjectName("Sess_01"); got != "urumi-sess-01" {
		t.Fatalf("unexpected project name: %q", got)
	}

	psJSON := `{"ID":"abc123","Name":"urumi-s1-workstation-1","Service":"workstation","State":"running"}`
	parsed := parseComposePS(psJSON)
	if parsed["workstation"].ID != "abc123" {
		t.Fatalf("unexpected parseComposePS result: %+v", parsed)
	}

	if got := parseComposePortOutput("127.0.0.1:49152\n[::]:49152\n"); got != 49152 {
		t.Fatalf("expected host port 49152, got %d", got)
	}
	if got := sanitizeOutputKey("vault-1"); got != "vault_1" {
		t.Fatalf("expected sanitized key 'vault_1', got %q", got)
	}
}

func TestParseComposeListOutput(t *testing.T) {
	entries, err := parseListOutput("/workspace", "d\t0\tchallenge-1\nf\t12\thello.txt\n")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("expected 2 entries, got %d: %+v", len(entries), entries)
	}
	if !entries[0].IsDir || entries[0].Name != "challenge-1" || entries[0].Path != "/workspace/challenge-1" || entries[0].Size != 0 {
		t.Fatalf("unexpected dir entry: %+v", entries[0])
	}
	if entries[1].IsDir || entries[1].Name != "hello.txt" || entries[1].Path != "/workspace/hello.txt" || entries[1].Size != 12 {
		t.Fatalf("unexpected file entry: %+v", entries[1])
	}

	empty, err := parseListOutput("/workspace", "")
	if err != nil || len(empty) != 0 {
		t.Fatalf("expected empty list, got %+v err=%v", empty, err)
	}

	// Regression: split lines from running wc on a directory must error instead of being skipped silently.
	if _, err := parseListOutput("/workspace", "d\t0\n0\tchallenge-1\n"); err == nil {
		t.Fatal("expected error for malformed split output line")
	}
	if _, err := parseListOutput("/workspace", "x\t0\tweird\n"); err == nil {
		t.Fatal("expected error for unknown entry kind")
	}
	if _, err := parseListOutput("/workspace", "f\tnotanumber\tfile.txt\n"); err == nil {
		t.Fatal("expected error for non-numeric size")
	}
}

func TestParseComposeStatOutput(t *testing.T) {
	dirStat, err := parseStatOutput("/workspace/challenge-1", "d\t0\n")
	if err != nil || !dirStat.IsDir || dirStat.Size != 0 {
		t.Fatalf("unexpected dir stat: %+v err=%v", dirStat, err)
	}
	fileStat, err := parseStatOutput("/workspace/hello.txt", "f\t42\n")
	if err != nil || fileStat.IsDir || fileStat.Size != 42 {
		t.Fatalf("unexpected file stat: %+v err=%v", fileStat, err)
	}
	if _, err := parseStatOutput("/workspace/bad", "d\t0\n0\n"); err == nil {
		t.Fatal("expected error on malformed stat output")
	}
	if _, err := parseStatOutput("/workspace/bad", "f\tbad\n"); err == nil {
		t.Fatal("expected error on non-numeric stat size")
	}
}

func TestComposeDriverLiveDockerIntegration(t *testing.T) {
	if err := exec.Command("docker", "info").Run(); err != nil {
		t.Skip("docker daemon not available locally; verified in GitHub Actions CI")
	}

	ctx := context.Background()
	smokeDir := filepath.Join("..", "..", "packs", "smoke-local")
	p, err := pack.Load(smokeDir)
	if err != nil {
		t.Fatal(err)
	}
	prof := p.Infrastructure.Profiles["docker"]

	d := NewComposeDriver(t.TempDir())
	sess := driver.SessionContext{
		SessionID: "ci-compose-1",
		PackID:    p.Metadata.ID,
		PackDir:   smokeDir,
		Profile:   "docker",
	}
	cfg := driver.DriverConfig{
		Driver:  prof.Driver,
		Config:  prof.Config,
		Targets: prof.Targets,
	}

	res, err := d.Provision(ctx, sess, cfg, nil)
	if err != nil {
		t.Fatalf("Provision: %v", err)
	}
	t.Cleanup(func() {
		_ = d.Teardown(context.Background(), sess, nil)
	})

	ws := res.Targets["workstation"]
	if ws.Capabilities.Editor != nil {
		ed := *ws.Capabilities.Editor
		ed.RootPath = "/workspace"
		ws.Capabilities.Editor = &ed
	}
	ws.Transport.Workdir = "/workspace"
	tfs, err := d.FileSystem(ctx, ws)
	if err != nil {
		t.Fatalf("FileSystem: %v", err)
	}
	if err := tfs.MkdirAll(ctx, "/workspace/challenge-1"); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := tfs.WriteFile(ctx, "/workspace/challenge-1/main.tf", []byte("terraform {}\n"), 0o644); err != nil {
		t.Fatalf("WriteFile nested: %v", err)
	}
	if err := tfs.WriteFile(ctx, "/workspace/hello.txt", []byte("compose-ok\n"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	got, err := tfs.ReadFile(ctx, "/workspace/hello.txt")
	if err != nil || strings.TrimSpace(string(got)) != "compose-ok" {
		t.Fatalf("ReadFile: got=%q err=%v", string(got), err)
	}

	entries, err := tfs.List(ctx, "/workspace")
	if err != nil {
		t.Fatalf("List /workspace: %v", err)
	}
	byName := make(map[string]driver.FileEntry, len(entries))
	for _, e := range entries {
		byName[e.Name] = e
	}
	dirEntry, hasDir := byName["challenge-1"]
	if !hasDir || !dirEntry.IsDir || dirEntry.Size != 0 {
		t.Fatalf("expected folder challenge-1 in List, got entries=%+v", entries)
	}
	fileEntry, hasFile := byName["hello.txt"]
	if !hasFile || fileEntry.IsDir || fileEntry.Size != int64(len("compose-ok\n")) {
		t.Fatalf("expected file hello.txt in List, got entries=%+v", entries)
	}

	subEntries, err := tfs.List(ctx, "/workspace/challenge-1")
	if err != nil {
		t.Fatalf("List /workspace/challenge-1: %v", err)
	}
	if len(subEntries) != 1 || subEntries[0].Name != "main.tf" || subEntries[0].IsDir {
		t.Fatalf("expected nested main.tf in subfolder List, got %+v", subEntries)
	}

	dirStat, err := tfs.Stat(ctx, "/workspace/challenge-1")
	if err != nil || !dirStat.IsDir || dirStat.Size != 0 {
		t.Fatalf("Stat folder: got=%+v err=%v", dirStat, err)
	}
	fileStat, err := tfs.Stat(ctx, "/workspace/hello.txt")
	if err != nil || fileStat.IsDir || fileStat.Size != int64(len("compose-ok\n")) {
		t.Fatalf("Stat file: got=%+v err=%v", fileStat, err)
	}
	if _, err := tfs.Stat(ctx, "/workspace/does-not-exist"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected os.ErrNotExist for missing file, got %v", err)
	}

	ew, ok := tfs.(driver.ExclusiveWriter)
	if !ok {
		t.Fatal("expected composeFS to implement driver.ExclusiveWriter")
	}
	if err := ew.WriteFileExclusive(ctx, "/workspace/exclusive-sub/new.txt", []byte("created\n"), 0o644); err != nil {
		t.Fatalf("WriteFileExclusive new nested file: %v", err)
	}
	if gotNew, err := tfs.ReadFile(ctx, "/workspace/exclusive-sub/new.txt"); err != nil || string(gotNew) != "created\n" {
		t.Fatalf("ReadFile exclusive-sub/new.txt: got=%q err=%v", string(gotNew), err)
	}
	if err := ew.WriteFileExclusive(ctx, "/workspace/hello.txt", []byte(""), 0o644); !errors.Is(err, os.ErrExist) {
		t.Fatalf("expected os.ErrExist on existing /workspace/hello.txt, got %v", err)
	}
	if gotHello, err := tfs.ReadFile(ctx, "/workspace/hello.txt"); err != nil || string(gotHello) != "compose-ok\n" {
		t.Fatalf("existing hello.txt changed after conflict: got=%q err=%v", string(gotHello), err)
	}

	mover, ok := tfs.(driver.FileMover)
	if !ok {
		t.Fatal("expected composeFS to implement driver.FileMover")
	}
	if err := mover.Rename(ctx, "/workspace/exclusive-sub/new.txt", "/workspace/exclusive-sub/moved.txt"); err != nil {
		t.Fatalf("Rename: %v", err)
	}
	if got, err := tfs.ReadFile(ctx, "/workspace/exclusive-sub/moved.txt"); err != nil || string(got) != "created\n" {
		t.Fatalf("ReadFile moved.txt: got=%q err=%v", string(got), err)
	}
	if err := mover.Rename(ctx, "/workspace/exclusive-sub/moved.txt", "/workspace/hello.txt"); !errors.Is(err, os.ErrExist) {
		t.Fatalf("expected os.ErrExist renaming onto hello.txt, got %v", err)
	}
	if err := mover.Rename(ctx, "/workspace/nope.txt", "/workspace/x.txt"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected os.ErrNotExist renaming a missing file, got %v", err)
	}
	if err := mover.Remove(ctx, "/workspace/exclusive-sub"); err != nil {
		t.Fatalf("Remove folder: %v", err)
	}
	if _, err := tfs.Stat(ctx, "/workspace/exclusive-sub"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected removed folder to be gone, got %v", err)
	}
	if err := mover.Remove(ctx, "/workspace/exclusive-sub"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected os.ErrNotExist removing a missing folder, got %v", err)
	}
	if err := mover.Remove(ctx, "/workspace"); !errors.Is(err, driver.ErrRootPath) {
		t.Fatalf("expected ErrRootPath removing the root, got %v", err)
	}

	orphans, err := d.DiscoverOrphans(ctx)
	if err != nil || len(orphans) == 0 {
		t.Fatalf("expected active container discovered in orphans check, got %+v err=%v", orphans, err)
	}

	if err := d.Teardown(ctx, sess, nil); err != nil {
		t.Fatalf("Teardown: %v", err)
	}
}

func TestComposeDriverEarlyFailureTeardown(t *testing.T) {
	if err := exec.Command("docker", "info").Run(); err != nil {
		t.Skip("docker daemon not available locally; verified in GitHub Actions CI")
	}

	d := NewComposeDriver(t.TempDir())
	sess := driver.SessionContext{
		SessionID: "early-fail-compose",
		PackDir:   t.TempDir(),
	}
	// Simulate failure before docker compose up creates any resources (missing config.file).
	if _, err := d.Provision(context.Background(), sess, driver.DriverConfig{Driver: "docker-compose"}, nil); err == nil {
		t.Fatal("expected Provision without config.file to fail")
	}
	if err := d.Teardown(context.Background(), sess, nil); err != nil {
		t.Fatalf("expected early-failure Teardown to succeed, got %v", err)
	}
}
