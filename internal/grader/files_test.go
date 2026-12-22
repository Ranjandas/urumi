//go:build !windows

package grader

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/Ranjandas/urumi/internal/sandbox"
	"github.com/Ranjandas/urumi/pkg/driver"
	"github.com/Ranjandas/urumi/pkg/schema"
)

// runHere is a lab whose commands run on this computer, so that a check goes through the shell script it uses in
// containers and over SSH.
var runHere = &mockExecDriver{execFn: func(ctx context.Context, _ driver.TargetEndpoint, req driver.ExecRequest) (*driver.ExecResult, error) {
	cmd := exec.CommandContext(ctx, req.Cmd, req.Args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		return nil, err
	}
	return &driver.ExecResult{ExitCode: cmd.ProcessState.ExitCode(), Stdout: stdout.String(), Stderr: stderr.String()}, nil
}}

func TestFileChecksAreTheSameInEveryLab(t *testing.T) {
	dir := t.TempDir()
	add := func(name string, mode os.FileMode) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("hello\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
		return path
	}
	folder := filepath.Join(dir, "folder")
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(folder, 0o770|os.ModeSticky); err != nil {
		t.Fatal(err)
	}
	pipe := filepath.Join(dir, "pipe")
	if err := syscall.Mkfifo(pipe, 0o600); err != nil {
		t.Fatal(err)
	}
	link := func(name, to string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.Symlink(to, path); err != nil {
			t.Fatal(err)
		}
		return path
	}
	plain := add("plain", 0o644)
	unreadable := add("unreadable", 0o200)

	content := map[string]any{"content": map[string]any{"contains": "hello"}}
	mode := map[string]any{"mode": "0200"}
	for name, c := range map[string]struct {
		path, mode string // no mode for links, whose own mode differs between systems
		assert     map[string]any
		content    any
		fails      bool
	}{
		"plain":                      {path: plain, mode: "0644", assert: content, content: "hello\n"},
		"setuid":                     {path: add("setuid", 0o755|os.ModeSetuid), mode: "4755", assert: content, content: "hello\n"},
		"setgid":                     {path: add("setgid", 0o750|os.ModeSetgid), mode: "2750", assert: content, content: "hello\n"},
		"sticky folder":              {path: folder, mode: "1770", assert: content},
		"pipe":                       {path: pipe, mode: "0600", assert: content},
		"link":                       {path: link("link", plain), assert: content, content: "hello\n"},
		"link to nothing":            {path: link("nothing", filepath.Join(dir, "none")), assert: content},
		"link to a folder":           {path: link("to-folder", folder), assert: content},
		"link to a pipe":             {path: link("to-pipe", pipe), assert: content},
		"unreadable":                 {path: unreadable, assert: content, fails: true},
		"unreadable, in a CEL check": {path: unreadable, assert: map[string]any{"cel": "size(self.content) == 0"}, fails: true},
		"unreadable, mode only":      {path: unreadable, mode: "0200", assert: mode},
	} {
		t.Run(name, func(t *testing.T) {
			if strings.HasPrefix(name, "unreadable") && os.Getuid() == 0 {
				t.Skip("root can read every file")
			}
			for _, lab := range []string{"local", "docker-exec", "ssh"} {
				chk := schema.CheckSpec{ID: "c", Probe: "file", Path: c.path, Assert: c.assert}
				var got map[string]any
				var err error
				if lab == "local" {
					got, _, err = probeLocalFile(t.Context(), chk, chk.Path, "", map[string]any{"exists": false})
				} else {
					chk.Target = "app"
					target := driver.TargetEndpoint{ID: "app", Transport: schema.TransportSpec{Type: lab}}
					got, _, err = probeFile(t.Context(), chk, gradeExecEnv{}, runHere, map[string]driver.TargetEndpoint{"app": target})
				}
				if c.fails {
					if err == nil {
						t.Errorf("%s: an unreadable file gave %v, want an error", lab, got)
					}
					continue
				}
				if err != nil {
					t.Errorf("%s: %v", lab, err)
					continue
				}
				if got["exists"] != true || got["content"] != c.content || c.mode != "" && got["mode"] != c.mode {
					t.Errorf("%s: got %v; want mode %q and content %v", lab, got, c.mode, c.content)
				}
			}
		})
	}
}

func TestFileChecksOnAFileThatIsTooLarge(t *testing.T) {
	path := filepath.Join(t.TempDir(), "large")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(sandbox.MaxCheckedFile + 1); err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		t.Fatal(err)
	}
	sum := hex.EncodeToString(h.Sum(nil))

	probe := func(lab string, assert map[string]any) (map[string]any, error) {
		chk := schema.CheckSpec{ID: "c", Probe: "file", Path: path, Assert: assert}
		if lab == "local" {
			got, _, err := probeLocalFile(t.Context(), chk, path, "", map[string]any{})
			return got, err
		}
		chk.Target = "app"
		target := driver.TargetEndpoint{ID: "app", Transport: schema.TransportSpec{Type: lab}}
		got, _, err := probeFile(t.Context(), chk, gradeExecEnv{}, runHere, map[string]driver.TargetEndpoint{"app": target})
		return got, err
	}
	for _, lab := range []string{"local", "docker-exec"} {
		got, err := probe(lab, map[string]any{"sha256": sum})
		if err != nil || got["sha256"] != sum || got["content"] != nil {
			t.Errorf("%s: checksum = %v, %v, want %s", lab, got["sha256"], err, sum)
		}
		if _, err := probe(lab, map[string]any{"content": map[string]any{"contains": "x"}}); !errors.Is(err, sandbox.ErrTooLarge) {
			t.Errorf("%s: content check: %v, want ErrTooLarge", lab, err)
		}
	}
}
