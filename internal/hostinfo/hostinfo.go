// Package hostinfo reads the memory and disk space of the computer Urumi runs on.
package hostinfo

import (
	"os"
	"path/filepath"
)

// FreeDisk returns the bytes available to the current user on the volume that holds path. The path
// doesn't have to exist yet.
func FreeDisk(path string) (uint64, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return 0, err
	}
	for {
		if _, err := os.Stat(abs); err == nil || filepath.Dir(abs) == abs {
			return freeDisk(abs)
		}
		abs = filepath.Dir(abs)
	}
}
