package sandbox

import (
	"runtime"
	"testing"
)

// Checks before Start rely on Unsupported agreeing with what the sandbox does when the lab starts.
func TestUnsupported(t *testing.T) {
	err := Unsupported(Permissions{Docker: true})
	if runtime.GOOS == "windows" {
		if err == nil {
			t.Fatal("want Docker unsupported on Windows")
		}
		if startErr := prepareDocker(&resolved{}); startErr == nil || startErr.Error() != err.Error() {
			t.Errorf("Unsupported says %v, but starting says %v", err, startErr)
		}
	} else if err != nil {
		t.Fatalf("want Docker supported here, got %v", err)
	}
	if err := Unsupported(Permissions{Internet: true, Read: []string{"/etc/hosts"}}); err != nil {
		t.Fatalf("want network and reads supported, got %v", err)
	}
}
