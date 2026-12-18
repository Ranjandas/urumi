//go:build !darwin

package sandbox

import (
	"fmt"
	"runtime"
)

func available() error {
	return fmt.Errorf("Urumi can't sandbox commands on %s yet", runtime.GOOS)
}

func wrapArgv(_ resolved, argv []string) []string {
	return argv
}

func hiddenRoots(resolved) []string { return nil }
