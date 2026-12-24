package driver

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Ranjandas/urumi/internal/pack"
	"github.com/Ranjandas/urumi/pkg/driver"
	"github.com/Ranjandas/urumi/pkg/schema"
)

func TestExecDriverE2ESmokePack(t *testing.T) {
	ctx := context.Background()
	smokeDir := filepath.Join("..", "..", "packs", "smoke-local")
	p, err := pack.Load(smokeDir)
	if err != nil {
		t.Fatalf("pack.Load: %v", err)
	}
	prof := p.Infrastructure.Profiles["exec"]

	d := NewExecDriver()
	reg := driver.NewRegistry()
	if err := reg.Register(d); err != nil {
		t.Fatalf("Registry.Register: %v", err)
	}
	if got, ok := reg.Get("exec"); !ok || got == nil {
		t.Fatal("expected exec driver in registry")
	}

	cfg := driver.DriverConfig{
		Driver:  prof.Driver,
		Config:  prof.Config,
		Targets: prof.Targets,
	}
	pre, err := d.Preflight(ctx, cfg)
	if err != nil {
		t.Fatalf("Preflight: %v", err)
	}
	for _, r := range pre {
		if !r.OK {
			t.Fatalf("preflight failed: %+v", r)
		}
	}

	sess := driver.SessionContext{
		SessionID: "e2e-exec-1",
		PackID:    p.Metadata.ID,
		PackDir:   smokeDir,
		Profile:   "exec",
	}

	res, err := d.Provision(ctx, sess, cfg, nil)
	if err != nil {
		t.Fatalf("Provision: %v", err)
	}
	t.Cleanup(func() {
		_ = d.Teardown(context.Background(), sess, nil)
	})

	workdir, _ := res.Outputs["workdir"].(string)
	if workdir == "" {
		t.Fatalf("expected workdir output, got %+v", res.Outputs)
	}

	st, err := d.Status(ctx, sess)
	if err != nil || !st.Ready {
		t.Fatalf("expected ready status, got st=%+v err=%v", st, err)
	}

	ws, ok := res.Targets["workstation"]
	if !ok {
		t.Fatalf("expected workstation target in %+v", res.Targets)
	}
	if ws.Capabilities.Editor != nil {
		ed := *ws.Capabilities.Editor
		ed.RootPath = workdir
		ws.Capabilities.Editor = &ed
	}
	ws.Transport.Workdir = workdir

	execRes, err := d.Exec(ctx, ws, driver.ExecRequest{
		Cmd:     "cat README.txt",
		Workdir: workdir,
	})
	if err != nil || execRes.ExitCode != 0 || !strings.Contains(execRes.Stdout, "ready") {
		t.Fatalf("unexpected Exec result: res=%+v err=%v", execRes, err)
	}

	// Verify TargetFS write + read + path traversal rejection.
	tfs, err := d.FileSystem(ctx, ws)
	if err != nil {
		t.Fatalf("FileSystem: %v", err)
	}
	artifactPath := filepath.Join(workdir, "artifact.txt")
	if err := tfs.WriteFile(ctx, artifactPath, []byte("urumi-smoke-verified\n"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	data, err := tfs.ReadFile(ctx, artifactPath)
	if err != nil || strings.TrimSpace(string(data)) != "urumi-smoke-verified" {
		t.Fatalf("ReadFile mismatch: data=%q err=%v", string(data), err)
	}
	if _, err := tfs.ReadFile(ctx, "/etc/passwd"); err == nil || !strings.Contains(err.Error(), "escapes root") {
		t.Fatalf("expected path escape error for /etc/passwd when rootPath=/tmp, got: %v", err)
	}

	// Verify interactive PTY round-trip.
	ptySess, err := d.OpenPTY(ctx, ws, driver.PTYOptions{Rows: 24, Cols: 80, Workdir: workdir})
	if err != nil {
		t.Fatalf("OpenPTY: %v", err)
	}
	if err := ptySess.Resize(30, 100); err != nil {
		t.Fatalf("PTY Resize: %v", err)
	}
	if _, err := io.WriteString(ptySess, "echo PTY_OK && exit\n"); err != nil {
		t.Fatalf("PTY write: %v", err)
	}
	ptyOut, _ := io.ReadAll(ptySess)
	_ = ptySess.Close()
	if !strings.Contains(string(ptyOut), "PTY_OK") {
		t.Fatalf("expected PTY_OK in output, got %q", string(ptyOut))
	}

	if err := d.Teardown(ctx, sess, nil); err != nil {
		t.Fatalf("Teardown: %v", err)
	}
	// Allow brief OS cleanup verification.
	_ = waitCtxSleep(ctx, 5*time.Millisecond)
}

func TestLocalFSWriteFileExclusive(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	lfs, err := NewLocalFS(root)
	if err != nil {
		t.Fatalf("NewLocalFS: %v", err)
	}

	var _ driver.ExclusiveWriter = lfs

	if err := lfs.WriteFileExclusive(ctx, "nested/main.tf", []byte("original\n"), 0o644); err != nil {
		t.Fatalf("WriteFileExclusive new file: %v", err)
	}
	err = lfs.WriteFileExclusive(ctx, "nested/main.tf", []byte(""), 0o644)
	if !errors.Is(err, os.ErrExist) {
		t.Fatalf("expected os.ErrExist on existing file, got %v", err)
	}
	got, err := lfs.ReadFile(ctx, "nested/main.tf")
	if err != nil || string(got) != "original\n" {
		t.Fatalf("existing file mutated after conflict: got=%q err=%v", string(got), err)
	}

	if err := lfs.WriteFile(ctx, "nested/main.tf", []byte("updated\n"), 0o644); err != nil {
		t.Fatalf("WriteFile overwrite: %v", err)
	}
	got, err = lfs.ReadFile(ctx, "nested/main.tf")
	if err != nil || string(got) != "updated\n" {
		t.Fatalf("expected overwrite content, got=%q err=%v", string(got), err)
	}
}

func TestLocalFSRemoveAndRename(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	lfs, err := NewLocalFS(root)
	if err != nil {
		t.Fatalf("NewLocalFS: %v", err)
	}
	var _ driver.FileMover = lfs

	for _, p := range []string{"a/main.tf", "a/vars.tf", "b.tf"} {
		if err := lfs.WriteFile(ctx, p, []byte(p), 0o644); err != nil {
			t.Fatalf("WriteFile %s: %v", p, err)
		}
	}

	if err := lfs.Rename(ctx, "a/vars.tf", "a/variables.tf"); err != nil {
		t.Fatalf("Rename: %v", err)
	}
	if got, err := lfs.ReadFile(ctx, "a/variables.tf"); err != nil || string(got) != "a/vars.tf" {
		t.Fatalf("renamed file: got=%q err=%v", got, err)
	}
	if err := lfs.Rename(ctx, "b.tf", "a/main.tf"); !errors.Is(err, os.ErrExist) {
		t.Fatalf("expected os.ErrExist renaming onto a file, got %v", err)
	}
	if got, _ := lfs.ReadFile(ctx, "a/main.tf"); string(got) != "a/main.tf" {
		t.Fatalf("rename clash changed the existing file: %q", got)
	}
	if err := lfs.Rename(ctx, "b.tf", "b.tf"); !errors.Is(err, os.ErrExist) {
		t.Fatalf("expected os.ErrExist renaming a file to itself, got %v", err)
	}
	if err := lfs.Rename(ctx, "missing.tf", "x.tf"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected os.ErrNotExist renaming a missing file, got %v", err)
	}
	// Changing only the case works on case-insensitive disks too.
	if err := lfs.Rename(ctx, "b.tf", "B.tf"); err != nil {
		t.Fatalf("Rename case only: %v", err)
	}
	if got, err := lfs.ReadFile(ctx, "B.tf"); err != nil || string(got) != "b.tf" {
		t.Fatalf("case-renamed file: got=%q err=%v", got, err)
	}
	if err := lfs.Rename(ctx, "a", "c"); err != nil {
		t.Fatalf("Rename folder: %v", err)
	}

	if err := lfs.Remove(ctx, "B.tf"); err != nil {
		t.Fatalf("Remove file: %v", err)
	}
	if err := lfs.Remove(ctx, "B.tf"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected os.ErrNotExist removing a missing file, got %v", err)
	}
	if err := lfs.Remove(ctx, "c"); err != nil {
		t.Fatalf("Remove folder: %v", err)
	}
	if entries, err := lfs.List(ctx, "."); err != nil || len(entries) != 0 {
		t.Fatalf("expected an empty root, got %+v err=%v", entries, err)
	}

	for _, p := range []string{"", ".", "/", root, "a/.."} {
		if err := lfs.Remove(ctx, p); !errors.Is(err, driver.ErrRootPath) {
			t.Fatalf("Remove(%q): expected ErrRootPath, got %v", p, err)
		}
		if err := lfs.Rename(ctx, p, "x"); !errors.Is(err, driver.ErrRootPath) {
			t.Fatalf("Rename(%q): expected ErrRootPath, got %v", p, err)
		}
	}
	if err := lfs.Remove(ctx, "../outside"); err == nil {
		t.Fatal("expected Remove outside the root to fail")
	}
	if err := lfs.Rename(ctx, "x", "../outside"); err == nil {
		t.Fatal("expected Rename outside the root to fail")
	}
}

func copyTestDir(t *testing.T, src, dst string) {
	t.Helper()
	if err := filepath.Walk(src, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if info.IsDir() {
			return os.MkdirAll(target, info.Mode())
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, info.Mode())
	}); err != nil {
		t.Fatalf("copyTestDir %s -> %s: %v", src, dst, err)
	}
}

func TestExecDriverRestartSafeTeardown(t *testing.T) {
	ctx := context.Background()
	smokeDir := filepath.Join("..", "..", "packs", "smoke-local")
	p, err := pack.Load(smokeDir)
	if err != nil {
		t.Fatalf("pack.Load: %v", err)
	}
	prof := p.Infrastructure.Profiles["exec"]
	cfg := driver.DriverConfig{
		Driver:  prof.Driver,
		Config:  prof.Config,
		Targets: prof.Targets,
	}

	tmp := t.TempDir()

	// 1. Provision with d1, then tear down with a brand-new d2 using exec-session.json.
	sess1 := driver.SessionContext{
		SessionID: "restart-record-1",
		PackID:    p.Metadata.ID,
		PackDir:   smokeDir,
		Profile:   "exec",
		StateDir:  filepath.Join(tmp, "sessions", "restart-record-1"),
	}
	workdir1 := "/tmp/urumi-smoke-" + sess1.SessionID
	t.Cleanup(func() { _ = os.RemoveAll(workdir1) })

	d1 := NewExecDriver()
	if _, err := d1.Provision(ctx, sess1, cfg, nil); err != nil {
		t.Fatalf("Provision sess1: %v", err)
	}
	if _, err := os.Stat(workdir1); err != nil {
		t.Fatalf("expected workdir1 to exist: %v", err)
	}
	recPath1 := filepath.Join(sess1.StateDir, execSessionRecordFile)
	if _, err := os.Stat(recPath1); err != nil {
		t.Fatalf("expected %s to exist: %v", execSessionRecordFile, err)
	}

	d2 := NewExecDriver()
	if err := d2.Teardown(ctx, driver.SessionContext{
		SessionID: sess1.SessionID,
		StateDir:  sess1.StateDir,
	}, nil); err != nil {
		t.Fatalf("d2.Teardown(sess1): %v", err)
	}
	if _, err := os.Stat(workdir1); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected workdir1 removed after restart teardown, stat err=%v", err)
	}
	if _, err := os.Stat(recPath1); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected exec-session.json removed after success, stat err=%v", err)
	}

	// 2. Delete exec-session.json so pack.Load fallback runs down.sh cleanly.
	sess2 := driver.SessionContext{
		SessionID: "restart-pack-fallback-2",
		PackID:    p.Metadata.ID,
		PackDir:   smokeDir,
		Profile:   "exec",
		StateDir:  filepath.Join(tmp, "sessions", "restart-pack-fallback-2"),
	}
	workdir2 := "/tmp/urumi-smoke-" + sess2.SessionID
	t.Cleanup(func() { _ = os.RemoveAll(workdir2) })

	if _, err := d1.Provision(ctx, sess2, cfg, nil); err != nil {
		t.Fatalf("Provision sess2: %v", err)
	}
	if err := os.Remove(filepath.Join(sess2.StateDir, execSessionRecordFile)); err != nil {
		t.Fatalf("remove exec-session.json: %v", err)
	}
	if err := d2.Teardown(ctx, driver.SessionContext{
		SessionID: sess2.SessionID,
		PackDir:   smokeDir,
		Profile:   "exec",
		StateDir:  sess2.StateDir,
	}, nil); err != nil {
		t.Fatalf("d2.Teardown pack fallback: %v", err)
	}
	if _, err := os.Stat(workdir2); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected workdir2 removed via pack fallback, stat err=%v", err)
	}

	// 3. Simulate a crash mid-Provision (up creates files then fails) -> record remains -> cleanup works.
	packCopy := filepath.Join(tmp, "smoke-copy")
	copyTestDir(t, smokeDir, packCopy)
	if err := os.WriteFile(filepath.Join(packCopy, "infra", "up.sh"), []byte("#!/usr/bin/env sh\nset -eu\nWORKDIR=\"/tmp/urumi-smoke-${URUMI_SESSION_ID}\"\nmkdir -p \"${WORKDIR}\"\ntouch \"${WORKDIR}/partial\"\nexit 1\n"), 0o755); err != nil {
		t.Fatalf("overwrite up.sh: %v", err)
	}

	sess3 := driver.SessionContext{
		SessionID: "restart-crash-up-3",
		PackID:    p.Metadata.ID,
		PackDir:   packCopy,
		Profile:   "exec",
		StateDir:  filepath.Join(tmp, "sessions", "restart-crash-up-3"),
	}
	workdir3 := "/tmp/urumi-smoke-" + sess3.SessionID
	t.Cleanup(func() { _ = os.RemoveAll(workdir3) })

	if _, err := d1.Provision(ctx, sess3, cfg, nil); err == nil {
		t.Fatal("expected Provision to fail when up.sh exits 1")
	}
	if _, err := os.Stat(filepath.Join(sess3.StateDir, execSessionRecordFile)); err != nil {
		t.Fatalf("expected exec-session.json persisted before up failure: %v", err)
	}
	if _, err := os.Stat(filepath.Join(workdir3, "partial")); err != nil {
		t.Fatalf("expected partial workdir from up.sh: %v", err)
	}
	if err := d2.Teardown(ctx, driver.SessionContext{
		SessionID: sess3.SessionID,
		StateDir:  sess3.StateDir,
	}, nil); err != nil {
		t.Fatalf("d2.Teardown after crashed up: %v", err)
	}
	if _, err := os.Stat(workdir3); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected partial workdir3 removed, stat err=%v", err)
	}

	// 4. Failing down script returns error and keeps exec-session.json until retry succeeds.
	packRetry := filepath.Join(tmp, "smoke-retry")
	copyTestDir(t, smokeDir, packRetry)
	downPath := filepath.Join(packRetry, "infra", "down.sh")
	origDown, err := os.ReadFile(downPath)
	if err != nil {
		t.Fatalf("read down.sh: %v", err)
	}
	sess4 := driver.SessionContext{
		SessionID: "restart-retry-4",
		PackID:    p.Metadata.ID,
		PackDir:   packRetry,
		Profile:   "exec",
		StateDir:  filepath.Join(tmp, "sessions", "restart-retry-4"),
	}
	workdir4 := "/tmp/urumi-smoke-" + sess4.SessionID
	t.Cleanup(func() { _ = os.RemoveAll(workdir4) })

	if _, err := d1.Provision(ctx, sess4, cfg, nil); err != nil {
		t.Fatalf("Provision sess4: %v", err)
	}
	if err := os.WriteFile(downPath, []byte("#!/usr/bin/env sh\nexit 1\n"), 0o755); err != nil {
		t.Fatalf("break down.sh: %v", err)
	}
	if err := d2.Teardown(ctx, driver.SessionContext{
		SessionID: sess4.SessionID,
		StateDir:  sess4.StateDir,
	}, nil); err == nil {
		t.Fatal("expected d2.Teardown error when down.sh fails")
	}
	recPath4 := filepath.Join(sess4.StateDir, execSessionRecordFile)
	if _, err := os.Stat(recPath4); err != nil {
		t.Fatalf("expected exec-session.json retained on failed down: %v", err)
	}
	if err := os.WriteFile(downPath, origDown, 0o755); err != nil {
		t.Fatalf("restore down.sh: %v", err)
	}
	if err := d2.Teardown(ctx, driver.SessionContext{
		SessionID: sess4.SessionID,
		StateDir:  sess4.StateDir,
	}, nil); err != nil {
		t.Fatalf("retry d2.Teardown: %v", err)
	}
	if _, err := os.Stat(workdir4); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected workdir4 removed after retry, stat err=%v", err)
	}

	// 5. Missing both record and pack returns error (never nil).
	if err := d2.Teardown(ctx, driver.SessionContext{
		SessionID: "missing-everything",
		PackDir:   filepath.Join(tmp, "nonexistent-pack"),
		Profile:   "exec",
		StateDir:  filepath.Join(tmp, "sessions", "missing-everything"),
	}, nil); err == nil {
		t.Fatal("expected non-nil error when down script and pack are missing")
	}
}

func TestLocalCleanEnvIsolation(t *testing.T) {
	ctx := context.Background()
	t.Setenv("URUMI_LEAK_TEST", "secret-host-value")
	pathVal := os.Getenv("PATH")

	workdir := t.TempDir()
	ep := driver.TargetEndpoint{
		ID: "workstation",
		Transport: schema.TransportSpec{
			Type:    "local-pty",
			Shell:   []string{"/bin/sh"},
			Workdir: workdir,
		},
	}

	// LocalExec with CleanEnv=true must hide URUMI_LEAK_TEST while exposing explicit Env.
	execRes, err := LocalExec(ctx, ep, driver.ExecRequest{
		Cmd:      "/bin/sh",
		Args:     []string{"-c", `printf 'LEAK=%s\nALLOWED=%s\n' "${URUMI_LEAK_TEST:-UNSET}" "${URUMI_EXPLICIT:-UNSET}"`},
		CleanEnv: true,
		Env: map[string]string{
			"PATH":           pathVal,
			"URUMI_EXPLICIT": "explicit-value",
		},
	})
	if err != nil {
		t.Fatalf("LocalExec CleanEnv: %v", err)
	}
	if execRes.ExitCode != 0 {
		t.Fatalf("LocalExec exit=%d stderr=%q", execRes.ExitCode, execRes.Stderr)
	}
	if !strings.Contains(execRes.Stdout, "LEAK=UNSET") {
		t.Fatalf("expected host env excluded in CleanEnv LocalExec, got %q", execRes.Stdout)
	}
	if !strings.Contains(execRes.Stdout, "ALLOWED=explicit-value") {
		t.Fatalf("expected explicit env present in CleanEnv LocalExec, got %q", execRes.Stdout)
	}

	// LocalOpenPTY with CleanEnv=true must also hide URUMI_LEAK_TEST and default TERM.
	ptySess, err := LocalOpenPTY(ctx, ep, driver.PTYOptions{
		Rows:     24,
		Cols:     80,
		CleanEnv: true,
		Env: map[string]string{
			"PATH":           pathVal,
			"URUMI_EXPLICIT": "pty-value",
		},
	})
	if err != nil {
		t.Fatalf("LocalOpenPTY CleanEnv: %v", err)
	}
	if _, err := io.WriteString(ptySess, `printf 'LEAK=%s EXPLICIT=%s TERM=%s\n' "${URUMI_LEAK_TEST:-UNSET}" "${URUMI_EXPLICIT:-UNSET}" "${TERM:-UNSET}"; exit`+"\n"); err != nil {
		_ = ptySess.Close()
		t.Fatalf("PTY write: %v", err)
	}
	rawOut, _ := io.ReadAll(ptySess)
	_ = ptySess.Close()
	out := string(rawOut)
	if !strings.Contains(out, "LEAK=UNSET") {
		t.Fatalf("expected URUMI_LEAK_TEST unset in CleanEnv PTY, got %q", out)
	}
	if !strings.Contains(out, "EXPLICIT=pty-value") || !strings.Contains(out, "TERM=xterm-256color") {
		t.Fatalf("expected EXPLICIT=pty-value and default TERM in CleanEnv PTY, got %q", out)
	}
}

func TestLocalOpenPTYOverridesHostTERM(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell test")
	}
	t.Setenv("TERM", "xterm-ghostty")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ep := driver.TargetEndpoint{
		ID:        "host",
		Transport: schema.TransportSpec{Type: "local-pty", Shell: []string{"/bin/sh"}},
	}

	readTERM := func(env map[string]string) string {
		t.Helper()
		sess, err := LocalOpenPTY(ctx, ep, driver.PTYOptions{Rows: 24, Cols: 80, Env: env})
		if err != nil {
			t.Fatalf("LocalOpenPTY: %v", err)
		}
		if _, err := io.WriteString(sess, "printf 'TERM=%s\\n' \"$TERM\"; exit\n"); err != nil {
			_ = sess.Close()
			t.Fatalf("PTY write: %v", err)
		}
		raw, _ := io.ReadAll(sess)
		_ = sess.Close()
		return string(raw)
	}

	if out := readTERM(nil); !strings.Contains(out, "TERM=xterm-256color") {
		t.Fatalf("expected host TERM=xterm-ghostty to be overridden, got %q", out)
	}
	if out := readTERM(map[string]string{"TERM": "screen-256color"}); !strings.Contains(out, "TERM=screen-256color") {
		t.Fatalf("expected explicit opts.Env TERM to win, got %q", out)
	}
}

func TestScriptsGetTheScenarioID(t *testing.T) {
	if got := scenarioIDOf(driver.SessionContext{PackID: "ops", ScenarioID: "disk-full"}); got != "disk-full" {
		t.Errorf("scenario in a pack: %q", got)
	}
	if got := scenarioIDOf(driver.SessionContext{PackID: "solo"}); got != "solo" {
		t.Errorf("a scenario that is its own pack: %q, want solo", got)
	}
	rec := persistedExecSession{PackID: "ops", ScenarioID: "disk-full"}
	if got := mergeSessionFromRecord(driver.SessionContext{}, rec); got.ScenarioID != "disk-full" || got.PackID != "ops" {
		t.Errorf("merged session = %+v", got)
	}
}
