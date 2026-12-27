package sandbox

// On Windows the sandbox is Microsoft's MXC process container, an AppContainer that Windows itself
// enforces. Urumi runs it through MXC's executor, wxc-exec.exe, which ships next to urumi.exe.
//
// Wrap runs a command as two processes:
//
//	urumi __urumi-sandbox …    turns the policy and its own environment into an MXC request
//	└─ wxc-exec.exe …          starts the command in a new process container and waits for it
//
// The first process holds wxc-exec in a Job Object, so stopping it stops wxc-exec, and wxc-exec's own
// Job Object then ends everything in the container. When the command exits, MXC ends the programs it
// left running: on Windows a lab's long-running programs must be supervised processes.

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Ranjandas/urumi/internal/winjob"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const argOuter = "__urumi-sandbox"

// WxcExecEnv names a wxc-exec.exe to use instead of the one next to Urumi, for tests and development.
// It must still be the exact file Urumi expects.
const WxcExecEnv = "URUMI_WXC_EXEC"

// maxRequest is how long the encoded MXC request may be. It goes on wxc-exec's command line, which
// Windows limits to 32,767 characters.
const maxRequest = 30000

func init() {
	if len(os.Args) >= 2 && os.Args[1] == argOuter {
		os.Exit(runOuter(os.Args[2:]))
	}
}

var (
	availableOnce sync.Once
	availableErr  error
	wxcPath       string
)

func available() error {
	availableOnce.Do(func() { wxcPath, availableErr = checkAvailable() })
	return availableErr
}

func checkAvailable() (string, error) {
	want, ok := WxcExec[runtime.GOARCH]
	if !ok {
		return "", fmt.Errorf("Urumi can't sandbox commands on Windows on %s yet; it supports amd64 and arm64", runtime.GOARCH)
	}
	if err := checkWindowsVersion(); err != nil {
		return "", err
	}
	path := os.Getenv(WxcExecEnv)
	if path == "" {
		exe, err := os.Executable()
		if err != nil {
			return "", fmt.Errorf("Urumi can't find its own program: %w", err)
		}
		path = filepath.Join(filepath.Dir(exe), WxcExecName)
	}
	sum, err := fileSHA256(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("Microsoft's sandbox program, %s, is missing. It comes with Urumi's Windows download and belongs next to urumi.exe: reinstall Urumi", path)
	}
	if err != nil {
		return "", fmt.Errorf("Urumi can't read %s: %w", path, err)
	}
	if sum != want.SHA256 {
		return "", fmt.Errorf("%s is not the copy of Microsoft's sandbox program (MXC %s) that this Urumi comes with, so Urumi won't run it: reinstall Urumi", path, MXCVersion)
	}
	if err := probe(path); err != nil {
		return "", err
	}
	return path, nil
}

// checkWindowsVersion requires the Windows 11 update that lets sandboxed programs run servers that Urumi
// can reach. MXC's process container itself needs the August 2026 update; this needs September's.
func checkWindowsVersion() error {
	v := windows.RtlGetVersion()
	ubr := uint32(0)
	if k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows NT\CurrentVersion`, registry.QUERY_VALUE); err == nil {
		if n, _, err := k.GetIntegerValue("UBR"); err == nil {
			ubr = uint32(n)
		}
		k.Close()
	}
	build := v.BuildNumber
	ok := false
	switch {
	case build >= 26100 && build < 28000:
		ok = ubr >= 9550
	case build == 28000:
		ok = ubr >= 3086
	case build > 28000:
		ok = true
	}
	if !ok {
		return fmt.Errorf("Urumi's sandbox needs Windows 11 24H2 or later with the September 2026 update (build 26100.9550, 26200.9550 or later), and this computer has Windows %d.%d build %d.%d. Windows Server can't run it", v.MajorVersion, v.MinorVersion, build, ubr)
	}
	return nil
}

// probe asks wxc-exec whether Windows can run its process container here.
func probe(path string) error {
	cmd := exec.Command(path, "--probe")
	cmd.Dir = filepath.Dir(path)
	out, err := runWithTimeout(cmd, 60*time.Second)
	var p struct {
		Error  string `json:"error"`
		Probes struct {
			BaseContainer bool `json:"baseContainerApiPresent"`
			HostLoopback  bool `json:"baseContainerSupportsIngressHostLoopbackAllow"`
		} `json:"probes"`
	}
	if jerr := json.Unmarshal(out, &p); jerr != nil {
		return fmt.Errorf("Microsoft's sandbox program couldn't check this computer (%v): %s", err, strings.TrimSpace(string(out)))
	}
	if !p.Probes.BaseContainer {
		why := p.Error
		if why == "" {
			why = "Windows doesn't offer it"
		}
		return fmt.Errorf("Windows can't run Microsoft's process sandbox on this computer: %s. It needs Windows 11 24H2 or later, and Windows Server can't run it", why)
	}
	if !p.Probes.HostLoopback {
		return errors.New("this version of Windows can't let sandboxed programs reach servers on this computer. Install the latest Windows 11 updates")
	}
	return nil
}

func runWithTimeout(cmd *exec.Cmd, d time.Duration) ([]byte, error) {
	var buf strings.Builder
	cmd.Stdout = &buf
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		return []byte(buf.String()), err
	case <-time.After(d):
		_ = cmd.Process.Kill()
		<-done
		return []byte(buf.String()), fmt.Errorf("it took longer than %v", d)
	}
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// outerPolicy is what the first process needs: the policy and the checked wxc-exec.
type outerPolicy struct {
	resolved
	Wxc string
}

func wrapArgv(r resolved, argv []string) ([]string, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("sandbox: find Urumi's program: %w", err)
	}
	b, err := json.Marshal(outerPolicy{resolved: r, Wxc: wxcPath})
	if err != nil {
		return nil, err
	}
	wrapped := append([]string{exe, argOuter, string(b), "--"}, argv...)
	if isMSYSShell(argv[0]) {
		if err := checkShell(wrapped[:4], argv[0]); err != nil {
			return nil, err
		}
	}
	return wrapped, nil
}

// isMSYSShell reports whether prog is a shell such as Git for Windows' sh, which runs on the MSYS2
// runtime.
func isMSYSShell(prog string) bool {
	name := strings.TrimSuffix(strings.ToLower(filepath.Base(prog)), ".exe")
	return name == "sh" || name == "bash"
}

// checkTerminal refuses Git for Windows' sh as a sandboxed terminal: its MSYS2 runtime reads the console
// with objects that MXC's process container can't create yet, so it answers one line and then stops.
func checkTerminal(prog string) error {
	if isMSYSShell(prog) {
		return fmt.Errorf("a terminal with %s can't run in the Windows sandbox yet: Git for Windows' sh stops reading the terminal after one line there. Scripts, checks and hooks still run in the sandbox. Turn the sandbox off to use this terminal", filepath.Base(prog))
	}
	return nil
}

var (
	shellMu     sync.Mutex
	shellChecks = map[string]error{}
)

const (
	// statusAccessViolation is the exit code of a program that crashed on a bad memory access.
	statusAccessViolation = 0xc0000005
	// shellCheckTries is how often checkShell starts sh before it gives up on one that crashes.
	shellCheckTries = 3
)

// checkShell makes sure sh can run in the sandbox, once for each sh. The MSYS2 runtime in Git for
// Windows before 2.98 can't start in a process container, and its error is hard to read.
//
// Runtimes from before https://github.com/git-for-windows/msys2-runtime/pull/155 also crash in about 1
// of 100 starts there, so a crash is tried again and never remembered: it says nothing about the next start.
func checkShell(outer []string, sh string) error {
	shellMu.Lock()
	defer shellMu.Unlock()
	if err, ok := shellChecks[sh]; ok {
		return err
	}
	for range shellCheckTries {
		msg, runErr := runShellCheck(outer, sh)
		if crashed(runErr) {
			continue
		}
		var err error
		if runErr != nil {
			if strings.Contains(msg, "BaseNamedObjects") || strings.Contains(msg, "0xC0000142") || strings.Contains(msg, "STATUS_DLL_INIT_FAILED") {
				err = fmt.Errorf("%s can't run in the sandbox: Git for Windows needs version 2.98 or later for that. Update Git for Windows", sh)
			} else {
				err = fmt.Errorf("%s can't run in the sandbox (%v): %s", sh, runErr, msg)
			}
		}
		shellChecks[sh] = err
		return err
	}
	return fmt.Errorf("%s crashed %d times in a row when it started in the sandbox. Try again, and update Git for Windows if it keeps happening", sh, shellCheckTries)
}

// runShellCheck runs a small script with sh in the sandbox and returns what it printed. Tests replace it.
var runShellCheck = func(outer []string, sh string) (string, error) {
	args := append(append([]string{}, outer[1:]...), sh, "-c", "(exit 0) | cat")
	cmd := exec.Command(outer[0], args...)
	cmd.Dir = filepath.Dir(sh)
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// crashed reports whether err is from a program that ended with an access violation.
func crashed(err error) bool {
	var exit *exec.ExitError
	return errors.As(err, &exit) && uint32(exit.ExitCode()) == statusAccessViolation
}

// hiddenRoots are the folders commands can't read: the person's files and everyone else's, the shared
// program data, the recycle bin and similar system folders, old Windows installations, and other disks.
func hiddenRoots(r resolved) []string {
	roots := append([]string{r.RealHome}, r.Hidden...)
	sys := systemDrive()
	for _, name := range hiddenTopFolders {
		roots = append(roots, filepath.Join(sys, name))
	}
	return append(roots, otherDrives(sys)...)
}

// hiddenTopFolders are the folders in the system drive's root that commands can't read.
var hiddenTopFolders = []string{
	"Users", "ProgramData", "Documents and Settings", "$Recycle.Bin", "System Volume Information",
	"Recovery", "Config.Msi", "Windows.old", "$Windows.~BT", "$Windows.~WS", "$WinREAgent", "$SysReset",
	"MSOCache", "PerfLogs",
}

func systemDrive() string {
	d := os.Getenv("SystemDrive")
	if d == "" {
		d = "C:"
	}
	return d + `\`
}

func otherDrives(sys string) []string {
	mask, err := windows.GetLogicalDrives()
	if err != nil {
		return nil
	}
	var out []string
	for i := 0; i < 26; i++ {
		if mask&(1<<i) == 0 {
			continue
		}
		root := string(rune('A'+i)) + `:\`
		if !strings.EqualFold(root, sys) {
			out = append(out, root)
		}
	}
	return out
}

// readRoots are the folders commands may read besides the session and the pack: every folder in the
// system drive's root that isn't hidden, such as Windows, Program Files and tool folders. A volume
// root itself can't be granted, and links are skipped because they can lead into hidden folders.
func readRoots(r resolved) []string {
	return readRootsIn(systemDrive(), hiddenRoots(r), true)
}

// readRootsIn returns the folders in dir that aren't hidden. A folder that holds a hidden one is opened
// up, and its other folders and files are listed instead.
func readRootsIn(dir string, hidden []string, top bool) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		path := filepath.Join(dir, e.Name())
		info, err := os.Lstat(path)
		if err != nil || (top && !info.IsDir()) {
			continue
		}
		if a, ok := info.Sys().(*syscall.Win32FileAttributeData); ok && a.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
			continue
		}
		if within(path, hidden) {
			continue
		}
		if info.IsDir() && holdsHidden(path, hidden) {
			out = append(out, readRootsIn(path, hidden, false)...)
			continue
		}
		out = append(out, path)
	}
	return out
}

func stageFail(code int, format string, a ...any) int {
	fmt.Fprintf(os.Stderr, "urumi sandbox: "+format+"\n", a...)
	return code
}

// mxcRequest is the part of MXC's request format (version 1.0.0) that Urumi uses.
type mxcRequest struct {
	Version     string `json:"version"`
	Containment string `json:"containment"`
	Lifecycle   struct {
		DestroyOnExit bool `json:"destroyOnExit"`
	} `json:"lifecycle"`
	Process struct {
		CommandLine string   `json:"commandLine"`
		Cwd         string   `json:"cwd,omitempty"`
		Env         []string `json:"env"`
		Timeout     int      `json:"timeout"`
	} `json:"process"`
	Filesystem struct {
		ReadWrite []string `json:"readwritePaths"`
		ReadOnly  []string `json:"readonlyPaths"`
	} `json:"filesystem"`
	Network struct {
		Egress struct {
			Default string `json:"default"`
		} `json:"egress"`
		Ingress struct {
			Default      string `json:"default"`
			HostLoopback string `json:"hostLoopback"`
		} `json:"ingress"`
	} `json:"network"`
	UI struct {
		Disable   bool   `json:"disable"`
		Clipboard string `json:"clipboard"`
		Injection bool   `json:"injection"`
	} `json:"ui"`
}

// request builds the MXC request that runs argv in the sandbox. Commands may write the session's
// folders, read the pack, the readable system folders and the paths the person agreed to, and connect
// only to this computer unless the person agreed to the internet. They may use Windows' UI layer, which many programs need to start, but not the clipboard or other programs'
// windows and input.
func request(p outerPolicy, argv, env []string, cwd string) mxcRequest {
	var q mxcRequest
	q.Version = "1.0.0"
	q.Containment = "processcontainer"
	q.Lifecycle.DestroyOnExit = true
	q.Process.CommandLine = commandLine(argv)
	q.Process.Cwd = cwd
	q.Process.Env = env
	q.Filesystem.ReadWrite = p.writable()
	q.Filesystem.ReadOnly = append(append([]string{p.PackDir}, readRoots(p.resolved)...), p.Read...)
	q.Network.Egress.Default = "deny"
	if p.Allow.Internet {
		q.Network.Egress.Default = "allow"
	}
	q.Network.Ingress.Default = "deny"
	q.Network.Ingress.HostLoopback = "allow"
	q.UI.Disable = false
	q.UI.Clipboard = "none"
	return q
}

// commandLine quotes argv the way Windows programs split their command line.
func commandLine(argv []string) string {
	quoted := make([]string, len(argv))
	for i, a := range argv {
		quoted[i] = syscall.EscapeArg(a)
	}
	return strings.Join(quoted, " ")
}

// splitArgs splits the first process's arguments into the policy and the command.
func splitArgs(args []string) (outerPolicy, []string, error) {
	var p outerPolicy
	if len(args) < 3 || args[1] != "--" {
		return p, nil, errors.New("bad sandbox arguments")
	}
	if err := json.Unmarshal([]byte(args[0]), &p); err != nil {
		return p, nil, fmt.Errorf("bad sandbox policy: %w", err)
	}
	if p.Wxc == "" {
		return p, nil, errors.New("bad sandbox policy: no wxc-exec")
	}
	return p, args[2:], nil
}

// runOuter starts the command in an MXC process container and exits with its status.
func runOuter(args []string) int {
	p, argv, err := splitArgs(args)
	if err != nil {
		return stageFail(125, "%v", err)
	}
	if !filepath.IsAbs(argv[0]) {
		prog, err := exec.LookPath(argv[0])
		if err != nil {
			return stageFail(127, "%v", err)
		}
		argv[0] = prog
	}
	cwd, err := os.Getwd()
	if err != nil {
		cwd = p.Workspace
	}
	// A short 8.3 name, such as RUNNER~1, can't be expanded in the container, because that needs a
	// look at folders it can't list. Pass the long name.
	cwd = longPath(cwd)
	env := os.Environ()
	if os.Getenv("SYSTEMROOT") == "" {
		if dir, err := windows.GetSystemWindowsDirectory(); err == nil {
			env = append(env, "SYSTEMROOT="+dir)
		}
	}
	b, err := json.Marshal(request(p, argv, env, cwd))
	if err != nil {
		return stageFail(125, "%v", err)
	}
	encoded := base64.StdEncoding.EncodeToString(b)
	if len(encoded) > maxRequest {
		return stageFail(125, "the command and its environment are too long to start in the sandbox (%d characters encoded, at most %d)", len(encoded), maxRequest)
	}

	// The command decides what Ctrl+C means; this process only waits.
	sigs := make(chan os.Signal, 4)
	signal.Notify(sigs, os.Interrupt)
	go func() {
		for range sigs {
		}
	}()

	cmd := exec.Command(p.Wxc, "--config-base64", encoded)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_SUSPENDED}
	if err := cmd.Start(); err != nil {
		return stageFail(125, "start the sandbox: %v", err)
	}
	// The job ends wxc-exec, and so the container, if this process is stopped.
	job, err := winjob.Adopt(cmd.Process.Pid)
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return stageFail(125, "start the sandbox: %v", err)
	}
	defer windows.CloseHandle(job)
	_ = cmd.Wait()
	if cmd.ProcessState == nil {
		return 125
	}
	return cmd.ProcessState.ExitCode()
}

// longPath returns path with its short 8.3 names expanded, or path if that fails.
func longPath(path string) string {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return path
	}
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n, err := windows.GetLongPathName(p, &buf[0], uint32(len(buf)))
	if err != nil || n == 0 || int(n) > len(buf) {
		return path
	}
	return windows.UTF16ToString(buf[:n])
}

// dropEnv reports whether a variable must not reach sandboxed commands because it points into the
// person's profile. platformEnv points the same variables at the session's folders.
//
// LOCALAPPDATA, TEMP and TMP are left to MXC: it gives each container its own folder under the
// person's LOCALAPPDATA, with a temp folder inside, and points these variables at them.
func dropEnv(k string) bool {
	switch k {
	case "USERPROFILE", "APPDATA", "SHELLOPTS", "MSYS", "HOMEDRIVE", "HOMEPATH", "HOMESHARE",
		"ONEDRIVE", "ONEDRIVECONSUMER", "ONEDRIVECOMMERCIAL":
		return true
	}
	return false
}

// SHELLOPTS=physical makes bash, such as Git for Windows' sh, start with "set -o physical", so cd works
// like cd -P. A plain cd checks every folder from the drive's root down, and the sandbox can't look at
// the root or at the folders above the session, so it fails with "Not a directory". Granting the root
// would expose every folder on the drive.
//
// MSYS=disable_pcon stops the MSYS2 runtime from setting up its own pseudoconsole in a terminal, which
// uses named pipes a process container can't open: without it, a program started from a sandboxed
// terminal hangs.
func platformEnv(r resolved) []string {
	msys := "disable_pcon"
	if v := os.Getenv("MSYS"); v != "" {
		msys = v + " " + msys
	}
	env := []string{
		"USERPROFILE=" + r.Home,
		"APPDATA=" + filepath.Join(r.Home, "AppData", "Roaming"),
		"SHELLOPTS=physical",
		"MSYS=" + msys,
	}
	if os.Getenv("LOCALAPPDATA") == "" {
		if dir, err := windows.KnownFolderPath(windows.FOLDERID_LocalAppData, 0); err == nil {
			env = append(env, "LOCALAPPDATA="+dir)
		}
	}
	return env
}

// errNoDocker is why Docker can't be given to commands here: Docker on Windows is a named pipe, which
// the container can't be given yet.
var errNoDocker = errors.New("this scenario needs Docker, and Urumi's sandbox can't give commands Docker on Windows yet")

func dockerUnsupported() error { return errNoDocker }

// prepareDocker refuses, for the reason dockerUnsupported gives.
func prepareDocker(*resolved) error {
	return errNoDocker
}
