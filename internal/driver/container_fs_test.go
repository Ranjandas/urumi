package driver

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Ranjandas/urumi/pkg/driver"
)

func newLocalShellContainerFS(root, pathEnv string) *containerFS {
	return &containerFS{
		root: root,
		run: func(ctx context.Context, script string, stdin io.Reader, args ...string) (*driver.ExecResult, error) {
			cmdArgs := append([]string{"-c", script, "urumi-fs"}, args...)
			cmd := exec.CommandContext(ctx, "/bin/sh", cmdArgs...)
			cmd.Stdin = stdin
			if pathEnv != "" {
				cmd.Env = append(os.Environ(), "PATH="+pathEnv)
			}
			var stdout, stderr bytes.Buffer
			cmd.Stdout = &stdout
			cmd.Stderr = &stderr
			err := cmd.Run()
			exitCode := 0
			if err != nil {
				var exitErr *exec.ExitError
				if errors.As(err, &exitErr) {
					exitCode = exitErr.ExitCode()
					err = nil
				} else {
					return nil, err
				}
			}
			return &driver.ExecResult{
				Stdout:   stdout.String(),
				Stderr:   stderr.String(),
				ExitCode: exitCode,
			}, nil
		},
	}
}

func makeProgramCountingShims(t *testing.T, names ...string) (shimDir, logFile string) {
	t.Helper()
	shimDir = t.TempDir()
	logFile = filepath.Join(t.TempDir(), "calls.log")
	for _, name := range names {
		realPath, err := exec.LookPath(name)
		if err != nil {
			continue
		}
		wrapper := fmt.Sprintf("#!/bin/sh\nprintf '%%s\\n' %s >> %q\nexec %q \"$@\"\n", name, logFile, realPath)
		shimPath := filepath.Join(shimDir, name)
		if err := os.WriteFile(shimPath, []byte(wrapper), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return shimDir, logFile
}

func readShimCalls(t *testing.T, logFile string) []string {
	t.Helper()
	raw, err := os.ReadFile(logFile)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return nil
	}
	return strings.Split(trimmed, "\n")
}

func populateListFixture(t *testing.T, dir string, regularCount int) int {
	t.Helper()
	if err := os.Mkdir(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	special := map[string]string{
		".hidden":       "secret\n",
		"..dotdotfile":  "dots\n",
		"two words.txt": "space\n",
		"-dash.txt":     "dash\n",
	}
	for name, content := range special {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for i := range regularCount {
		name := fmt.Sprintf("file-%04d.txt", i)
		if err := os.WriteFile(filepath.Join(dir, name), []byte("hello\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return regularCount + len(special) + 1 // +1 for sub
}

func TestContainerFSListFixedPrograms(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell test runs on Linux and macOS")
	}

	shimDir, logFile := makeProgramCountingShims(t, "ls", "stat", "wc", "tr", "find", "awk")
	pathEnv := shimDir + string(os.PathListSeparator) + os.Getenv("PATH")

	runCase := func(fileCount int) ([]driver.FileEntry, []string) {
		t.Helper()
		if err := os.Remove(logFile); err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		dir := t.TempDir()
		wantTotal := populateListFixture(t, dir, fileCount)
		fs := newLocalShellContainerFS(dir, pathEnv)
		entries, err := fs.List(context.Background(), dir)
		if err != nil {
			t.Fatalf("List(%d files): %v", fileCount, err)
		}
		if len(entries) != wantTotal {
			t.Fatalf("List(%d files): got %d entries, want %d", fileCount, len(entries), wantTotal)
		}
		byName := make(map[string]driver.FileEntry, len(entries))
		for _, e := range entries {
			byName[e.Name] = e
			wantPath := filepath.ToSlash(filepath.Join(dir, e.Name))
			if e.Path != wantPath {
				t.Fatalf("entry %q path = %q, want %q", e.Name, e.Path, wantPath)
			}
		}
		if sub, ok := byName["sub"]; !ok || !sub.IsDir || sub.Size != 0 {
			t.Fatalf("unexpected sub entry: %+v ok=%v", sub, ok)
		}
		for name, wantSize := range map[string]int64{
			".hidden":       int64(len("secret\n")),
			"..dotdotfile":  int64(len("dots\n")),
			"two words.txt": int64(len("space\n")),
			"-dash.txt":     int64(len("dash\n")),
			"file-0000.txt": int64(len("hello\n")),
		} {
			got, ok := byName[name]
			if !ok || got.IsDir || got.Size != wantSize {
				t.Fatalf("unexpected entry %q: %+v ok=%v wantSize=%d", name, got, ok, wantSize)
			}
		}
		return entries, readShimCalls(t, logFile)
	}

	_, calls10 := runCase(10)
	_, calls1000 := runCase(1000)

	if len(calls1000) != len(calls10) {
		t.Fatalf("program count scaled with directory size: 10 files=%d (%v), 1000 files=%d (%v)", len(calls10), calls10, len(calls1000), calls1000)
	}
	if len(calls1000) > 6 {
		t.Fatalf("expected at most 6 program invocations, got %d (%v)", len(calls1000), calls1000)
	}
	for _, c := range calls1000 {
		if c == "wc" || c == "tr" {
			t.Fatalf("unexpected per-file program %q called in %v", c, calls1000)
		}
	}
}

func TestContainerFSListErrors(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell test runs on Linux and macOS")
	}
	ctx := context.Background()
	root := t.TempDir()
	fs := newLocalShellContainerFS(root, "")

	// Empty directory succeeds with zero entries.
	emptyDir := filepath.Join(root, "empty")
	if err := os.Mkdir(emptyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	entries, err := fs.List(ctx, emptyDir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("empty dir List = (%+v, %v), want empty nil error", entries, err)
	}

	// Nonexistent directory wraps os.ErrNotExist.
	if _, err := fs.List(ctx, filepath.Join(root, "does-not-exist")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing dir err = %v, want os.ErrNotExist", err)
	}

	// Regular file returns an error.
	regFile := filepath.Join(root, "file.txt")
	if err := os.WriteFile(regFile, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := fs.List(ctx, regFile); err == nil {
		t.Fatal("expected error listing a regular file")
	}

	// Unreadable directories wrap os.ErrPermission when not running as root.
	if os.Geteuid() == 0 {
		return
	}
	for _, mode := range []os.FileMode{0o000, 0o111, 0o444} {
		name := fmt.Sprintf("perm-%04o", mode)
		dir := filepath.Join(root, name)
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
		if err := os.Chmod(dir, mode); err != nil {
			t.Fatal(err)
		}
		if _, err := fs.List(ctx, dir); !errors.Is(err, os.ErrPermission) {
			t.Fatalf("mode %04o List err = %v, want os.ErrPermission", mode, err)
		}
	}
}

func TestParseContainerListStatOutput(t *testing.T) {
	stdout := strings.Join([]string{
		"drwxr-xr-x\t4096\t./sub",
		"-rw-r--r--\t17\t./two words.txt",
		"-rw-r--r--\t5\t./tab\tname.txt",
		"lrwxrwxrwx\t11\t./link",
	}, "\n") + "\n"

	entries, err := parseListOutput("/workspace", stdout)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(entries) != 4 {
		t.Fatalf("got %d entries, want 4: %+v", len(entries), entries)
	}
	if !entries[0].IsDir || entries[0].Name != "sub" || entries[0].Size != 0 || entries[0].Path != "/workspace/sub" {
		t.Fatalf("unexpected dir entry: %+v", entries[0])
	}
	if entries[1].IsDir || entries[1].Name != "two words.txt" || entries[1].Size != 17 || entries[1].Path != "/workspace/two words.txt" {
		t.Fatalf("unexpected file entry: %+v", entries[1])
	}
	if entries[2].IsDir || entries[2].Name != "tab\tname.txt" || entries[2].Size != 5 {
		t.Fatalf("unexpected tab name entry: %+v", entries[2])
	}
	if entries[3].IsDir || entries[3].Name != "link" || entries[3].Size != 0 {
		t.Fatalf("unexpected symlink entry: %+v", entries[3])
	}

	for _, bad := range []string{
		"-rw-r--r--\t1\t./",
		"drwxr-xr-x\t1\t.",
		"drwxr-xr-x\t1\t..",
		"dabcdefghi\t1\t./bogus",
	} {
		if _, err := parseListOutput("/workspace", bad+"\n"); err == nil {
			t.Fatalf("expected error for %q", bad)
		}
	}
}

func TestContainerFSListErrorMapping(t *testing.T) {
	tests := []struct {
		name     string
		exitCode int
		stderr   string
		wantErr  error
	}{
		{
			name:     "gnu ls permission denied exit 2",
			exitCode: 2,
			stderr:   "ls: cannot open directory '/x': Permission denied\n",
			wantErr:  os.ErrPermission,
		},
		{
			name:     "gnu ls missing exit 2",
			exitCode: 2,
			stderr:   "ls: cannot access '/x': No such file or directory\n",
			wantErr:  os.ErrNotExist,
		},
		{
			name:     "cd permission exit 13",
			exitCode: 13,
			stderr:   "permission denied\n",
			wantErr:  os.ErrPermission,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fs := &containerFS{
				root: "/",
				run: func(context.Context, string, io.Reader, ...string) (*driver.ExecResult, error) {
					return &driver.ExecResult{
						ExitCode: tc.exitCode,
						Stderr:   tc.stderr,
					}, nil
				},
			}
			_, err := fs.List(context.Background(), "/x")
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("List err = %v, want %v", err, tc.wantErr)
			}
		})
	}
}
