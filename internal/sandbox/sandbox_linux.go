package sandbox

// On Linux the sandbox has three parts, all in Urumi's own program, so nothing else needs installing:
//
//   - Landlock, the kernel's sandbox for files, limits what commands can read and write. It also stops
//     them from signalling programs outside the sandbox and from reaching abstract Unix sockets.
//   - A seccomp filter allows only TCP and Unix stream sockets, and hands every connect, bind and listen
//     to a broker outside the sandbox.
//   - The broker allows only this computer's own loopback address, and makes the connection itself, so a
//     command can't change the address after it is checked.
//
// Wrap runs a command as three processes from Urumi's own program:
//
//	urumi __urumi-sandbox …         waits for the command and exits with its status, as Urumi expects
//	└─ urumi __urumi-sandbox-broker …    answers the filter; stays while anything in the sandbox runs
//	   └─ urumi __urumi-sandbox-inner …  locks itself in, then becomes the command
//
// The broker stays after the command exits, because a lab script can leave programs running, and they
// still need it to connect. It is a subreaper, so those programs stay its children: Linux lets a process
// read another's memory, which the broker needs to see the address, only when it is an ancestor.

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

const (
	argOuter  = "__urumi-sandbox"
	argBroker = "__urumi-sandbox-broker"
	argInner  = "__urumi-sandbox-inner"
)

// init runs the sandbox's own stages before anything else when Urumi starts itself as one. Test binaries
// that import this package get the same stages, so Wrap works in tests.
func init() {
	if len(os.Args) < 2 {
		return
	}
	switch os.Args[1] {
	case argOuter:
		os.Exit(runOuter(os.Args[2:]))
	case argBroker:
		os.Exit(runBroker(os.Args[2:]))
	case argInner:
		os.Exit(runInner(os.Args[2:]))
	}
}

var (
	availableOnce sync.Once
	availableErr  error
)

func available() error {
	availableOnce.Do(func() { availableErr = checkAvailable() })
	return availableErr
}

func checkAvailable() error {
	if auditArch == 0 {
		return fmt.Errorf("Urumi can't sandbox commands on Linux on %s yet; it supports amd64 and arm64", runtime.GOARCH)
	}
	abi, err := landlockABI()
	if err != nil || abi < minLandlockABI {
		have := "isn't turned on"
		if err == nil {
			have = "is version " + strconv.Itoa(abi)
		}
		return fmt.Errorf("Landlock, the kernel's sandbox, %s on this computer (kernel %s). Urumi needs Landlock version %d, in Linux %s or later, with Landlock turned on",
			have, kernelRelease(), minLandlockABI, minKernel)
	}
	actions, err := os.ReadFile("/proc/sys/kernel/seccomp/actions_avail")
	if err != nil || !strings.Contains(string(actions), "user_notif") {
		return fmt.Errorf("this kernel (%s) can't hand network calls to Urumi to check (seccomp user notification is missing)", kernelRelease())
	}
	if b, err := os.ReadFile("/proc/sys/kernel/yama/ptrace_scope"); err == nil {
		if scope, _ := strconv.Atoi(strings.TrimSpace(string(b))); scope >= 2 {
			return errors.New("kernel.yama.ptrace_scope is 2 or more, which stops Urumi from checking the addresses sandboxed commands connect to. Set it to 1 or less")
		}
	}
	if err := brokerCallsWork(); err != nil {
		return fmt.Errorf("Urumi can't check the addresses sandboxed commands connect to, because %v is refused here. A container's seccomp profile can do this; run Urumi on the computer itself", err)
	}
	if _, err := os.Executable(); err != nil {
		return fmt.Errorf("Urumi can't find its own program to start the sandbox: %w", err)
	}
	return nil
}

// brokerCallsWork tries, on Urumi itself, the calls the broker makes on sandboxed processes: reading
// their memory and taking a copy of their socket.
func brokerCallsWork() error {
	var src, dst [8]byte
	src[0] = 1
	local := []unix.Iovec{{Base: &dst[0]}}
	local[0].SetLen(len(dst))
	remote := []unix.RemoteIovec{{Base: uintptr(unsafe.Pointer(&src[0])), Len: len(src)}}
	if _, err := unix.ProcessVMReadv(os.Getpid(), local, remote, 0); err != nil {
		return fmt.Errorf("process_vm_readv (%v)", err)
	}
	runtime.KeepAlive(&src)
	// The broker opens the thread that made a call, which may not be the first one: try it on this one.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	pidfd, err := unix.PidfdOpen(unix.Gettid(), pidfdThread)
	if err != nil {
		return fmt.Errorf("pidfd_open of a thread (%v)", err)
	}
	defer unix.Close(pidfd)
	fd, err := unix.PidfdGetfd(pidfd, pidfd, 0)
	if err != nil {
		return fmt.Errorf("pidfd_getfd (%v)", err)
	}
	unix.Close(fd)
	return nil
}

func kernelRelease() string {
	var u unix.Utsname
	if err := unix.Uname(&u); err != nil {
		return "unknown"
	}
	return unix.ByteSliceToString(u.Release[:])
}

func wrapArgv(r resolved, argv []string) ([]string, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("sandbox: find Urumi's program: %w", err)
	}
	policy, err := json.Marshal(r)
	if err != nil {
		return nil, err
	}
	return append([]string{exe, argOuter, string(policy), "--"}, argv...), nil
}

// hiddenRoots are the folders commands can't read: the person's files, other people's, other disks, the
// shared temporary folders, the person's runtime folder with its agents and keyrings, shared memory, mail
// and logs, and Urumi's own data.
func hiddenRoots(r resolved) []string {
	roots := append([]string{r.RealHome}, r.Hidden...)
	for _, dir := range []string{"/home", "/root", "/tmp", "/var/tmp", "/mnt", "/media", "/run/user", "/run/media", "/dev/shm", "/var/mail", "/var/spool", "/var/log", "/lost+found"} {
		roots = append(roots, realPath(dir))
	}
	return roots
}

// splitArgs splits a stage's arguments into the policy and the command.
func splitArgs(args []string) (resolved, []string, error) {
	var r resolved
	if len(args) < 3 || args[1] != "--" {
		return r, nil, errors.New("bad sandbox arguments")
	}
	if err := json.Unmarshal([]byte(args[0]), &r); err != nil {
		return r, nil, fmt.Errorf("bad sandbox policy: %w", err)
	}
	return r, args[2:], nil
}

func stageFail(code int, format string, a ...any) int {
	fmt.Fprintf(os.Stderr, "urumi sandbox: "+format+"\n", a...)
	return code
}

// runOuter starts the broker, passes signals to the command, and exits with the command's status.
func runOuter(args []string) int {
	if _, _, err := splitArgs(args); err != nil {
		return stageFail(125, "%v", err)
	}
	exe, err := os.Executable()
	if err != nil {
		return stageFail(125, "%v", err)
	}
	statusR, statusW, err := os.Pipe()
	if err != nil {
		return stageFail(125, "%v", err)
	}
	// The broker watches aliveR: it reads end of file when this process ends.
	aliveR, aliveW, err := os.Pipe()
	if err != nil {
		return stageFail(125, "%v", err)
	}
	forward := []os.Signal{syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP, syscall.SIGQUIT, syscall.SIGUSR1, syscall.SIGUSR2}
	sigs := make(chan os.Signal, 8)
	signal.Notify(sigs, forward...)
	broker, err := os.StartProcess(exe, append([]string{exe, argBroker}, args...), &os.ProcAttr{
		Env:   os.Environ(),
		Files: []*os.File{os.Stdin, os.Stdout, os.Stderr, statusW, aliveR},
	})
	if err != nil {
		return stageFail(125, "start the sandbox broker: %v", err)
	}
	_ = broker.Release()
	statusW.Close()
	aliveR.Close()
	defer aliveW.Close()

	var buf [4]byte
	if _, err := statusR.Read(buf[:]); err != nil {
		return stageFail(125, "the sandbox didn't start the command")
	}
	pid := int(binary.LittleEndian.Uint32(buf[:]))
	go func() {
		for s := range sigs {
			_ = unix.Kill(pid, s.(syscall.Signal))
		}
	}()
	if n, err := statusR.Read(buf[:]); err != nil || n != 4 {
		return stageFail(125, "the sandbox stopped before the command finished")
	}
	ws := syscall.WaitStatus(binary.LittleEndian.Uint32(buf[:]))
	switch {
	case ws.Exited():
		return ws.ExitStatus()
	case ws.Signaled():
		sig := ws.Signal()
		signal.Reset(sig)
		_ = unix.Kill(os.Getpid(), sig)
		return 128 + int(sig)
	}
	return 125
}

// runBroker starts the locked-in command, answers its network calls, and reaps whatever it leaves
// behind. It exits when nothing in the sandbox is left.
func runBroker(args []string) int {
	r, argv, err := splitArgs(args)
	if err != nil {
		return stageFail(125, "%v", err)
	}
	status := os.NewFile(3, "status")
	alive := os.NewFile(4, "alive")
	exe, err := os.Executable()
	if err != nil {
		return stageFail(125, "%v", err)
	}
	if err := unix.Prctl(unix.PR_SET_CHILD_SUBREAPER, 1, 0, 0, 0); err != nil {
		return stageFail(125, "become a subreaper: %v", err)
	}
	pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return stageFail(125, "%v", err)
	}
	child := os.NewFile(uintptr(pair[1]), "listener")
	inner, err := os.StartProcess(exe, append([]string{exe, argInner, args[0], "--"}, argv...), &os.ProcAttr{
		Env:   os.Environ(),
		Files: []*os.File{os.Stdin, os.Stdout, os.Stderr, child},
	})
	child.Close()
	if err != nil {
		return stageFail(126, "start the command: %v", err)
	}
	var pidBuf [4]byte
	binary.LittleEndian.PutUint32(pidBuf[:], uint32(inner.Pid))
	_, _ = status.Write(pidBuf[:])

	// Let go of the terminal and the pipes, so whoever reads the command's output sees it end when the
	// command ends, even while this broker stays for programs left running.
	if null, err := os.OpenFile(os.DevNull, os.O_RDWR, 0); err == nil {
		for fd := 0; fd <= 2; fd++ {
			_ = unix.Dup2(int(null.Fd()), fd)
		}
		null.Close()
	}
	// Signals from the terminal or to the process group are for the command. The broker stays until the
	// command and what it started are gone, so they can still connect while they shut down.
	signal.Ignore(syscall.SIGINT, syscall.SIGQUIT, syscall.SIGHUP, syscall.SIGTERM, syscall.SIGTSTP, syscall.SIGTTIN, syscall.SIGTTOU, syscall.SIGPIPE)

	if listener, err := receiveFD(pair[0]); err == nil {
		go serveNotifications(listener, r)
	}
	unix.Close(pair[0])

	var innerDone atomic.Bool
	go func() {
		var b [1]byte
		_, _ = alive.Read(b[:])
		// The outer process ended. If the command is still running, Urumi stopped the outer process to
		// stop the command, so stop it here too.
		if !innerDone.Load() {
			_ = unix.Kill(-inner.Pid, unix.SIGKILL)
			_ = unix.Kill(inner.Pid, unix.SIGKILL)
		}
	}()

	for {
		var ws unix.WaitStatus
		pid, err := unix.Wait4(-1, &ws, 0, nil)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil {
			return 0
		}
		if pid == inner.Pid {
			innerDone.Store(true)
			var b [4]byte
			binary.LittleEndian.PutUint32(b[:], uint32(ws))
			_, _ = status.Write(b[:])
			status.Close()
		}
	}
}

// runInner locks itself in with Landlock and the seccomp filter, sends the filter's listener to the
// broker, and becomes the command.
func runInner(args []string) int {
	runtime.LockOSThread()
	r, argv, err := splitArgs(args)
	if err != nil {
		return stageFail(125, "%v", err)
	}
	sock := 3
	path, err := exec.LookPath(argv[0])
	if err != nil {
		return stageFail(127, "%v", err)
	}
	abi, err := landlockABI()
	if err != nil || abi < minLandlockABI {
		return stageFail(126, "Landlock version %d is needed, have %d (%v)", minLandlockABI, abi, err)
	}
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return stageFail(126, "no_new_privs: %v", err)
	}
	if err := landlockRestrict(landlockRules(r), abi); err != nil {
		return stageFail(126, "Landlock: %v", err)
	}
	listener, err := installFilter(r.Allow.Internet)
	if err != nil {
		return stageFail(126, "seccomp: %v", err)
	}
	if err := unix.Sendmsg(sock, []byte{0}, unix.UnixRights(listener), nil, 0); err != nil {
		return stageFail(126, "send the listener: %v", err)
	}
	unix.Close(listener)
	unix.Close(sock)
	err = unix.Exec(path, argv, os.Environ())
	return stageFail(126, "%s: %v", path, err)
}

// receiveFD reads one file descriptor sent over a Unix socket.
func receiveFD(sock int) (int, error) {
	buf := make([]byte, 1)
	oob := make([]byte, unix.CmsgSpace(4))
	_, oobn, _, _, err := unix.Recvmsg(sock, buf, oob, unix.MSG_CMSG_CLOEXEC)
	if err != nil {
		return -1, err
	}
	msgs, err := unix.ParseSocketControlMessage(oob[:oobn])
	if err != nil || len(msgs) == 0 {
		return -1, errors.New("no listener received")
	}
	fds, err := unix.ParseUnixRights(&msgs[0])
	if err != nil || len(fds) == 0 {
		return -1, errors.New("no listener received")
	}
	return fds[0], nil
}
