package fsperm

import (
	"io/fs"
	"os"
	"path/filepath"
)

// IsSharedBaseDir reports whether dir is a shared system or user root directory
// (/, ., os.TempDir, or the current user's home directory) whose permissions
// should not be tightened to 0700.
func IsSharedBaseDir(dir string) bool {
	cleaned := filepath.Clean(dir)
	if cleaned == filepath.Clean(string(filepath.Separator)) || cleaned == "." {
		return true
	}
	if cleaned == filepath.Clean(os.TempDir()) {
		return true
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" && cleaned == filepath.Clean(home) {
		return true
	}
	return false
}

// ChmodPrivateDir sets dir to 0700 unless dir is a shared base directory.
func ChmodPrivateDir(dir string) error {
	if IsSharedBaseDir(dir) {
		return nil
	}
	return os.Chmod(dir, 0o700)
}

// EnsurePrivateDir creates dir with mode 0700 and tightens its permissions to
// 0700 unless dir is a shared base directory.
func EnsurePrivateDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return ChmodPrivateDir(dir)
}

// PrivateFileMode returns 0700 if mode has the owner-execute bit set, and 0600 otherwise.
func PrivateFileMode(mode fs.FileMode) fs.FileMode {
	if mode&0o100 != 0 {
		return 0o700
	}
	return 0o600
}
