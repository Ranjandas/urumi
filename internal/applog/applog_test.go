package applog

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func openTest(t *testing.T, dir string, debugOn bool) (*Log, *bytes.Buffer) {
	t.Helper()
	var console bytes.Buffer
	l, err := Open(dir, debugOn, &console)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	return l, &console
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestLogHidesSecrets(t *testing.T) {
	l, console := openTest(t, filepath.Join(t.TempDir(), "logs"), false)
	Hide("hunter2-long")
	Hide("hunter2")
	Hide("two\n\"lines\"")
	Hide("1")
	slog.Info("text hunter2", "a", "x hunter2-long y", "err", fmt.Errorf("sent %q: %w", "hunter2", errors.New("two\n\"lines\"")),
		"url", "https://me:s3cret@example.com/a", "qurl", "https://example.com/catalog.json?token=qsecret&x=1", "n", 1)
	slog.Debug("not this")
	got := read(t, l.Path())
	for _, bad := range []string{"hunter2", "long", "lines", "s3cret", "qsecret", "not this"} {
		if strings.Contains(got, bad) {
			t.Errorf("the log has %q: %s", bad, got)
		}
	}
	if !strings.Contains(got, "n=1") || !strings.Contains(got, "example.com/a") || !strings.Contains(got, "example.com/catalog.json?[REDACTED]") {
		t.Errorf("the log lost something: %s", got)
	}
	if console.Len() != 0 {
		t.Errorf("wrote to the terminal without --debug: %s", console)
	}
	if runtime.GOOS != "windows" {
		for path, want := range map[string]os.FileMode{l.Path(): 0o600, filepath.Dir(l.Path()): 0o700} {
			if info, err := os.Stat(path); err != nil || info.Mode().Perm() != want {
				t.Errorf("%s: %v, %v, want %v", path, info.Mode(), err, want)
			}
		}
	}
}

func TestDebugLogsMoreAndToTheTerminal(t *testing.T) {
	l, console := openTest(t, t.TempDir(), true)
	slog.Debug("detail")
	if !strings.Contains(read(t, l.Path()), "detail") || !strings.Contains(console.String(), "detail") {
		t.Error("the detail is missing")
	}
}

func TestLogSizeIsLimited(t *testing.T) {
	dir := t.TempDir()
	for i := range 2 * maxFiles {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("urumi-20200101-0000%02d-1.log", i)), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	l, _ := openTest(t, dir, false)
	files, _ := filepath.Glob(filepath.Join(dir, "*"))
	if len(files) != maxFiles || files[len(files)-1] != l.Path() {
		t.Errorf("%d files, want the newest %d: %v", len(files), maxFiles, files)
	}

	slog.Info("long", "v", strings.Repeat("x", 10*maxValue)+"end")
	if got := read(t, l.Path()); len(got) > maxValue+200 || !strings.Contains(got, "end") {
		t.Errorf("a long value takes %d bytes", len(got))
	}
	for i := range 2 * maxFileSize / maxValue {
		slog.Info("fill", "i", i, "v", strings.Repeat("x", maxValue))
	}
	slog.Info("last")
	if !strings.Contains(read(t, l.Path()), "last") {
		t.Error("the newest message is missing")
	}
	for _, path := range []string{l.file.path, l.file.older} {
		if info, err := os.Stat(path); err != nil || info.Size() > maxFileSize {
			t.Errorf("%s: %v, %v", path, info, err)
		}
	}
}

func TestRecoverLogsACrash(t *testing.T) {
	l, _ := openTest(t, t.TempDir(), false)
	func() {
		defer Recover("test the log", "session", "s1")
		panic("boom")
	}()
	got := read(t, l.Path())
	for _, want := range []string{"boom", "session=s1", "test the log", "TestRecoverLogsACrash"} {
		if !strings.Contains(got, want) {
			t.Errorf("the log has no %q: %s", want, got)
		}
	}
}
