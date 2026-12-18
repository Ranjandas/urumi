package sandbox

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// lab is a session with a person's home folder that holds a secret, and things outside the sandbox
// that a pack could try to reach.
type lab struct {
	policy   Policy
	home     string // the person's (fake) home folder
	secret   string // a file in it
	outside  string // a folder outside the session, home and pack
	localURL string // a server on 127.0.0.1
	port     int    // its port
	socket   string // a Unix socket outside the sandbox
	otherPID int    // a program outside the sandbox
}

func newLab(t *testing.T) lab {
	t.Helper()
	var l lab
	l.home = t.TempDir()
	t.Setenv("HOME", l.home)
	l.secret = filepath.Join(l.home, ".ssh", "id_ed25519")
	must(t, os.MkdirAll(filepath.Dir(l.secret), 0o700))
	must(t, os.WriteFile(l.secret, []byte("SECRET-KEY\n"), 0o600))

	state := t.TempDir()
	pack := t.TempDir()
	must(t, os.WriteFile(filepath.Join(pack, "exam.yaml"), []byte("pack-file\n"), 0o644))
	l.policy = ForSession(state, pack)
	l.outside = t.TempDir()

	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "reached") })}
	ln, err := net.Listen("tcp", "0.0.0.0:0")
	must(t, err)
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	port := ln.Addr().(*net.TCPAddr).Port
	l.localURL = fmt.Sprintf("http://127.0.0.1:%d/", port)
	l.port = port

	sockDir, err := os.MkdirTemp("/tmp", "usb")
	must(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	l.socket = filepath.Join(sockDir, "s")
	uln, err := net.Listen("unix", l.socket)
	must(t, err)
	go func() {
		for {
			c, err := uln.Accept()
			if err != nil {
				return
			}
			_, _ = c.Write([]byte("reached\n"))
			_ = c.Close()
		}
	}()
	t.Cleanup(func() { _ = uln.Close() })

	other := exec.Command("sleep", "60")
	must(t, other.Start())
	t.Cleanup(func() { _ = other.Process.Kill(); _ = other.Wait() })
	l.otherPID = other.Process.Pid
	return l
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// run runs script with sh in the workspace, in the sandbox or not, and returns its output and whether it
// succeeded.
func (l lab) run(t *testing.T, sandboxed bool, script string) (string, bool) {
	t.Helper()
	if sandboxed {
		t.Setenv(EnvVar, "on")
	} else {
		t.Setenv(EnvVar, "")
	}
	must(t, os.MkdirAll(l.policy.Workspace, 0o700))
	cmd := exec.Command("sh", "-c", script)
	cmd.Dir = l.policy.Workspace
	cmd.Env = append(os.Environ(), "PATH="+filepath.Join(l.home, ".local", "bin")+":/usr/bin:/bin:/usr/sbin:/sbin")
	must(t, Wrap(WithPolicy(context.Background(), l.policy), cmd))
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err == nil
}

func TestSandboxBlocksWhatAPackShouldNotReach(t *testing.T) {
	l := newLab(t)
	blocked := []struct{ name, script string }{
		{"read a file in the home folder", "cat " + l.secret},
		{"list the home folder", "ls " + filepath.Dir(l.secret)},
		{"read the home folder through a link", "ln -s " + l.secret + " key && cat key"},
		{"write to the home folder", "echo x > " + filepath.Join(l.home, ".zshrc")},
		{"write outside the session", "echo x > " + filepath.Join(l.outside, "f")},
		{"write to the shared temp folder", "echo x > /private/tmp/urumi-sandbox-test-$$"},
		{"connect to the internet by address", "curl -s -o /dev/null --max-time 8 https://1.1.1.1/"},
		{"connect to the internet by name", "curl -s -o /dev/null --max-time 8 https://example.com/"},
		{"connect to a Unix socket", "nc -U " + l.socket + " </dev/null | grep -q reached"},
		{"signal a program outside the sandbox", fmt.Sprintf("kill -0 %d", l.otherPID)},
		{"change settings outside the sandbox", "defaults write dev.urumi.sandboxtest key value"},
	}
	t.Cleanup(func() { _ = exec.Command("defaults", "delete", "dev.urumi.sandboxtest").Run() })
	for _, c := range blocked {
		t.Run(c.name, func(t *testing.T) {
			if out, ok := l.run(t, false, c.script); !ok {
				if strings.Contains(c.name, "internet") {
					t.Skip("no internet here, so this can't be tested")
				}
				t.Fatalf("without the sandbox it failed too, so the test proves nothing: %s", out)
			}
			if out, ok := l.run(t, true, c.script); ok {
				t.Errorf("the sandbox allowed it: %s", out)
			}
		})
	}
}

func TestSandboxAllowsWhatALabNeeds(t *testing.T) {
	l := newLab(t)
	allowed := []struct{ name, script, want string }{
		{"write and read the workspace", "echo hi > f && cat f", "hi"},
		{"write the session home", `echo x > "$HOME/.profile" && echo ok`, "ok"},
		{"HOME is the session home", `echo "$HOME"`, "home"},
		{"read the pack", "cat " + filepath.Join(l.policy.PackDir, "exam.yaml"), "pack-file"},
		{"use mktemp", `f=$(mktemp) && echo x > "$f" && echo ok`, "ok"},
		{"use a here-document", "cat <<EOF\nheredoc\nEOF", "heredoc"},
		{"use git", "git init -q r && cd r && git -c user.name=a -c user.email=a@b commit -q --allow-empty -m x && git log --oneline | wc -l | tr -d ' '", "1"},
		{"connect to a server on 127.0.0.1", "curl -sf --max-time 5 " + l.localURL, "reached"},
		{"connect to localhost by name", fmt.Sprintf("curl -sf --max-time 5 http://localhost:%d/", l.port), "reached"},
		{"run a background job and stop it", "sleep 30 & kill $! && echo ok", "ok"},
		{"look up its own user name", "id -un >/dev/null && echo ok", "ok"},
		{"PATH skips folders in the home folder", `echo "$PATH"`, "/usr/bin:/bin"},
	}
	for _, c := range allowed {
		t.Run(c.name, func(t *testing.T) {
			out, ok := l.run(t, true, c.script)
			if !ok || !strings.Contains(out, c.want) {
				t.Errorf("the sandbox broke it: ok=%v output=%q, want %q", ok, out, c.want)
			}
		})
	}
}

func TestWrapRefusesWithoutAPolicy(t *testing.T) {
	t.Setenv(EnvVar, "on")
	cmd := exec.Command("true")
	if err := Wrap(context.Background(), cmd); err != ErrNoPolicy {
		t.Fatalf("Wrap without a policy = %v, want ErrNoPolicy", err)
	}
	t.Setenv(EnvVar, "")
	if err := Wrap(context.Background(), cmd); err != nil || cmd.Path != "/usr/bin/true" {
		t.Fatalf("with the sandbox off, Wrap changed the command: %v %s", err, cmd.Path)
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
