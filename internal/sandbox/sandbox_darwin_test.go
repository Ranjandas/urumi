package sandbox

import (
	"os/exec"
	"path/filepath"
	"testing"
)

const sharedTmp = "/private/tmp"

// platformBlocked doesn't include listening on every address: Seatbelt can't tell 0.0.0.0 from
// 127.0.0.1 when a program binds, and it refuses explicit addresses in rules, so a sandboxed command on
// macOS can listen on every address. Whether other computers can connect in is up to macOS's firewall.
func platformBlocked(t *testing.T, _ lab) []blockedCase {
	t.Cleanup(func() { _ = exec.Command("defaults", "delete", "dev.urumi.sandboxtest").Run() })
	return []blockedCase{
		{"change settings outside the sandbox", "defaults write dev.urumi.sandboxtest key value"},
	}
}

func TestVisiblePath(t *testing.T) {
	ws := t.TempDir()
	r := resolved{Policy: Policy{Workspace: ws}, RealHome: "/Users/a"}
	real, _ := filepath.EvalSymlinks(ws)
	r.Workspace = real
	got := visiblePath(r, "/Users/a/.nvm/bin:/opt/homebrew/bin:/Users/b/bin:/usr/bin::/tmp/x:"+ws+"/bin:/Volumes/USB/bin")
	if want := "/opt/homebrew/bin:/usr/bin:" + ws + "/bin"; got != want {
		t.Errorf("visiblePath = %q, want %q", got, want)
	}
}
