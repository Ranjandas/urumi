//go:build !windows

package driver

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestLocalFSRefusesPipesAndHugeFiles(t *testing.T) {
	root := t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(root, "pipe"), 0o600); err != nil {
		t.Fatal(err)
	}
	huge, err := os.Create(filepath.Join(root, "huge"))
	if err != nil {
		t.Fatal(err)
	}
	if err := huge.Truncate(maxFileRead + 1); err != nil {
		t.Fatal(err)
	}
	huge.Close()
	lfs, err := NewLocalFS(root)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for name, use := range map[string]func() error{
		"read":  func() error { _, err := lfs.ReadFile(ctx, "pipe"); return err },
		"write": func() error { return lfs.WriteFile(ctx, "pipe", []byte("x"), 0) },
	} {
		done := make(chan error, 1)
		go func() { done <- use() }()
		select {
		case err := <-done:
			if !errors.Is(err, errNotRegular) {
				t.Errorf("%s a pipe: %v", name, err)
			}
		case <-time.After(5 * time.Second):
			t.Errorf("%s a pipe: still waiting", name)
		}
	}
	if _, err := lfs.ReadFile(ctx, "huge"); err == nil || !strings.Contains(err.Error(), "larger than 64 MB") {
		t.Errorf("read a huge file: %v", err)
	}
}
