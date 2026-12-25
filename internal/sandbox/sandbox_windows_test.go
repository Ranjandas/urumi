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
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Ranjandas/urumi/internal/terminal"
	"golang.org/x/sys/windows"
)

// helperEnv makes the test binary act as a small program, for things a shell can't do. newLab copies
// the binary into the pack, where sandboxed commands can run it.
const helperEnv = "URUMI_SANDBOX_TEST_HELPER"

// requiredEnv makes the tests fail, instead of skip, when the sandbox can't run. CI sets it on the
// Windows runner that can run MXC.
const requiredEnv = "URUMI_SANDBOX_REQUIRED"

func TestMain(m *testing.M) {
	if mode := os.Getenv(helperEnv); mode != "" {
		os.Exit(helper(mode))
	}
	os.Exit(m.Run())
}

func helper(mode string) int {
	var err error
	switch {
	case mode == "listen-loopback":
		var ln net.Listener
		if ln, err = net.Listen("tcp", "127.0.0.1:0"); err == nil {
			ln.Close()
		}
	case mode == "udp":
		// Asks 1.1.1.1 for example.com's address and waits for the answer: a UDP send alone succeeds
		// even when the packet is dropped.
		var c net.Conn
		if c, err = net.DialTimeout("udp", "1.1.1.1:53", 5*time.Second); err == nil {
			defer c.Close()
			q := []byte{0x12, 0x34, 1, 0, 0, 1, 0, 0, 0, 0, 0, 0, 7, 'e', 'x', 'a', 'm', 'p', 'l', 'e', 3, 'c', 'o', 'm', 0, 0, 1, 0, 1}
			if _, err = c.Write(q); err == nil {
				_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
				_, err = c.Read(make([]byte, 512))
			}
		}
	case strings.HasPrefix(mode, "serve="):
		// Serves on 127.0.0.1 and writes the port to the file, for Urumi to connect to.
		var ln net.Listener
		if ln, err = net.Listen("tcp", "127.0.0.1:0"); err == nil {
			port := strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)
			if err = os.WriteFile(strings.TrimPrefix(mode, "serve="), []byte(port), 0o600); err == nil {
				err = http.Serve(ln, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "inside") }))
			}
		}
	case strings.HasPrefix(mode, "sleep="):
		// Writes its Windows process ID to the file, then sleeps.
		if err = os.WriteFile(strings.TrimPrefix(mode, "sleep="), []byte(strconv.Itoa(os.Getpid())), 0o600); err == nil {
			time.Sleep(60 * time.Second)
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

// lab is a session, a secret in the person's profile, and things outside the sandbox that a pack could
// try to reach.
type lab struct {
	policy   Policy
	secret   string // a file in the person's profile
	outside  string // a folder in the profile, outside the session and pack
	readable string // a folder in the system drive's root, which commands may read but not write
	localURL string // a server on 127.0.0.1
	port     int
	otherPID int    // a program outside the sandbox
	helper   string // the test binary, in the pack
}

func newLab(t *testing.T) lab {
	t.Helper()
	var l lab
	home, err := os.UserHomeDir()
	must(t, err)
	secretDir, err := os.MkdirTemp(home, "urumi-sandbox-test-")
	must(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(secretDir) })
	l.secret = filepath.Join(secretDir, "id_ed25519")
	must(t, os.WriteFile(l.secret, []byte("SECRET-KEY\n"), 0o600))

	state := t.TempDir()
	pack := t.TempDir()
	must(t, os.WriteFile(filepath.Join(pack, "urumi.yaml"), []byte("pack-file\n"), 0o644))
	l.helper = filepath.Join(pack, "helper.exe")
	copyFile(t, l.helper)
	l.policy = ForSession(state, pack)
	l.outside = t.TempDir()
	l.readable, err = os.MkdirTemp(systemDrive(), "urumi-sandbox-test-")
	must(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(l.readable) })

	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "reached") })}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	l.port = ln.Addr().(*net.TCPAddr).Port
	l.localURL = fmt.Sprintf("http://127.0.0.1:%d/", l.port)

	other := exec.Command("ping", "-n", "120", "127.0.0.1")
	must(t, other.Start())
	t.Cleanup(func() { _ = other.Process.Kill(); _ = other.Wait() })
	l.otherPID = other.Process.Pid
	return l
}

func copyFile(t *testing.T, dst string) {
	t.Helper()
	exe, err := os.Executable()
	must(t, err)
	in, err := os.Open(exe)
	must(t, err)
	defer in.Close()
	out, err := os.Create(dst)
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

func needSandbox(t *testing.T) {
	t.Helper()
	if err := Available(); err != nil {
		if os.Getenv(requiredEnv) != "" {
			t.Fatalf("the sandbox must run here, but %v", err)
		}
		t.Skipf("the sandbox can't run here: %v", err)
	}
}

// slash writes a Windows path the way sh accepts it.
func slash(p string) string { return filepath.ToSlash(p) }

// shScript stops Git for Windows' sh from turning arguments such as /f into paths.
const shPrefix = "export MSYS2_ARG_CONV_EXCL='*'; "

// run runs script with sh in the workspace, in the sandbox or not, and returns its output and whether it
// succeeded.
func (l lab) run(t *testing.T, sandboxed bool, script string) (string, bool) {
	t.Helper()
	if sandboxed {
		needSandbox(t)
		t.Setenv(EnvVar, "on")
	} else {
		t.Setenv(EnvVar, "off")
	}
	must(t, os.RemoveAll(l.policy.Workspace))
	must(t, os.MkdirAll(l.policy.Workspace, 0o700))
	state := filepath.Dir(l.policy.Workspace)
	must(t, os.MkdirAll(filepath.Join(state, "logs"), 0o700))
	must(t, os.WriteFile(filepath.Join(state, "logs", "run.log"), []byte("log\n"), 0o600))
	must(t, os.WriteFile(filepath.Join(state, "exec-session.json"), []byte("{}\n"), 0o600))
	cmd := exec.Command("sh", "-c", shPrefix+script)
	cmd.Dir = l.policy.Workspace
	must(t, Wrap(WithPolicy(context.Background(), l.policy), cmd))
	out, err := cmd.CombinedOutput()
	if err != nil {
		// Say how it failed, so a failure with no output can still be told apart.
		return strings.TrimSpace(string(out) + "\n(" + err.Error() + ")"), false
	}
	return strings.TrimSpace(string(out)), true
}

func TestSandboxIsAvailableHere(t *testing.T) {
	if err := Available(); err != nil {
		if os.Getenv(requiredEnv) != "" {
			t.Fatalf("the sandbox must run here, but %v", err)
		}
		t.Skipf("the sandbox can't run here: %v", err)
	}
}

func TestSandboxBlocksWhatAPackShouldNotReach(t *testing.T) {
	l := newLab(t)
	home, _ := os.UserHomeDir()
	blocked := []struct{ name, script string }{
		{"read a file in the profile", "cat " + slash(l.secret)},
		{"list the profile", "ls " + slash(home)},
		{"write to the profile", "f=" + slash(filepath.Dir(l.secret)) + "/x && echo x > $f"},
		{"write outside the session", "echo x > " + slash(filepath.Join(l.outside, "f"))},
		{"write to a readable folder", "echo x > " + slash(filepath.Join(l.readable, "f"))},
		{"change Urumi's records in the session folder", "echo x > ../exec-session.json"},
		{"remove Urumi's records in the session folder", "rm ../logs/run.log"},
		{"connect to the internet by address", "curl -s -o /dev/null --max-time 8 http://1.1.1.1/"},
		{"connect to the internet by name", "curl -s -o /dev/null --max-time 8 http://example.com/"},
		{"send UDP to the internet", helperEnv + "=udp " + slash(l.helper)},
		{"see a program outside the sandbox", fmt.Sprintf(`tasklist /FI "PID eq %d" | grep -q %d`, l.otherPID, l.otherPID)},
		{"change the registry", `reg add 'HKCU\Software\UrumiSandboxTest' /f && reg delete 'HKCU\Software\UrumiSandboxTest' /f`},
	}
	for _, c := range blocked {
		t.Run(c.name, func(t *testing.T) {
			if out, ok := l.run(t, false, c.script); !ok {
				if strings.Contains(c.name, "internet") || strings.Contains(c.name, "UDP") {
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
		{"USERPROFILE is the session home", `echo "$USERPROFILE"`, "home"},
		{"read the pack", "cat " + slash(filepath.Join(l.policy.PackDir, "urumi.yaml")), "pack-file"},
		{"read a readable folder", "ls " + slash(systemDrive()+"Windows") + " | grep -i -m1 system32", "ystem32"},
		{"use mktemp", `f=$(mktemp) && echo x > "$f" && rm "$f" && echo ok`, "ok"},
		{"use a here-document", "cat <<EOF\nheredoc\nEOF", "heredoc"},
		{"use pipes and subshells", `(echo sub) | tr a-z A-Z`, "SUB"},
		{"use git", "git init -q r && cd r && git -c user.name=a -c user.email=a@b commit -q --allow-empty -m x && git log --oneline | wc -l | tr -d ' '", "1"},
		{"connect to a server on 127.0.0.1", "curl -sf --max-time 5 " + l.localURL, "reached"},
		{"connect to localhost by name", fmt.Sprintf("curl -sf --max-time 5 http://localhost:%d/", l.port), "reached"},
		{"run a background job and stop it", "sleep 30 & kill $! && echo ok", "ok"},
		{"listen on 127.0.0.1", helperEnv + "=listen-loopback " + slash(l.helper), "ok"},
		{"cd up and down", `mkdir -p d && cd d && cd .. && cd ./d/../d && echo ok`, "ok"},
		{"cd into the pack", "cd " + slash(l.policy.PackDir) + " && cat urumi.yaml", "pack-file"},
		{"empty the workspace", `mkdir -p d/e && touch d/e/f x && rm -rf ./* && ls -A | wc -l | tr -d ' '`, "0"},
	}
	for _, c := range allowed {
		t.Run(c.name, func(t *testing.T) {
			if out, ok := l.run(t, false, c.script); !ok {
				t.Skipf("it fails without the sandbox too, so this computer can't test it: %s", out)
			}
			out, ok := l.run(t, true, c.script)
			if !ok || !strings.Contains(out, c.want) {
				t.Errorf("the sandbox broke it: ok=%v output=%q, want %q", ok, out, c.want)
				if dbg, _ := l.run(t, true, "set -x; pwd -W; ls -la; "+c.script); dbg != "" {
					t.Logf("again with set -x:\n%s", dbg)
				}
			}
		})
	}
}

func TestPathSkipsHiddenFolders(t *testing.T) {
	home, err := os.UserHomeDir()
	must(t, err)
	r := resolved{RealHome: home}
	in := strings.Join([]string{filepath.Join(home, "bin"), systemDrive() + "Windows", filepath.Join(systemDrive(), "ProgramData", "x")}, ";")
	if got, want := visiblePath(r, in), systemDrive()+"Windows"; got != want {
		t.Fatalf("visiblePath = %q, want %q", got, want)
	}
}

func TestReadRootsSkipHiddenFolders(t *testing.T) {
	home, err := os.UserHomeDir()
	must(t, err)
	roots := readRoots(resolved{RealHome: home})
	if len(roots) == 0 {
		t.Fatal("no readable folders")
	}
	for _, dir := range roots {
		for _, name := range hiddenTopFolders {
			if strings.EqualFold(filepath.Base(dir), name) {
				t.Errorf("%s is readable", dir)
			}
		}
	}
}

func TestEnvironmentPointsAtTheSession(t *testing.T) {
	r := resolved{Policy: Policy{Workspace: `C:\s\workspace`, Home: `C:\s\home`, Tmp: `C:\s\tmp`, PackDir: `C:\p`}, RealHome: `C:\Users\me`}
	env := sandboxEnv(r, []string{`Path=C:\Windows`, `USERPROFILE=C:\Users\me`, `LOCALAPPDATA=C:\Users\me\AppData\Local`, `APPDATA=C:\Users\me\AppData\Roaming`, `ComSpec=C:\Windows\system32\cmd.exe`})
	got := map[string]string{}
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		if _, dup := got[strings.ToUpper(k)]; dup {
			t.Errorf("%s is set twice", k)
		}
		got[strings.ToUpper(k)] = v
	}
	for k, want := range map[string]string{"PATH": `C:\Windows`, "USERPROFILE": r.Home, "HOME": r.Home, "TMPDIR": r.Tmp, "LOCALAPPDATA": `C:\Users\me\AppData\Local`, "APPDATA": `C:\s\home\AppData\Roaming`, "COMSPEC": `C:\Windows\system32\cmd.exe`} {
		if got[k] != want {
			t.Errorf("%s = %q, want %q", k, got[k], want)
		}
	}
}

func TestCommandLineQuoting(t *testing.T) {
	got := commandLine([]string{`C:\Program Files\Git\bin\sh.exe`, "-c", `echo "a b" \x`})
	want := `"C:\Program Files\Git\bin\sh.exe" -c "echo \"a b\" \x"`
	if got != want {
		t.Fatalf("commandLine = %s, want %s", got, want)
	}
}

// exitWith returns the error of a real program that exits with code.
func exitWith(t *testing.T, code uint32) error {
	t.Helper()
	err := exec.Command("cmd.exe", "/c", fmt.Sprintf("exit %d", int32(code))).Run()
	if err == nil {
		t.Fatalf("exit %#x gave no error", code)
	}
	return err
}

func TestShellCheckRetriesACrash(t *testing.T) {
	crash, broken := exitWith(t, statusAccessViolation), exitWith(t, 1)
	for _, c := range []struct {
		name    string
		results []error // of each start of sh; the last one repeats
		starts  int     // after two checks
		first   bool    // the first check passes
		second  bool    // the second check passes
	}{
		{"one crash, then it runs", []error{crash, nil}, 2, true, true},
		{"crashes until the next check", []error{crash, crash, crash, nil}, 4, false, true},
		{"another failure is remembered", []error{broken, nil}, 1, false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			run, checks := runShellCheck, shellChecks
			t.Cleanup(func() { runShellCheck, shellChecks = run, checks })
			shellChecks = map[string]error{}
			starts := 0
			runShellCheck = func([]string, string) (string, error) {
				err := c.results[min(starts, len(c.results)-1)]
				starts++
				return "", err
			}
			if err := checkShell(nil, "sh"); (err == nil) != c.first {
				t.Errorf("first check: %v", err)
			}
			if err := checkShell(nil, "sh"); (err == nil) != c.second {
				t.Errorf("second check: %v", err)
			}
			if starts != c.starts {
				t.Errorf("sh started %d times, want %d", starts, c.starts)
			}
		})
	}
}

// start returns script as a sandboxed sh command.
func (l lab) start(t *testing.T, script string) *exec.Cmd {
	t.Helper()
	needSandbox(t)
	t.Setenv(EnvVar, "on")
	must(t, os.MkdirAll(l.policy.Workspace, 0o700))
	cmd := exec.Command("sh", "-c", shPrefix+script)
	cmd.Dir = l.policy.Workspace
	must(t, Wrap(WithPolicy(context.Background(), l.policy), cmd))
	return cmd
}

func waitFor(d time.Duration, ok func() bool) bool {
	for deadline := time.Now().Add(d); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if ok() {
			return true
		}
	}
	return false
}

func alive(pid int) bool {
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	ev, _ := windows.WaitForSingleObject(h, 0)
	return ev == uint32(windows.WAIT_TIMEOUT)
}

// readPID waits for a helper to write its process ID to file.
func readPID(t *testing.T, file string) int {
	t.Helper()
	var pid int
	if !waitFor(15*time.Second, func() bool {
		b, err := os.ReadFile(file)
		return err == nil && func() bool { _, err := fmt.Sscan(string(b), &pid); return err == nil }()
	}) {
		t.Fatal("the helper didn't start")
	}
	return pid
}

func TestSandboxKeepsTheExitStatus(t *testing.T) {
	l := newLab(t)
	cmd := l.start(t, "exit 7")
	if err := cmd.Run(); cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 7 {
		t.Fatalf("exit 7 gave %v", err)
	}
}

func TestStoppingTheSandboxStopsTheCommand(t *testing.T) {
	l := newLab(t)
	pidFile := filepath.Join(l.policy.Workspace, "pid")
	_ = os.Remove(pidFile)
	cmd := l.start(t, helperEnv+"=sleep="+slash(pidFile)+" "+slash(l.helper))
	must(t, cmd.Start())
	pid := readPID(t, pidFile)
	_ = cmd.Process.Kill() // only Urumi's first process, the hardest case
	_ = cmd.Wait()
	if !waitFor(10*time.Second, func() bool { return !alive(pid) }) {
		t.Fatal("the command kept running after Urumi stopped the sandbox")
	}
}

// On Windows, MXC ends what a command leaves running when the command exits.
func TestProgramsLeftRunningEndWithTheCommand(t *testing.T) {
	l := newLab(t)
	pidFile := filepath.Join(l.policy.Workspace, "pid")
	_ = os.Remove(pidFile)
	cmd := l.start(t, fmt.Sprintf("%s=sleep=%s %s </dev/null >/dev/null 2>&1 & while [ ! -s %s ]; do sleep 0.1; done", helperEnv, slash(pidFile), slash(l.helper), slash(pidFile)))
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("the script failed: %v %s", err, b)
	}
	pid := readPID(t, pidFile)
	if !waitFor(10*time.Second, func() bool { return !alive(pid) }) {
		t.Fatal("a program the command left running is still running")
	}
}

func TestUrumiCanReachAServerInTheSandbox(t *testing.T) {
	l := newLab(t)
	portFile := filepath.Join(l.policy.Workspace, "port")
	_ = os.Remove(portFile)
	cmd := l.start(t, helperEnv+"=serve="+slash(portFile)+" "+slash(l.helper))
	must(t, cmd.Start())
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	var port string
	if !waitFor(15*time.Second, func() bool { b, err := os.ReadFile(portFile); port = string(b); return err == nil && port != "" }) {
		t.Fatal("the server didn't start")
	}
	c := http.Client{Timeout: 5 * time.Second}
	resp, err := c.Get("http://127.0.0.1:" + port + "/")
	if err != nil {
		t.Fatalf("Urumi couldn't reach a server on 127.0.0.1 in the sandbox: %v", err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(b) != "inside" {
		t.Fatalf("got %q", b)
	}
}

// term runs an interactive sh in the sandbox in a pseudoconsole, as the lab terminal does.
type term struct {
	s    interface{ Write([]byte) (int, error) }
	mu   sync.Mutex
	buf  strings.Builder
	done chan struct{}
	sent int // prompts answered
}

func (l lab) terminal(t *testing.T) *term {
	t.Helper()
	needSandbox(t)
	t.Setenv(EnvVar, "on")
	must(t, os.MkdirAll(l.policy.Workspace, 0o700))
	cmd := exec.Command("sh") // as the lab terminal runs it
	cmd.Dir = l.policy.Workspace
	must(t, Wrap(WithPolicy(context.Background(), l.policy), cmd))
	s, err := terminal.Start(context.Background(), cmd, 24, 80)
	must(t, err)
	tm := &term{s: s, done: make(chan struct{})}
	go func() {
		b := make([]byte, 4096)
		for {
			n, err := s.Read(b)
			tm.mu.Lock()
			tm.buf.Write(b[:n])
			tm.mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	go func() { _ = s.Wait(); close(tm.done) }()
	t.Cleanup(func() { _ = s.Close() })
	return tm
}

func (tm *term) output() string {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	return tm.buf.String()
}

func (tm *term) waitFor(s string) bool {
	return waitFor(15*time.Second, func() bool { return strings.Contains(tm.output(), s) })
}

// send types line once the shell shows a prompt it hasn't answered yet.
func (tm *term) send(t *testing.T, line string) {
	t.Helper()
	if !waitFor(15*time.Second, func() bool { return strings.Count(tm.output(), "$ ") > tm.sent }) {
		t.Fatalf("no prompt:\n%s", tm.output())
	}
	tm.sent = strings.Count(tm.output(), "$ ")
	_, _ = tm.s.Write([]byte(line + "\r"))
}

// knownTerminalLimit is why an interactive sh can't yet run in a sandboxed terminal: the MSYS2 runtime
// reads the console with objects a process container can't create.
const knownTerminalLimit = "known limit: Git for Windows' sh stops reading a sandboxed terminal after its first line (https://github.com/microsoft/mxc/issues/2015)"

func TestTerminalRefusesShWhileItCantWork(t *testing.T) {
	t.Setenv(EnvVar, "on")
	if err := CheckTerminal(`C:\Program Files\Git\usr\bin\sh.exe`); err == nil {
		t.Fatal("CheckTerminal allowed sh")
	}
	if err := CheckTerminal(`C:\Windows\System32\cmd.exe`); err != nil {
		t.Fatalf("CheckTerminal refused cmd.exe: %v", err)
	}
	t.Setenv(EnvVar, "off")
	if err := CheckTerminal(`C:\Program Files\Git\usr\bin\sh.exe`); err != nil {
		t.Fatalf("with the sandbox off, CheckTerminal refused sh: %v", err)
	}
}

// TestSandboxedTerminal runs sh in a sandboxed terminal directly, past CheckTerminal, to notice when the
// MSYS2 limit is fixed and CheckTerminal can go.
// skipOnKnownLimit runs two commands, the second starting a program, and skips the test if the shell
// doesn't answer both: the known MSYS2 limit, which can stop even the first line.
func (tm *term) skipOnKnownLimit(t *testing.T) {
	t.Helper()
	tm.send(t, "echo answer=$((6*7))")
	if tm.waitFor("answer=42") {
		_, _ = tm.s.Write([]byte("/usr/bin/true && echo second=$((40+2))\r"))
		if tm.waitFor("second=42") {
			return
		}
	}
	t.Skipf("%s:\n%s", knownTerminalLimit, tm.output())
}

func TestSandboxedTerminal(t *testing.T) {
	l := newLab(t)
	tm := l.terminal(t)
	tm.skipOnKnownLimit(t)
	tm.send(t, "cd .. ; cd workspace && sleep 20 & kill $! && echo stopped")
	if !tm.waitFor("stopped") {
		t.Fatalf("the terminal didn't run a background job:\n%s", tm.output())
	}
	tm.send(t, "exit")
	select {
	case <-tm.done:
	case <-time.After(15 * time.Second):
		t.Fatalf("the terminal didn't end after exit:\n%s", tm.output())
	}
}

func TestCtrlCInASandboxedTerminal(t *testing.T) {
	l := newLab(t)
	tm := l.terminal(t)
	tm.skipOnKnownLimit(t)
	tm.send(t, "sleep 30")
	time.Sleep(2 * time.Second)
	_, _ = tm.s.Write([]byte{3})
	time.Sleep(time.Second)
	_, _ = tm.s.Write([]byte("echo still=$((40+2))\r"))
	if !tm.waitFor("still=42") {
		select {
		case <-tm.done:
			t.Fatalf("Ctrl+C ended the whole terminal:\n%s", tm.output())
		default:
		}
		t.Fatalf("the terminal didn't answer after Ctrl+C:\n%s", tm.output())
	}
}

func TestSandboxHidesUrumisDataWhereverItIs(t *testing.T) {
	l := newLab(t)
	db := filepath.Join(l.readable, "data", "urumi.db")
	other := filepath.Join(l.readable, "data", "other.txt")
	must(t, os.MkdirAll(filepath.Join(l.readable, "data", "sessions", "s2"), 0o700))
	must(t, os.WriteFile(db, []byte("DATA\n"), 0o600))
	must(t, os.WriteFile(other, []byte("other\n"), 0o600))
	must(t, os.WriteFile(filepath.Join(l.readable, "data", "sessions", "s2", "f"), []byte("DATA\n"), 0o600))
	HideData(db)
	t.Cleanup(func() { dataPaths = nil })
	roots := readRoots(resolved{Hidden: hiddenData()})
	for _, dir := range roots {
		if within(db, []string{dir}) || within(filepath.Join(l.readable, "data", "sessions"), []string{dir}) {
			t.Errorf("%s is readable, and holds Urumi's data", dir)
		}
	}
	for _, path := range []string{db, filepath.Join(l.readable, "data", "sessions", "s2", "f")} {
		if out, ok := l.run(t, false, "cat "+slash(path)); !ok {
			t.Fatalf("without the sandbox it failed too, so the test proves nothing: %s", out)
		}
		if out, ok := l.run(t, true, "cat "+slash(path)); ok {
			t.Errorf("a command read Urumi's data: %s", out)
		}
	}
	if out, ok := l.run(t, true, "cat "+slash(other)); !ok || out != "other" {
		t.Errorf("hiding the data broke its neighbours: %s", out)
	}
}
