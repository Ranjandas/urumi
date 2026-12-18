//go:build !darwin && !linux && !windows

package sandbox

import (
	"fmt"
	"runtime"
)

func available() error {
	return fmt.Errorf("Urumi can't sandbox commands on %s yet", runtime.GOOS)
}

func wrapArgv(_ resolved, argv []string) ([]string, error) {
	return argv, nil
}

func hiddenRoots(resolved) []string { return nil }
