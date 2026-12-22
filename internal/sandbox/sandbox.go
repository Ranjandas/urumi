// Package sandbox runs a pack's commands with limits on what they can reach on the computer.
//
// Every command a pack runs on the computer goes through Wrap: lab scripts, hooks, checks, terminals and
// background programs. Wrap changes the command so that the operating system enforces the limits, and
// everything the command starts inherits them.
//
// By default a sandboxed command can:
//   - write only to the session's workspace, home and tmp folders;
//   - read those, the pack, and the system's programs and libraries, but not the person's home folder,
//     other users' folders, other disks, or the shared and per-user temporary folders;
//   - connect only to this computer, and not to Unix sockets such as Docker's or the SSH agent;
//   - signal and inspect only the programs in its own sandbox.
//
// The sandbox is on unless URUMI_SANDBOX=off. When it is on, Wrap never runs a command without it: if the
// system can't sandbox, or the command has no policy, Wrap returns an error and the command doesn't run.
package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/Ranjandas/urumi/pkg/schema"
)

// EnvVar turns the sandbox off when it is "off". The sandbox is on otherwise.
const EnvVar = "URUMI_SANDBOX"

// Enabled reports whether pack commands must run in the sandbox. Only URUMI_SANDBOX=off turns it off.
func Enabled() bool {
	return !strings.EqualFold(strings.TrimSpace(os.Getenv(EnvVar)), "off")
}

// Available returns nil if this computer can sandbox commands, or an error that says why not.
func Available() error {
	if forcedUnavailable != nil {
		return forcedUnavailable
	}
	return available()
}

// forcedUnavailable, when set, is what Available returns. Only tests set it.
var forcedUnavailable error

// PretendUnavailableForTest makes Available fail with err until the returned function is called, so that
// tests can check what happens on a computer that can't run the sandbox. It only makes Urumi stricter.
func PretendUnavailableForTest(err error) (restore func()) {
	prev := forcedUnavailable
	forcedUnavailable = err
	return func() { forcedUnavailable = prev }
}

// State says whether pack commands on this computer run in the sandbox.
type State string

const (
	// StateOn means pack commands run in the sandbox.
	StateOn State = "on"
	// StateOff means URUMI_SANDBOX=off turned the sandbox off: pack commands run with the person's full access.
	StateOff State = "off"
	// StateUnavailable means the sandbox is on but this computer can't run it, so scenarios that run commands
	// on the computer won't start.
	StateUnavailable State = "unavailable"
)

// Status is the sandbox's state on this computer, and why it isn't on.
type Status struct {
	State State `json:"state"`
	// Reason says why the sandbox can't run here. It is empty unless State is StateUnavailable.
	Reason string `json:"reason,omitempty"`
}

// CurrentStatus reports whether pack commands on this computer run in the sandbox.
func CurrentStatus() Status {
	if !Enabled() {
		return Status{State: StateOff}
	}
	if err := Available(); err != nil {
		return Status{State: StateUnavailable, Reason: err.Error()}
	}
	return Status{State: StateOn}
}

// CheckStart returns nil if scenarios whose commands run in the sandbox can start on this computer. If the
// sandbox is on but can't run here, it says why, and how to run them without it.
func CheckStart() error {
	st := CurrentStatus()
	if st.State != StateUnavailable {
		return nil
	}
	return fmt.Errorf("Urumi's sandbox can't run on this computer: %s. Scenarios that run commands on your computer won't start. "+
		"To run them without the sandbox, at your own risk, start Urumi with %s=off", strings.TrimSuffix(st.Reason, "."), EnvVar)
}

// Warning is a loud notice for the terminal when the sandbox is off or can't run here, or "" when it's on.
func Warning() string {
	switch st := CurrentStatus(); st.State {
	case StateOff:
		return "WARNING: Urumi's sandbox is off (" + EnvVar + "=off). Scenarios' commands can read and change any of your files and use the internet."
	case StateUnavailable:
		return "WARNING: " + CheckStart().Error() + "."
	}
	return ""
}

// CheckProgram returns an error if commands under p can't run prog, because it is in a folder the
// sandbox hides, such as the person's home folder. It says where to install the program instead.
func CheckProgram(p Policy, prog string) error {
	if !Enabled() || p.Allow.Off {
		return nil
	}
	r, err := p.resolve()
	if err != nil {
		return err
	}
	real := realPath(prog)
	if within(real, hiddenRoots(r)) && !within(real, r.folders()) && !within(real, r.Read) {
		return HiddenProgramError(prog)
	}
	return nil
}

// HiddenProgramError says that prog is in a folder the sandbox hides, and where to install it instead.
func HiddenProgramError(prog string) error {
	return fmt.Errorf("%s is in %s, which Urumi's sandbox hides, so it can't run there. Install it where the system keeps programs, such as with a package manager or Homebrew", filepath.Base(prog), filepath.Dir(prog))
}

// Applies reports whether commands under perms run in the sandbox: it is on, and the profile didn't
// turn it off.
func Applies(perms Permissions) bool {
	return Enabled() && !perms.Off
}

// Unsupported says why the sandbox can't give commands what perms asks for on this computer, or returns
// nil. Checks before Start use it, so the scenario page says so before the lab starts, instead of the
// lab failing at its first command.
func Unsupported(perms Permissions) error {
	if perms.Docker {
		return dockerUnsupported()
	}
	return nil
}

// Hides reports whether the sandbox hides path from a pack's commands, before any session exists:
// the person's home folder and the other folders the sandbox never shows, such as other users' and
// shared temporary folders. Checks before Start use it, so that a program the sandbox can't run is
// caught on the scenario page, not when the lab starts.
func Hides(path string) bool {
	home, err := os.UserHomeDir()
	if err != nil {
		return false
	}
	hidden := append(hiddenRoots(resolved{RealHome: realPath(home), Hidden: hiddenData()}), os.Getenv("HOME"))
	return within(realPath(path), hidden)
}

// VisiblePathList returns a PATH list without the folders the sandbox hides, as a sandboxed command
// will search it. Folders the session makes later can't be in it yet.
func VisiblePathList(pathList string) string {
	var keep []string
	for _, dir := range filepath.SplitList(pathList) {
		if dir != "" && !Hides(dir) {
			keep = append(keep, dir)
		}
	}
	return strings.Join(keep, string(filepath.ListSeparator))
}

// dataPaths are Urumi's own files and folders, which no command may read wherever they are.
var dataPaths []string

// copySuffix ends the name of the database's copy from before an upgrade. It is store.CopySuffix, repeated here
// because this package doesn't use the database.
const copySuffix = ".before-upgrade"

// HideData keeps the database at dbPath, and what Urumi keeps next to it, from every pack's commands:
// other sessions, other packs and downloaded tools. A session's own folders, its pack and its tools stay
// readable. Call it before anything runs. The folder itself isn't hidden, because it may hold other things
// that commands need.
func HideData(dbPath string) {
	dir := filepath.Dir(dbPath)
	dataPaths = nil
	for _, file := range []string{dbPath, dbPath + copySuffix, dbPath + copySuffix + ".tmp"} {
		for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
			dataPaths = append(dataPaths, file+suffix)
		}
	}
	for _, name := range []string{"sessions", "packs", "tools", "terraform-state", ".minikube", "logs"} {
		dataPaths = append(dataPaths, filepath.Join(dir, name))
	}
}

// hiddenData returns the real paths of what HideData named.
func hiddenData() []string {
	out := make([]string, 0, len(dataPaths))
	for _, path := range dataPaths {
		out = append(out, realPath(path))
	}
	return out
}

// holdsHidden reports whether a hidden folder is inside dir.
func holdsHidden(dir string, hidden []string) bool {
	for _, h := range hidden {
		if h != "" && h != dir && within(h, []string{dir}) {
			return true
		}
	}
	return false
}

// ErrNoPolicy means a command reached Wrap without a policy while the sandbox is on. It is a bug in
// Urumi: the command is refused instead of running without limits.
var ErrNoPolicy = errors.New("the sandbox is on, but this command has no sandbox policy, so it was not run")

// Policy is what one session's commands may reach.
type Policy struct {
	// Workspace, Home and Tmp are the session's folders. Commands may read and write them.
	Workspace string
	Home      string
	Tmp       string
	// PackDir is the pack's folder. Commands may read it.
	PackDir string
	// Work is one more folder the command may read and write, or "". Urumi's drivers set it for their own
	// tools, such as Terraform's work folder, which the lab's other commands and the terminal can't see.
	Work string
	// Allow is what the person agreed to let commands reach beyond the defaults.
	Allow Permissions
	// err is why the session's permissions couldn't be read. A policy with an error runs nothing.
	err error
}

// Permissions are what a pack's commands may reach beyond the sandbox's defaults, as the person agreed.
type Permissions struct {
	// Off runs commands without the sandbox.
	Off bool `json:"off,omitempty"`
	// Internet lets commands connect anywhere and look up names.
	Internet bool `json:"internet,omitempty"`
	// Read lists files and folders, as full paths, that commands may read.
	Read []string `json:"read,omitempty"`
	// Docker lets commands use Docker's socket.
	Docker bool `json:"docker,omitempty"`
	// Tools lists folders of tools Urumi downloaded for the lab, which commands may read and run, and
	// which stay on PATH.
	Tools []string `json:"tools,omitempty"`
	// Checks is what Urumi's own checks may read. Nil means the session started before Urumi kept it.
	Checks *CheckAccess `json:"checks,omitempty"`
}

// PermissionsOf turns a profile's sandbox settings into permissions, with ~ as the person's home folder.
func PermissionsOf(spec *schema.SandboxSpec) (Permissions, error) {
	if spec == nil {
		return Permissions{}, nil
	}
	if spec.Off {
		return Permissions{Off: true}, nil
	}
	perms := Permissions{Internet: spec.Internet(), Docker: spec.Docker}
	for _, entry := range spec.Read {
		path, err := expandRead(entry)
		if err != nil {
			return Permissions{}, err
		}
		perms.Read = append(perms.Read, path)
	}
	return perms, nil
}

func expandRead(entry string) (string, error) {
	switch {
	case strings.HasPrefix(entry, "~/"):
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("sandbox: find the home folder for %s: %w", entry, err)
		}
		return filepath.Join(home, filepath.FromSlash(entry[2:])), nil
	case filepath.IsAbs(entry):
		return filepath.Clean(entry), nil
	}
	return "", fmt.Errorf("sandbox: %s must start with ~/ or be a full path", entry)
}

// permissionsFile holds a session's permissions in its state folder, where sandboxed commands can't
// write.
const permissionsFile = "sandbox.json"

// Record keeps the permissions the person agreed to for the session whose state lives in stateDir. Every
// command of the session gets them, even if the pack changes while it runs.
func Record(stateDir string, perms Permissions) error {
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(perms)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(stateDir, permissionsFile), b, 0o600)
}

// RecordTools adds the folders of the tools Urumi downloaded for the session whose state lives in
// stateDir, so that its commands may read and run them.
func RecordTools(stateDir string, dirs []string) error {
	p := ForSession(stateDir, "")
	if p.err != nil {
		return p.err
	}
	for _, dir := range dirs {
		if !slices.Contains(p.Allow.Tools, dir) {
			p.Allow.Tools = append(p.Allow.Tools, dir)
		}
	}
	return Record(stateDir, p.Allow)
}

// RecordedTools returns the tool folders RecordTools kept for the session whose state lives in stateDir.
func RecordedTools(stateDir string) []string {
	return ForSession(stateDir, "").Allow.Tools
}

// ForSession returns the policy for a session whose state lives in stateDir, with the permissions Record
// kept. The session folder itself holds Urumi's own records, so only its workspace, home and tmp folders
// are writable. A session without a record gets the defaults.
func ForSession(stateDir, packDir string) Policy {
	p := Policy{
		Workspace: filepath.Join(stateDir, "workspace"),
		Home:      filepath.Join(stateDir, "home"),
		Tmp:       filepath.Join(stateDir, "tmp"),
		PackDir:   packDir,
	}
	b, err := os.ReadFile(filepath.Join(stateDir, permissionsFile))
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		p.err = fmt.Errorf("sandbox: read the session's permissions: %w", err)
	default:
		if err := json.Unmarshal(b, &p.Allow); err != nil {
			p.err = fmt.Errorf("sandbox: read the session's permissions: %w", err)
		}
	}
	return p
}

type policyKey struct{}

// WithPolicy returns a context that carries p to Wrap.
func WithPolicy(ctx context.Context, p Policy) context.Context {
	return context.WithValue(ctx, policyKey{}, p)
}

// FromContext returns the policy WithPolicy put in ctx.
func FromContext(ctx context.Context) (Policy, bool) {
	p, ok := ctx.Value(policyKey{}).(Policy)
	return p, ok
}

// Wrap makes cmd run in the sandbox with the policy in ctx. It does nothing when the sandbox is off.
// Call it after setting cmd.Env and before starting cmd.
func Wrap(ctx context.Context, cmd *exec.Cmd) error {
	if !Enabled() {
		return nil
	}
	p, ok := FromContext(ctx)
	if !ok {
		return ErrNoPolicy
	}
	return WrapWith(cmd, p)
}

// WrapWith makes cmd run in the sandbox with p. It does nothing when the sandbox is off, or when the
// person agreed to run the session's commands without it.
func WrapWith(cmd *exec.Cmd, p Policy) error {
	if !Enabled() {
		return nil
	}
	if p.err != nil {
		return p.err
	}
	if p.Allow.Off {
		return nil
	}
	if cmd.Process != nil {
		return errors.New("sandbox: the command has already started")
	}
	if cmd.Err != nil {
		return cmd.Err
	}
	env := cmd.Env
	if env == nil {
		env = os.Environ()
	}
	argv, env, err := Command(p, append([]string{cmd.Path}, cmd.Args[1:]...), env)
	if err != nil {
		return err
	}
	cmd.Path, cmd.Args, cmd.Env = argv[0], argv, env
	return nil
}

// Command returns the program and arguments that run argv in the sandbox, and the environment to run
// them with. argv[0] must be the program's path. It is for callers that don't start an exec.Cmd
// themselves, such as the supervisor. It returns argv and env unchanged when the sandbox is off.
func Command(p Policy, argv, env []string) ([]string, []string, error) {
	if !Enabled() {
		return argv, env, nil
	}
	if p.err != nil {
		return nil, nil, p.err
	}
	if p.Allow.Off {
		return argv, env, nil
	}
	if len(argv) == 0 {
		return nil, nil, errors.New("sandbox: no command")
	}
	if err := available(); err != nil {
		return nil, nil, fmt.Errorf("the sandbox is on, but %w", err)
	}
	r, err := p.resolve()
	if err != nil {
		return nil, nil, err
	}
	wrapped, err := wrapArgv(r, argv)
	if err != nil {
		return nil, nil, err
	}
	return wrapped, sandboxEnv(r, env), nil
}

// CheckTerminal returns an error if prog can't run as an interactive shell in the sandbox on this
// system, so that a terminal can say why instead of hanging. It returns nil when the sandbox is off.
func CheckTerminal(prog string) error {
	if !Enabled() {
		return nil
	}
	return checkTerminal(prog)
}

// resolved is a policy with real, absolute paths, because the operating system checks real paths.
type resolved struct {
	Policy
	// RealHome is the person's home folder, which commands may not read.
	RealHome string
	// Hidden are Urumi's own files and folders, which commands may not read wherever they are.
	Hidden []string
	// Tools is Allow.Tools with links resolved. They are in Read too.
	Tools []string
	// Read is Allow.Read with links resolved, without the paths that don't exist.
	Read []string
	// DockerSocket is the real path of Docker's socket, when Allow.Docker is set. DockerHost is how
	// commands reach it, for DOCKER_HOST.
	DockerSocket string
	DockerHost   string
}

// folders are the session's folders, the pack, and the work folder if there is one.
func (r resolved) folders() []string {
	return append(r.writable(), r.PackDir)
}

// writable are the folders commands may write: the session's, and the work folder if there is one.
func (r resolved) writable() []string {
	out := []string{r.Workspace, r.Home, r.Tmp}
	if r.Work != "" {
		out = append(out, r.Work)
	}
	return out
}

func (p Policy) resolve() (resolved, error) {
	var r resolved
	if p.err != nil {
		return r, p.err
	}
	if p.Workspace == "" || p.Home == "" || p.Tmp == "" || p.PackDir == "" {
		return r, errors.New("sandbox: the policy needs a workspace, home, tmp and pack folder")
	}
	real := func(dir string, create bool) (string, error) {
		abs, err := filepath.Abs(dir)
		if err != nil {
			return "", err
		}
		if create {
			if err := os.MkdirAll(abs, 0o700); err != nil {
				return "", fmt.Errorf("sandbox: create %s: %w", abs, err)
			}
		}
		return filepath.EvalSymlinks(abs)
	}
	var err error
	if r.Workspace, err = real(p.Workspace, true); err != nil {
		return r, err
	}
	if r.Home, err = real(p.Home, true); err != nil {
		return r, err
	}
	if r.Tmp, err = real(p.Tmp, true); err != nil {
		return r, err
	}
	if r.PackDir, err = real(p.PackDir, false); err != nil {
		return r, fmt.Errorf("sandbox: pack folder: %w", err)
	}
	if p.Work != "" {
		if r.Work, err = real(p.Work, true); err != nil {
			return r, err
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return r, fmt.Errorf("sandbox: find the home folder: %w", err)
	}
	if r.RealHome, err = real(home, false); err != nil {
		return r, err
	}
	for _, dir := range r.folders() {
		if dir == r.RealHome || filepath.Dir(dir) == dir {
			return r, fmt.Errorf("sandbox: %s is too wide for a session folder", dir)
		}
	}
	r.Hidden = hiddenData()
	r.Allow = p.Allow
	for _, path := range p.Allow.Read {
		if !filepath.IsAbs(path) {
			return r, fmt.Errorf("sandbox: %s must be a full path", path)
		}
		ev, err := filepath.EvalSymlinks(path)
		if errors.Is(err, fs.ErrNotExist) {
			// Nothing to read. A file made later stays hidden, as the sandbox can't name it in advance.
			continue
		}
		if err != nil {
			return r, fmt.Errorf("sandbox: %s: %w", path, err)
		}
		if ev == r.RealHome || filepath.Dir(ev) == ev {
			return r, fmt.Errorf("sandbox: %s is too wide to read; name the files or folders the lab needs", path)
		}
		if within(ev, r.Hidden) || holdsHidden(ev, r.Hidden) {
			return r, fmt.Errorf("sandbox: %s holds Urumi's own data, which a lab can't read", path)
		}
		r.Read = append(r.Read, ev)
	}
	for _, dir := range p.Allow.Tools {
		if !filepath.IsAbs(dir) {
			return r, fmt.Errorf("sandbox: tool folder %s must be a full path", dir)
		}
		ev, err := filepath.EvalSymlinks(dir)
		if err != nil {
			return r, fmt.Errorf("sandbox: tool folder %s: %w", dir, err)
		}
		if ev == r.RealHome || filepath.Dir(ev) == ev {
			return r, fmt.Errorf("sandbox: %s is too wide for a tool folder", dir)
		}
		r.Tools = append(r.Tools, ev)
		r.Read = append(r.Read, ev)
	}
	if p.Allow.Docker {
		if err := prepareDocker(&r); err != nil {
			return r, err
		}
	}
	return r, nil
}

// sandboxEnv points HOME and TMPDIR at the session's folders, because commands can't use the person's.
// A HOME the pack set itself, such as the session home, is kept. PATH loses the folders in the person's
// home folder and the other folders the sandbox hides, such as ~/.local/bin, because their programs
// can't run: without them, a command such as rm finds the system's copy instead of failing with
// "Operation not permitted".
func sandboxEnv(r resolved, env []string) []string {
	out := make([]string, 0, len(env)+2)
	homeSet := false
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		switch envKey(k) {
		case "TMPDIR":
			continue
		case "DOCKER_HOST", "DOCKER_CONTEXT":
			if r.DockerHost != "" {
				continue
			}
		case "PATH":
			kv = k + "=" + visiblePath(r, v)
		case "HOME":
			if v == "" || filepath.Clean(v) == r.RealHome || filepath.Clean(v) == filepath.Clean(os.Getenv("HOME")) {
				continue
			}
			homeSet = true
		}
		if dropEnv(envKey(k)) {
			continue
		}
		out = append(out, kv)
	}
	if !homeSet {
		out = append(out, "HOME="+r.Home)
	}
	if r.DockerHost != "" {
		// The person's Docker settings are in the home folder the sandbox hides, so say where Docker is.
		out = append(out, "DOCKER_HOST="+r.DockerHost)
	}
	return append(append(out, "TMPDIR="+r.Tmp), platformEnv(r)...)
}

// envKey is k as the system compares it: Windows ignores case in environment variable names.
func envKey(k string) string {
	if runtime.GOOS == "windows" {
		return strings.ToUpper(k)
	}
	return k
}

// visiblePath returns path without the folders the sandbox hides, except the session's own.
func visiblePath(r resolved, path string) string {
	hidden := append(hiddenRoots(r), os.Getenv("HOME"))
	allowed := append(r.folders(), r.Tools...)
	var keep []string
	for _, dir := range filepath.SplitList(path) {
		if dir == "" {
			continue
		}
		real := realPath(dir)
		if within(real, hidden) && !within(real, allowed) {
			continue
		}
		keep = append(keep, dir)
	}
	return strings.Join(keep, string(filepath.ListSeparator))
}

// realPath resolves links in dir, even if its last parts don't exist yet, so that /tmp/x is seen as
// /private/tmp/x on macOS.
func realPath(dir string) string {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return dir
	}
	rest := ""
	for p := abs; ; p = filepath.Dir(p) {
		if ev, err := filepath.EvalSymlinks(p); err == nil {
			return filepath.Join(ev, rest)
		}
		if filepath.Dir(p) == p {
			return abs
		}
		rest = filepath.Join(filepath.Base(p), rest)
	}
}

// within reports whether dir is one of roots or inside one.
func within(dir string, roots []string) bool {
	for _, root := range roots {
		if root == "" {
			continue
		}
		rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(dir))
		if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return true
		}
	}
	return false
}
