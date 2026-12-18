package driver

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestLocalFSRefusesLinksOutOfItsFolder covers a lab that puts links in its workspace pointing to
// files elsewhere, such as ~/.zshrc. The editor must not read or change them.
func TestLocalFSRefusesLinksOutOfItsFolder(t *testing.T) {
	ctx := context.Background()
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secret, []byte("do not read\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	for name, target := range map[string]string{
		"notes.txt": secret,
		"dir":       outside,
		"up":        "../" + filepath.Base(outside),
	} {
		if err := os.Symlink(target, filepath.Join(root, name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "own.txt"), []byte("mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("own.txt", filepath.Join(root, "inside-link")); err != nil {
		t.Fatal(err)
	}

	lfs, err := NewLocalFS(root)
	if err != nil {
		t.Fatal(err)
	}

	for _, p := range []string{"notes.txt", "dir/secret.txt", "up/secret.txt", filepath.Join(root, "notes.txt"), "../" + filepath.Base(outside) + "/secret.txt"} {
		if b, err := lfs.ReadFile(ctx, p); err == nil {
			t.Errorf("ReadFile(%q) read %q through a link out of the folder", p, b)
		}
		if _, err := lfs.Stat(ctx, p); err == nil {
			t.Errorf("Stat(%q) followed a link out of the folder", p)
		}
		if err := lfs.WriteFile(ctx, p, []byte("changed\n"), 0o644); err == nil {
			t.Errorf("WriteFile(%q) wrote through a link out of the folder", p)
		}
		if err := lfs.WriteFileExclusive(ctx, p, []byte("changed\n"), 0o644); err == nil {
			t.Errorf("WriteFileExclusive(%q) wrote through a link out of the folder", p)
		}
	}
	if _, err := lfs.ReadFile(ctx, "notes.txt"); err == nil || !strings.Contains(err.Error(), "points outside the lab's folder") {
		t.Errorf("the error doesn't say why: %v", err)
	}
	if _, err := lfs.List(ctx, "dir"); err == nil {
		t.Error("List followed a link to a folder outside")
	}
	if err := lfs.MkdirAll(ctx, "dir/new"); err == nil {
		t.Error("MkdirAll made a folder through a link outside")
	}
	if _, err := os.Stat(filepath.Join(outside, "new")); err == nil {
		t.Error("a folder was made outside")
	}
	if b, _ := os.ReadFile(secret); string(b) != "do not read\n" {
		t.Errorf("the file outside changed: %q", b)
	}

	// Links that stay inside the folder still work, and so do absolute paths inside it.
	if b, err := lfs.ReadFile(ctx, "inside-link"); err != nil || string(b) != "mine\n" {
		t.Errorf("ReadFile through a link inside the folder: %q, %v", b, err)
	}
	if b, err := lfs.ReadFile(ctx, filepath.Join(root, "own.txt")); err != nil || string(b) != "mine\n" {
		t.Errorf("ReadFile with an absolute path inside: %q, %v", b, err)
	}
	entries, err := lfs.List(ctx, ".")
	if err != nil || len(entries) != 5 {
		t.Errorf("List(.) = %d entries, %v; want 5", len(entries), err)
	}
}

func TestNewLocalFSNeedsAFolder(t *testing.T) {
	for _, root := range []string{"", " ", "/"} {
		if _, err := NewLocalFS(root); err == nil {
			t.Errorf("NewLocalFS(%q) accepted a root that shows the whole computer", root)
		}
	}
}
