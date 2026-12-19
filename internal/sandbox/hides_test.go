//go:build darwin || linux

package sandbox

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHidesTheHomeFolderBeforeASessionExists(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	bin := filepath.Join(home, "local", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}

	for _, dir := range []string{home, bin, filepath.Join(home, "not", "made", "yet")} {
		if !Hides(dir) {
			t.Errorf("Hides(%q) = false; the sandbox hides the home folder", dir)
		}
	}
	for _, dir := range []string{"/usr/bin", "/bin", "/usr/local/bin"} {
		if Hides(dir) {
			t.Errorf("Hides(%q) = true; the sandbox runs programs from system folders", dir)
		}
	}

	sep := string(os.PathListSeparator)
	got := VisiblePathList(strings.Join([]string{bin, "/usr/bin", "", home, "/bin"}, sep))
	if want := "/usr/bin" + sep + "/bin"; got != want {
		t.Errorf("VisiblePathList = %q, want %q", got, want)
	}
}

func TestApplies(t *testing.T) {
	t.Setenv(EnvVar, "")
	if !Applies(Permissions{}) {
		t.Error("the sandbox is on by default")
	}
	if Applies(Permissions{Off: true}) {
		t.Error("a profile with sandbox: off runs without it")
	}
	t.Setenv(EnvVar, "off")
	if Applies(Permissions{}) {
		t.Error("URUMI_SANDBOX=off turns it off")
	}
}
