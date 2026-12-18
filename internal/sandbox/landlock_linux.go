package sandbox

import (
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/unix"
)

// minLandlockABI is the Landlock version the sandbox needs. Version 6 adds the scopes that stop
// commands from signalling programs outside the sandbox and from reaching abstract Unix sockets.
const (
	minLandlockABI = 6
	minKernel      = "6.12"
)

const (
	llRead = unix.LANDLOCK_ACCESS_FS_EXECUTE | unix.LANDLOCK_ACCESS_FS_READ_FILE | unix.LANDLOCK_ACCESS_FS_READ_DIR
	// llFileOnly are the rights that make sense on a file; the others are for folders.
	llFileOnly = unix.LANDLOCK_ACCESS_FS_EXECUTE | unix.LANDLOCK_ACCESS_FS_WRITE_FILE | unix.LANDLOCK_ACCESS_FS_READ_FILE |
		unix.LANDLOCK_ACCESS_FS_TRUNCATE | unix.LANDLOCK_ACCESS_FS_IOCTL_DEV
	llDevice = unix.LANDLOCK_ACCESS_FS_READ_FILE | unix.LANDLOCK_ACCESS_FS_WRITE_FILE |
		unix.LANDLOCK_ACCESS_FS_TRUNCATE | unix.LANDLOCK_ACCESS_FS_IOCTL_DEV
)

// llHandled returns every file right the kernel's Landlock version knows, so that each one is denied
// unless a rule allows it.
func llHandled(abi int) uint64 {
	rights := uint64(unix.LANDLOCK_ACCESS_FS_MAKE_SYM<<1 - 1) // version 1: EXECUTE through MAKE_SYM
	if abi >= 2 {
		rights |= unix.LANDLOCK_ACCESS_FS_REFER
	}
	if abi >= 3 {
		rights |= unix.LANDLOCK_ACCESS_FS_TRUNCATE
	}
	if abi >= 5 {
		rights |= unix.LANDLOCK_ACCESS_FS_IOCTL_DEV
	}
	return rights
}

// llWrite is what commands may do in the session's folders: everything but making device files.
func llWrite(abi int) uint64 {
	return llHandled(abi) &^ (unix.LANDLOCK_ACCESS_FS_MAKE_CHAR | unix.LANDLOCK_ACCESS_FS_MAKE_BLOCK | unix.LANDLOCK_ACCESS_FS_IOCTL_DEV)
}

func landlockABI() (int, error) {
	v, _, errno := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, 0, 0, unix.LANDLOCK_CREATE_RULESET_VERSION)
	if errno != 0 {
		return 0, errno
	}
	return int(v), nil
}

type llRule struct {
	path   string
	access uint64 // 0 means "write", resolved against the kernel's version
}

// devices are the device files commands may write, such as the terminal.
var devices = []string{"/dev/null", "/dev/zero", "/dev/full", "/dev/random", "/dev/urandom", "/dev/tty", "/dev/ptmx", "/dev/pts"}

// landlockRules returns what commands may reach: everything but the hidden folders for reading and
// running, the pack for reading, the session's folders for writing, and the terminal and a few devices.
func landlockRules(r resolved) []llRule {
	var rules []llRule
	for _, dir := range readRoots("/", hiddenRoots(r)) {
		rules = append(rules, llRule{dir, llRead})
	}
	rules = append(rules, llRule{r.PackDir, llRead})
	// What the person agreed to let commands read, such as ~/.kube/config.
	for _, path := range r.Read {
		rules = append(rules, llRule{path, llRead})
	}
	for _, dir := range []string{r.Workspace, r.Home, r.Tmp} {
		rules = append(rules, llRule{dir, 0})
	}
	// A lab's down script may remove the workspace itself, which Landlock checks against the session
	// folder that holds it. Allow removing empty folders there, as on macOS; Urumi's own records are
	// files, which stay protected.
	if state := filepath.Dir(r.Workspace); filepath.Dir(r.Home) == state && filepath.Dir(r.Tmp) == state {
		rules = append(rules, llRule{state, unix.LANDLOCK_ACCESS_FS_REMOVE_DIR})
	}
	for _, dev := range devices {
		rules = append(rules, llRule{dev, llDevice})
	}
	return rules
}

// readRoots returns the folders and files under dir that commands may read: all of them except the
// hidden ones. A folder that holds a hidden one is opened up, and its other entries are listed instead.
// Links are followed, so /var/run, a link to /run, is treated as /run.
func readRoots(dir string, hidden []string) []string {
	var out []string
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	for _, e := range entries {
		p := filepath.Join(dir, e.Name())
		real := p
		if e.Type()&os.ModeSymlink != 0 {
			if real, err = filepath.EvalSymlinks(p); err != nil {
				continue
			}
		}
		if within(real, hidden) {
			continue
		}
		if holdsHidden(real, hidden) {
			if real == p && e.IsDir() {
				out = append(out, readRoots(p, hidden)...)
			}
			// A link to a folder that holds a hidden one is reached through its real path instead.
			continue
		}
		out = append(out, p)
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

// landlockRestrict locks the calling thread, and the program it becomes, into rules.
func landlockRestrict(rules []llRule, abi int) error {
	handled := llHandled(abi)
	attr := unix.LandlockRulesetAttr{
		Handled_access_fs: handled,
		Scoped:            unix.LANDLOCK_SCOPE_SIGNAL | unix.LANDLOCK_SCOPE_ABSTRACT_UNIX_SOCKET,
	}
	// Older kernels read only the fields they know; the newer ones are zero, which they accept.
	fd, _, errno := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, uintptr(unsafe.Pointer(&attr)), unsafe.Sizeof(attr), 0)
	if errno != 0 {
		return errno
	}
	defer unix.Close(int(fd))
	for _, rule := range rules {
		access := rule.access
		if access == 0 {
			access = llWrite(abi)
		}
		if err := addRule(int(fd), rule.path, access&handled); err != nil {
			return &os.PathError{Op: "landlock rule", Path: rule.path, Err: err}
		}
	}
	if _, _, errno := unix.Syscall(unix.SYS_LANDLOCK_RESTRICT_SELF, fd, 0, 0); errno != 0 {
		return errno
	}
	return nil
}

func addRule(ruleset int, path string, access uint64) error {
	f, err := unix.Open(path, unix.O_PATH|unix.O_CLOEXEC, 0)
	if err != nil {
		if err == unix.ENOENT || err == unix.EACCES {
			return nil // nothing to allow
		}
		return err
	}
	defer unix.Close(f)
	var st unix.Stat_t
	if err := unix.Fstat(f, &st); err != nil {
		return err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR {
		access &= llFileOnly
	}
	if access == 0 {
		return nil
	}
	attr := unix.LandlockPathBeneathAttr{Allowed_access: access, Parent_fd: int32(f)}
	if _, _, errno := unix.Syscall6(unix.SYS_LANDLOCK_ADD_RULE, uintptr(ruleset), unix.LANDLOCK_RULE_PATH_BENEATH,
		uintptr(unsafe.Pointer(&attr)), 0, 0, 0); errno != 0 {
		return errno
	}
	return nil
}
