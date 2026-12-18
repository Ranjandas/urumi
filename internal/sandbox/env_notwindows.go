//go:build !windows

package sandbox

// dropEnv reports whether a variable must not reach sandboxed commands. HOME and TMPDIR are enough
// outside Windows.
func dropEnv(string) bool { return false }

// platformEnv returns the variables this system needs to point commands at the session's folders.
func platformEnv(resolved) []string { return nil }

func checkTerminal(string) error { return nil }
