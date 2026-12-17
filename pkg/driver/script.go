package driver

import (
	"context"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// ScriptCommand returns a command that runs the pack script at path. Windows cannot start a shell
// script directly, so there anything that is not a Windows program runs with the sh on PATH, such
// as the one from Git for Windows.
func ScriptCommand(ctx context.Context, path string) *exec.Cmd {
	if runtime.GOOS == "windows" {
		switch strings.ToLower(filepath.Ext(path)) {
		case ".exe", ".com", ".bat", ".cmd":
		default:
			return exec.CommandContext(ctx, "sh", filepath.ToSlash(path))
		}
	}
	return exec.CommandContext(ctx, path)
}
