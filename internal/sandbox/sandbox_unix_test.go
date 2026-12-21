//go:build darwin || linux

package sandbox

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"
)

// helperEnv makes the test binary act as a small program that tries one network call, for calls a
// shell can't make. newLab copies the binary into the pack, where sandboxed commands can run it.
const helperEnv = "URUMI_SANDBOX_TEST_HELPER"

func TestMain(m *testing.M) {
	if mode := os.Getenv(helperEnv); mode != "" {
		os.Exit(helper(mode))
	}
	os.Exit(m.Run())
}

func helper(mode string) int {
	var err error
	switch mode {
	case "listen-all":
		var ln net.Listener
		if ln, err = net.Listen("tcp4", "0.0.0.0:0"); err == nil {
			ln.Close()
		}
	case "listen-loopback":
		var ln net.Listener
		if ln, err = net.Listen("tcp", "127.0.0.1:0"); err == nil {
			ln.Close()
		}
	case "connect-thread":
		// Connect from a thread that isn't the program's first, as name lookups in a thread of their own do.
		// main holds the first thread, so the goroutine gets another.
		runtime.LockOSThread()
		done := make(chan error)
		go func() {
			runtime.LockOSThread()
			c, err := net.Dial("tcp", os.Getenv("URUMI_SANDBOX_TEST_ADDR"))
			if err == nil {
				c.Close()
			}
			done <- err
		}()
		err = <-done
	case "unix":
		// Talk to itself over a Unix socket, as Terraform does with its providers.
		path := os.Getenv("URUMI_SANDBOX_TEST_ADDR")
		var ln net.Listener
		if ln, err = net.Listen("unix", path); err != nil {
			break
		}
		defer ln.Close()
		go func() {
			if c, err := ln.Accept(); err == nil {
				_, _ = c.Write([]byte("ok"))
				c.Close()
			}
		}()
		// Dial the address the socket reports, as Terraform does with the one its provider prints.
		var c net.Conn
		if c, err = net.Dial("unix", ln.Addr().String()); err == nil {
			buf := make([]byte, 2)
			_, err = io.ReadFull(c, buf)
			c.Close()
		}
	case "unix-listen":
		var ln net.Listener
		if ln, err = net.Listen("unix", os.Getenv("URUMI_SANDBOX_TEST_ADDR")); err == nil {
			ln.Close()
		}
	case "udp":
		var c net.Conn
		if c, err = net.Dial("udp", "1.1.1.1:53"); err == nil {
			_, err = c.Write([]byte("x"))
			c.Close()
		}
	default:
		err = fmt.Errorf("unknown mode %q", mode)
	}
	if err != nil {
		fmt.Println(err)
		return 1
	}
	fmt.Println("ok")
	return 0
}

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
	helper   string // the test binary, in the pack, run as a helper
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
	must(t, os.WriteFile(filepath.Join(pack, "urumi.yaml"), []byte("pack-file\n"), 0o644))
	l.helper = filepath.Join(pack, "helper")
	copyFile(t, l.helper)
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
	usrv := &http.Server{Handler: srv.Handler}
	go func() { _ = usrv.Serve(uln) }()
	t.Cleanup(func() { _ = usrv.Close() })

	other := exec.Command("sleep", "60")
	must(t, other.Start())
	t.Cleanup(func() { _ = other.Process.Kill(); _ = other.Wait() })
	l.otherPID = other.Process.Pid
	return l
}

// copyFile copies the test binary to dst.
func copyFile(t *testing.T, dst string) {
	t.Helper()
	exe, err := os.Executable()
	must(t, err)
	in, err := os.Open(exe)
	must(t, err)
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY, 0o755)
	must(t, err)
	_, err = io.Copy(out, in)
	must(t, err)
	must(t, out.Close())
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
		if err := Available(); err != nil {
			t.Skipf("the sandbox can't run here: %v", err)
		}
		t.Setenv(EnvVar, "on")
	} else {
		t.Setenv(EnvVar, "off")
	}
	// Each run starts with an empty workspace, so a run can't pass or fail because of what the one
	// before it left behind.
	must(t, os.RemoveAll(l.policy.Workspace))
	must(t, os.MkdirAll(l.policy.Workspace, 0o700))
	// Urumi's own records, which sit next to the workspace.
	state := filepath.Dir(l.policy.Workspace)
	must(t, os.MkdirAll(filepath.Join(state, "logs"), 0o700))
	must(t, os.WriteFile(filepath.Join(state, "logs", "run.log"), []byte("log\n"), 0o600))
	must(t, os.WriteFile(filepath.Join(state, "exec-session.json"), []byte("{}\n"), 0o600))
	cmd := exec.Command("sh", "-c", script)
	cmd.Dir = l.policy.Workspace
	cmd.Env = append(os.Environ(), "PATH="+filepath.Join(l.home, ".local", "bin")+":/usr/bin:/bin:/usr/sbin:/sbin")
	must(t, Wrap(WithPolicy(context.Background(), l.policy), cmd))
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err == nil
}

// blockedCase is something a sandboxed command must not be able to do.
type blockedCase struct{ name, script string }

func TestSandboxBlocksWhatAPackShouldNotReach(t *testing.T) {
	l := newLab(t)
	blocked := []blockedCase{
		{"read a file in the home folder", "cat " + l.secret},
		{"list the home folder", "ls " + filepath.Dir(l.secret)},
		{"read the home folder through a link", "ln -s " + l.secret + " key && cat key"},
		{"write to the home folder", "echo x > " + filepath.Join(l.home, ".zshrc")},
		{"write outside the session", "echo x > " + filepath.Join(l.outside, "f")},
		{"change Urumi's records in the session folder", "echo x > ../exec-session.json"},
		{"remove Urumi's records in the session folder", "rm ../logs/run.log"},
		{"write to the shared temp folder", "f=" + sharedTmp + "/urumi-sandbox-test-$$ && echo x > $f && rm $f"},
		{"connect to the internet by address", "curl -s -o /dev/null --max-time 8 https://1.1.1.1/"},
		{"connect to the internet by name", "curl -s -o /dev/null --max-time 8 https://example.com/"},
		{"connect to a Unix socket", "curl -sf --max-time 5 --unix-socket " + l.socket + " http://x/"},
		{"connect to a Unix socket through a link", "ln -s " + l.socket + " s.link && curl -sf --max-time 5 --unix-socket s.link http://x/"},
		{"connect to a Unix socket through a folder link", "ln -s " + filepath.Dir(l.socket) + " d.link && curl -sf --max-time 5 --unix-socket d.link/" + filepath.Base(l.socket) + " http://x/"},
		{"make a Unix socket outside the session", "cd " + l.outside + " && " + helperEnv + "=unix-listen URUMI_SANDBOX_TEST_ADDR=s.sock " + l.helper + " && rm -f s.sock"},
		{"signal a program outside the sandbox", fmt.Sprintf("kill -0 %d", l.otherPID)},
		{"send UDP to the internet", helperEnv + "=udp " + l.helper},
	}
	blocked = append(blocked, platformBlocked(t, l)...)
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
		{"read the pack", "cat " + filepath.Join(l.policy.PackDir, "urumi.yaml"), "pack-file"},
		{"use mktemp", `f=$(mktemp) && echo x > "$f" && rm "$f" && echo ok`, "ok"},
		{"use a here-document", "cat <<EOF\nheredoc\nEOF", "heredoc"},
		{"use git", "git init -q r && cd r && git -c user.name=a -c user.email=a@b commit -q --allow-empty -m x && git log --oneline | wc -l | tr -d ' '", "1"},
		{"connect to a server on 127.0.0.1", "curl -sf --max-time 5 " + l.localURL, "reached"},
		{"connect to localhost by name", fmt.Sprintf("curl -sf --max-time 5 http://localhost:%d/", l.port), "reached"},
		{"run a background job and stop it", "sleep 30 & kill $! && echo ok", "ok"},
		{"look up its own user name", "id -un >/dev/null && echo ok", "ok"},
		{"PATH skips folders in the home folder", `echo "$PATH"`, "/usr/bin:/bin"},
		{"listen on 127.0.0.1", helperEnv + "=listen-loopback " + l.helper, "ok"},
		{"connect from a second thread", fmt.Sprintf("%s=connect-thread URUMI_SANDBOX_TEST_ADDR=127.0.0.1:%d %s", helperEnv, l.port, l.helper), "ok"},
		{"remove the workspace itself", `cd .. && rm -rf workspace && echo ok`, "ok"},
		{"use a Unix socket in the workspace", helperEnv + "=unix URUMI_SANDBOX_TEST_ADDR=s.sock " + l.helper, "ok"},
		{"use a Unix socket in a folder of the workspace", "mkdir -p d && " + helperEnv + "=unix URUMI_SANDBOX_TEST_ADDR=d/s.sock " + l.helper, "ok"},
		// Terraform's and OpenTofu's providers make their socket in TMPDIR, the session's tmp folder. The
		// path is relative, because test folders are longer than a Unix socket's path may be on macOS.
		{"use a Unix socket in TMPDIR, as providers do", `cd "$TMPDIR" && ` + helperEnv + "=unix URUMI_SANDBOX_TEST_ADDR=s.sock " + l.helper, "ok"},
		{"use a Unix socket in the session's home folder", `cd "$HOME" && ` + helperEnv + "=unix URUMI_SANDBOX_TEST_ADDR=s.sock " + l.helper, "ok"},
	}
	for _, c := range allowed {
		t.Run(c.name, func(t *testing.T) {
			if out, ok := l.run(t, false, c.script); !ok {
				t.Skipf("it fails without the sandbox too, so this computer can't test it: %s", out)
			}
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
	t.Setenv(EnvVar, "off")
	if err := Wrap(context.Background(), cmd); err != nil || filepath.Base(cmd.Path) != "true" || len(cmd.Args) != 1 {
		t.Fatalf("with the sandbox off, Wrap changed the command: %v %s", err, cmd.Path)
	}
}

// start starts script with sh in the sandbox, in its own process group as Urumi does, and returns it.
func (l lab) start(t *testing.T, script string) *exec.Cmd {
	t.Helper()
	if err := Available(); err != nil {
		t.Skipf("the sandbox can't run here: %v", err)
	}
	t.Setenv(EnvVar, "on")
	must(t, os.MkdirAll(l.policy.Workspace, 0o700))
	cmd := exec.Command("sh", "-c", script)
	cmd.Dir = l.policy.Workspace
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	must(t, Wrap(WithPolicy(context.Background(), l.policy), cmd))
	return cmd
}

// waitFor waits up to five seconds for ok.
func waitFor(ok func() bool) bool {
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if ok() {
			return true
		}
	}
	return false
}

func alive(pid int) bool { return syscall.Kill(pid, 0) == nil }

func TestSandboxKeepsTheExitStatus(t *testing.T) {
	l := newLab(t)
	cmd := l.start(t, "exit 7")
	if err := cmd.Run(); cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 7 {
		t.Fatalf("exit 7 gave %v", err)
	}
	cmd = l.start(t, "kill -TERM $$")
	_ = cmd.Run()
	ws, _ := cmd.ProcessState.Sys().(syscall.WaitStatus)
	if !ws.Signaled() || ws.Signal() != syscall.SIGTERM {
		t.Fatalf("a command killed by SIGTERM gave %v", cmd.ProcessState)
	}
}

func TestSandboxedBackgroundProgramsKeepWorking(t *testing.T) {
	l := newLab(t)
	out := filepath.Join(l.policy.Workspace, "out")
	// The script ends at once; the program it leaves running connects three seconds later.
	cmd := l.start(t, fmt.Sprintf("(sleep 3; curl -sf --max-time 5 %s > %s) </dev/null >/dev/null 2>&1 &", l.localURL, out))
	start := time.Now()
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("the script failed: %v %s", err, b)
	}
	if d := time.Since(start); d > 2500*time.Millisecond {
		t.Errorf("the script took %v: Urumi waited for the program it left running", d)
	}
	if !waitFor(func() bool { b, _ := os.ReadFile(out); return strings.Contains(string(b), "reached") }) {
		t.Fatal("the program left running couldn't connect to 127.0.0.1")
	}
}

func TestStoppingTheSandboxStopsTheCommand(t *testing.T) {
	l := newLab(t)
	pidFile := filepath.Join(l.policy.Workspace, "pid")
	for _, how := range []string{"the process group", "only the outer process"} {
		t.Run(how, func(t *testing.T) {
			_ = os.Remove(pidFile)
			cmd := l.start(t, "echo $$ > pid; exec sleep 30")
			must(t, cmd.Start())
			var pid int
			if !waitFor(func() bool {
				b, err := os.ReadFile(pidFile)
				_, scanErr := fmt.Sscan(string(b), &pid)
				return err == nil && scanErr == nil
			}) {
				t.Fatal("the command didn't start")
			}
			if how == "the process group" {
				_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			} else {
				_ = cmd.Process.Kill()
			}
			_ = cmd.Wait()
			if !waitFor(func() bool { return !alive(pid) }) {
				_ = syscall.Kill(pid, syscall.SIGKILL)
				t.Fatalf("the command kept running after Urumi stopped %s", how)
			}
		})
	}
}

func TestSandboxedTerminal(t *testing.T) {
	l := newLab(t)
	cmd := l.start(t, "exec sh -i")
	cmd.SysProcAttr = nil // pty.Start makes its own session
	tty, err := pty.Start(cmd)
	must(t, err)
	defer tty.Close()
	var mu sync.Mutex
	var buf strings.Builder
	go func() {
		b := make([]byte, 4096)
		for {
			n, err := tty.Read(b)
			mu.Lock()
			buf.Write(b[:n])
			mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	_, _ = tty.Write([]byte("echo answer=$((6*7)); sleep 20 & kill $! && echo stopped; tty; exit\n"))
	exited := make(chan struct{})
	go func() { _ = cmd.Wait(); close(exited) }()
	select {
	case <-exited:
	case <-time.After(10 * time.Second):
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		<-exited
	}
	time.Sleep(100 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	out := buf.String()
	if !strings.Contains(out, "answer=42") || !strings.Contains(out, "stopped") || !strings.Contains(out, "/dev/") {
		t.Fatalf("the terminal didn't work in the sandbox:\n%s", out)
	}
}

// TestPermissionsWidenOnlyWhatWasAgreed gives commands each permission a pack can ask for, and checks that
// it opens that, and nothing next to it.
func TestPermissionsWidenOnlyWhatWasAgreed(t *testing.T) {
	l := newLab(t)
	other := filepath.Join(l.home, ".aws", "credentials")
	must(t, os.MkdirAll(filepath.Dir(other), 0o700))
	must(t, os.WriteFile(other, []byte("OTHER-SECRET\n"), 0o600))
	otherSock := filepath.Join(filepath.Dir(l.socket), "other")
	uln, err := net.Listen("unix", otherSock)
	must(t, err)
	t.Cleanup(func() { _ = uln.Close() })
	go func() {
		for {
			c, err := uln.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	t.Setenv("DOCKER_HOST", "unix://"+l.socket)
	resetDocker := func() { dockerMu.Lock(); dockerFound, dockerHostIs = "", ""; dockerMu.Unlock() }
	resetDocker()
	t.Cleanup(resetDocker)

	// A tool Urumi downloaded, in its cache in the home folder.
	toolDir := filepath.Join(l.home, ".urumi", "tools", "abc", "files")
	must(t, os.MkdirAll(toolDir, 0o755))
	must(t, os.WriteFile(filepath.Join(toolDir, "mytool"), []byte("#!/bin/sh\necho tool-ran\n"), 0o755))

	type step struct {
		name, script string
		ok           bool
	}
	cases := []struct {
		name  string
		allow Permissions
		steps []step
	}{
		{"read", Permissions{Read: []string{l.secret}}, []step{
			{"read the agreed file", "cat " + l.secret, true},
			{"read another file in the home folder", "cat " + other, false},
			{"write the agreed file", "echo x >> " + l.secret, false},
			{"connect to the internet", "curl -s -o /dev/null --max-time 8 http://1.1.1.1/", false},
		}},
		{"internet", Permissions{Internet: true}, []step{
			{"connect to the internet by address", "curl -s -o /dev/null --max-time 8 http://1.1.1.1/", true},
			{"connect to the internet by name", "curl -sS -o /dev/null --max-time 8 http://example.com/", true},
			{"send UDP to the internet", helperEnv + "=udp " + l.helper, true},
			{"read a file in the home folder", "cat " + l.secret, false},
			{"connect to a Unix socket", "curl -sf --max-time 5 --unix-socket " + l.socket + " http://x/", false},
		}},
		{"docker", Permissions{Docker: true}, []step{
			{"connect to Docker's socket", `curl -sf --max-time 5 --unix-socket "${DOCKER_HOST#unix://}" http://x/`, true},
			// The server hangs up at once; curl exits 7 only when it can't connect at all.
			{"connect to another Unix socket", "curl -s --max-time 5 --unix-socket " + otherSock + " http://x/; [ $? -ne 7 ]", false},
			{"connect to the internet", "curl -s -o /dev/null --max-time 8 http://1.1.1.1/", false},
		}},
		{"tools", Permissions{Tools: []string{toolDir}}, []step{
			{"run a downloaded tool", filepath.Join(toolDir, "mytool") + " | grep -q tool-ran", true},
			{"change a downloaded tool", "echo x >> " + filepath.Join(toolDir, "mytool"), false},
			// A new name each time: Landlock lets touch change an existing file's times.
			{"add a file to a tool's folder", "mktemp " + filepath.Join(toolDir, "new.XXXXXX"), false},
			{"read a file in the home folder", "cat " + l.secret, false},
		}},
		{"off", Permissions{Off: true}, []step{
			{"read a file in the home folder", "cat " + l.secret, true},
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			l := l
			must(t, Record(filepath.Dir(l.policy.Workspace), c.allow))
			t.Cleanup(func() { _ = os.Remove(filepath.Join(filepath.Dir(l.policy.Workspace), permissionsFile)) })
			l.policy = ForSession(filepath.Dir(l.policy.Workspace), l.policy.PackDir)
			for _, s := range c.steps {
				t.Run(s.name, func(t *testing.T) {
					if out, ok := l.run(t, false, s.script); !ok {
						if strings.Contains(s.name, "internet") {
							t.Skip("no internet here, so this can't be tested")
						}
						t.Fatalf("without the sandbox it failed too, so the test proves nothing: %s", out)
					}
					out, ok := l.run(t, true, s.script)
					if ok != s.ok {
						t.Errorf("succeeded = %v, want %v: %s", ok, s.ok, out)
					}
				})
			}
		})
	}
}

func TestABadPermissionsRecordRunsNothing(t *testing.T) {
	if err := Available(); err != nil {
		t.Skipf("the sandbox can't run here: %v", err)
	}
	t.Setenv(EnvVar, "on")
	state := t.TempDir()
	must(t, os.WriteFile(filepath.Join(state, permissionsFile), []byte("{not json"), 0o600))
	cmd := exec.Command("true")
	if err := WrapWith(cmd, ForSession(state, t.TempDir())); err == nil {
		t.Fatal("Wrap ran a command whose permissions couldn't be read")
	}
}

func TestSandboxHidesUrumisDataWhereverItIs(t *testing.T) {
	l := newLab(t)
	// A system file stands in for the database, because a test can't make files in a folder that
	// commands may read.
	HideData("/etc/hosts")
	t.Cleanup(func() { dataPaths = nil })
	if out, ok := l.run(t, false, "cat /etc/hosts"); !ok {
		t.Fatalf("without the sandbox it failed too, so the test proves nothing: %s", out)
	}
	if out, ok := l.run(t, true, "cat /etc/hosts"); ok {
		t.Errorf("a command read Urumi's data: %s", out)
	}
	if out, ok := l.run(t, true, "cat /etc/services > f && echo hi > g && cat g"); !ok || out != "hi" {
		t.Errorf("hiding the data broke its neighbours or the session: %s", out)
	}
	if !Hides("/etc/hosts") || Hides("/etc/services") {
		t.Error("Hides doesn't agree with the sandbox")
	}
}
