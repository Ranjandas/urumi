package fsperm

import (
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestIsSharedBaseDir(t *testing.T) {
	if !IsSharedBaseDir(string(filepath.Separator)) {
		t.Fatalf("expected root separator to be shared base dir")
	}
	if !IsSharedBaseDir(".") {
		t.Fatalf("expected '.' to be shared base dir")
	}
	if !IsSharedBaseDir(os.TempDir()) {
		t.Fatalf("expected os.TempDir() to be shared base dir")
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if !IsSharedBaseDir(home) {
			t.Fatalf("expected user home %q to be shared base dir", home)
		}
	}
	nested := filepath.Join(t.TempDir(), "urumi-private")
	if IsSharedBaseDir(nested) {
		t.Fatalf("expected nested dir %q not to be shared base dir", nested)
	}
}

func TestChmodAndEnsurePrivateDir(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX chmod permission bits are not enforced on Windows")
	}

	dir := filepath.Join(t.TempDir(), "nested", "state")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatalf("Chmod 0755: %v", err)
	}

	if err := ChmodPrivateDir(dir); err != nil {
		t.Fatalf("ChmodPrivateDir: %v", err)
	}
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if info.Mode().Perm() != 0o700 {
		t.Fatalf("mode = %04o, want 0700", info.Mode().Perm())
	}

	fresh := filepath.Join(t.TempDir(), "fresh", "dir")
	if err := EnsurePrivateDir(fresh); err != nil {
		t.Fatalf("EnsurePrivateDir: %v", err)
	}
	info, err = os.Stat(fresh)
	if err != nil {
		t.Fatalf("Stat fresh: %v", err)
	}
	if info.Mode().Perm() != 0o700 {
		t.Fatalf("fresh mode = %04o, want 0700", info.Mode().Perm())
	}

	// Shared base directories should be a no-op.
	if err := ChmodPrivateDir(os.TempDir()); err != nil {
		t.Fatalf("ChmodPrivateDir(TempDir): %v", err)
	}
}

func TestPrivateFileMode(t *testing.T) {
	cases := []struct {
		in   fs.FileMode
		want fs.FileMode
	}{
		{in: 0o644, want: 0o600},
		{in: 0o600, want: 0o600},
		{in: 0o666, want: 0o600},
		{in: 0o755, want: 0o700},
		{in: 0o700, want: 0o700},
		{in: 0o711, want: 0o700},
		{in: 0o655, want: 0o600}, // group/other exec without owner exec -> 0600
	}
	for _, tc := range cases {
		if got := PrivateFileMode(tc.in); got != tc.want {
			t.Errorf("PrivateFileMode(%04o) = %04o, want %04o", tc.in, got, tc.want)
		}
	}
}
