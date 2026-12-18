package sandbox

import (
	_ "embed"
	"fmt"
	"os"
)

// sandboxExec is macOS's program that runs a command under a sandbox profile. Apple marks it as
// deprecated, but ships it and uses the same mechanism for its own programs.
const sandboxExec = "/usr/bin/sandbox-exec"

// profile denies everything, then allows what a lab needs. Folders come in as parameters, never pasted
// into the text, so a folder name can't change the rules.
//
//go:embed urumi.sb
var profile string

func available() error {
	if _, err := os.Stat(sandboxExec); err != nil {
		return fmt.Errorf("%s is missing, so commands can't be sandboxed on this Mac", sandboxExec)
	}
	return nil
}

func wrapArgv(r resolved, argv []string) ([]string, error) {
	out := []string{
		sandboxExec, "-p", profile,
		"-D", "WORKSPACE=" + r.Workspace,
		"-D", "SESSION_HOME=" + r.Home,
		"-D", "SESSION_TMP=" + r.Tmp,
		"-D", "PACK=" + r.PackDir,
		"-D", "HOME=" + r.RealHome,
	}
	return append(out, argv...), nil
}

// hiddenRoots are the folders the profile doesn't let commands read. Keep it in step with urumi.sb.
func hiddenRoots(r resolved) []string {
	return []string{r.RealHome, "/Users", "/Volumes", "/private/var/folders", "/private/tmp", "/private/var/tmp"}
}
