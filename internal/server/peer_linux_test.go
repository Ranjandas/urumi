package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
)

// TestFromAnotherUser connects as this user, and as another one where the test may switch users.
func TestFromAnotherUser(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, fromAnotherUser(r))
	}))
	defer srv.Close()

	curl, err := exec.LookPath("curl")
	if err != nil {
		t.Skip("needs curl")
	}
	out, err := exec.Command(curl, "-s", srv.URL).CombinedOutput()
	if err != nil || string(out) != "false" {
		t.Errorf("own connection: %q, %v; want false", out, err)
	}

	cmd := exec.Command(curl, "-s", srv.URL)
	if os.Getuid() == 0 {
		cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: 65534, Gid: 65534}}
	} else if exec.Command("sudo", "-n", "-u", "nobody", "true").Run() == nil {
		cmd = exec.Command("sudo", "-n", "-u", "nobody", curl, "-s", srv.URL)
	} else {
		t.Skip("can't run a program as another user here")
	}
	if out, err := cmd.CombinedOutput(); err != nil || strings.TrimSpace(string(out)) != "true" {
		t.Errorf("another user's connection: %q, %v; want true", out, err)
	}
}
