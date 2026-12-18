package sandbox

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unsafe"

	"golang.org/x/sys/unix"
)

// The kernel's seccomp structures that x/sys/unix doesn't define.
type seccompData struct {
	Nr                 int32
	Arch               uint32
	InstructionPointer uint64
	Args               [6]uint64
}

type seccompNotif struct {
	ID    uint64
	Pid   uint32
	Flags uint32
	Data  seccompData
}

type seccompNotifResp struct {
	ID    uint64
	Val   int64
	Error int32
	Flags uint32
}

const (
	seccompSetModeFilter             = 1
	seccompFilterFlagWaitKill        = 1 << 5 // SECCOMP_FILTER_FLAG_WAIT_KILLABLE_RECV, Linux 5.19
	seccompRetKillProcess            = 0x80000000
	seccompRetErrno                  = 0x00050000
	seccompRetAllow                  = 0x7fff0000
	x32SyscallBit                    = 0x40000000
	sockTypeMask                     = 0xf
	msgFastOpen                      = 0x20000000
	offNr                            = 0
	offArch                          = 4
	offArgs                          = 16
	dnsPort                   uint16 = 53
)

// bpfProg is a small assembler for classic BPF with named jump targets.
type bpfProg struct {
	insns  []unix.SockFilter
	labels map[string]int
	fixups []bpfFixup
}

type bpfFixup struct {
	at     int
	jt, jf string // conditional jump targets; "" means the next instruction
	ja     string // unconditional jump target
}

func (p *bpfProg) label(name string) { p.labels[name] = len(p.insns) }

func (p *bpfProg) load(off uint32) {
	p.insns = append(p.insns, unix.SockFilter{Code: unix.BPF_LD | unix.BPF_W | unix.BPF_ABS, K: off})
}

func (p *bpfProg) and(k uint32) {
	p.insns = append(p.insns, unix.SockFilter{Code: unix.BPF_ALU | unix.BPF_AND | unix.BPF_K, K: k})
}

func (p *bpfProg) jump(op uint16, k uint32, jt, jf string) {
	p.fixups = append(p.fixups, bpfFixup{at: len(p.insns), jt: jt, jf: jf})
	p.insns = append(p.insns, unix.SockFilter{Code: unix.BPF_JMP | op | unix.BPF_K, K: k})
}

func (p *bpfProg) ret(k uint32) {
	p.insns = append(p.insns, unix.SockFilter{Code: unix.BPF_RET | unix.BPF_K, K: k})
}

func (p *bpfProg) jeq(k uint32, jt string) { p.jump(unix.BPF_JEQ, k, jt, "") }

func (p *bpfProg) assemble() ([]unix.SockFilter, error) {
	for _, f := range p.fixups {
		off := func(name string) (uint8, error) {
			if name == "" {
				return 0, nil
			}
			to, ok := p.labels[name]
			d := to - (f.at + 1)
			if !ok || d < 0 || d > 255 {
				return 0, fmt.Errorf("bpf: can't jump to %q from %d", name, f.at)
			}
			return uint8(d), nil
		}
		var err error
		if p.insns[f.at].Jt, err = off(f.jt); err != nil {
			return nil, err
		}
		if p.insns[f.at].Jf, err = off(f.jf); err != nil {
			return nil, err
		}
	}
	return p.insns, nil
}

func argLow(i int) uint32 { return offArgs + uint32(i)*8 } // both supported architectures are little-endian

// filterProgram builds the filter:
//   - connect, bind and listen go to the broker;
//   - socket allows only Unix stream and seqpacket sockets, TCP, and netlink, so there is no UDP, raw or
//     packet socket to send from without connecting;
//   - sends with MSG_FASTOPEN, which connect without calling connect, are refused;
//   - io_uring, which makes calls the filter can't see, is refused, as are kernel keyrings and new user
//     namespaces;
//   - calls from another architecture, such as 32-bit calls on amd64, kill the process.
//
// With internet, UDP sockets are allowed too, so that names can be looked up, and sends need no check.
func filterProgram(internet bool) ([]unix.SockFilter, error) {
	p := &bpfProg{labels: map[string]int{}}
	p.load(offArch)
	p.jump(unix.BPF_JEQ, auditArch, "", "kill")
	p.load(offNr)
	if hasX32 {
		p.jump(unix.BPF_JGE, x32SyscallBit, "kill", "")
	}
	for _, nr := range []uint32{unix.SYS_CONNECT, unix.SYS_BIND, unix.SYS_LISTEN} {
		p.jeq(nr, "notify")
	}
	p.jeq(unix.SYS_SOCKET, "socket")
	p.jeq(unix.SYS_SENDTO, "flags3")
	p.jeq(unix.SYS_SENDMMSG, "flags3")
	p.jeq(unix.SYS_SENDMSG, "flags2")
	p.jeq(unix.SYS_UNSHARE, "clone")
	p.jeq(unix.SYS_CLONE, "clone")
	for _, nr := range []uint32{unix.SYS_IO_URING_SETUP, unix.SYS_IO_URING_ENTER, unix.SYS_IO_URING_REGISTER, unix.SYS_CLONE3} {
		p.jeq(nr, "enosys")
	}
	for _, nr := range []uint32{unix.SYS_KEYCTL, unix.SYS_ADD_KEY, unix.SYS_REQUEST_KEY} {
		p.jeq(nr, "eperm")
	}
	p.ret(seccompRetAllow)

	p.label("socket")
	p.load(argLow(0))
	p.jeq(unix.AF_UNIX, "socket_unix")
	p.jeq(unix.AF_INET, "socket_inet")
	p.jeq(unix.AF_INET6, "socket_inet")
	p.jeq(unix.AF_NETLINK, "allow")
	p.ret(seccompRetErrno | uint32(unix.EAFNOSUPPORT))

	p.label("socket_unix")
	p.load(argLow(1))
	p.and(sockTypeMask)
	p.jeq(unix.SOCK_STREAM, "allow")
	p.jeq(unix.SOCK_SEQPACKET, "allow")
	p.ret(seccompRetErrno | uint32(unix.EACCES))

	p.label("socket_inet")
	p.load(argLow(1))
	p.and(sockTypeMask)
	if internet {
		p.jeq(unix.SOCK_DGRAM, "allow")
	}
	p.jump(unix.BPF_JEQ, unix.SOCK_STREAM, "", "eacces")
	p.load(argLow(2))
	p.jeq(0, "allow")
	p.jeq(unix.IPPROTO_TCP, "allow")
	p.ret(seccompRetErrno | uint32(unix.EACCES))

	p.label("flags3")
	p.load(argLow(3))
	p.jump(unix.BPF_JSET, msgFastOpen, "eacces", "allow")
	p.label("flags2")
	p.load(argLow(2))
	p.jump(unix.BPF_JSET, msgFastOpen, "eacces", "allow")
	p.label("clone")
	p.load(argLow(0))
	p.jump(unix.BPF_JSET, unix.CLONE_NEWUSER, "eperm", "allow")

	p.label("notify")
	p.ret(unix.SECCOMP_RET_USER_NOTIF)
	p.label("allow")
	p.ret(seccompRetAllow)
	p.label("eacces")
	p.ret(seccompRetErrno | uint32(unix.EACCES))
	p.label("eperm")
	p.ret(seccompRetErrno | uint32(unix.EPERM))
	p.label("enosys")
	p.ret(seccompRetErrno | uint32(unix.ENOSYS))
	p.label("kill")
	p.ret(seccompRetKillProcess)
	return p.assemble()
}

// installFilter installs the filter on the calling thread and returns the listener for the broker.
// no_new_privs must already be set.
func installFilter(internet bool) (int, error) {
	insns, err := filterProgram(internet)
	if err != nil {
		return -1, err
	}
	prog := unix.SockFprog{Len: uint16(len(insns)), Filter: &insns[0]}
	fd, _, errno := unix.Syscall(unix.SYS_SECCOMP, seccompSetModeFilter,
		unix.SECCOMP_FILTER_FLAG_NEW_LISTENER|seccompFilterFlagWaitKill, uintptr(unsafe.Pointer(&prog)))
	if errno != 0 {
		return -1, errno
	}
	return int(fd), nil
}

// serveNotifications answers the filter's calls until the listener closes, which happens when nothing
// in the sandbox is left. A call that arrives after that fails with ENOSYS, so nothing connects
// unchecked.
func serveNotifications(listener int, r resolved) {
	for {
		var n seccompNotif
		if err := ioctlPtr(listener, unix.SECCOMP_IOCTL_NOTIF_RECV, unsafe.Pointer(&n)); err != nil {
			if errors.Is(err, unix.EINTR) || errors.Is(err, unix.ENOENT) {
				continue
			}
			return
		}
		go func(n seccompNotif) {
			resp := seccompNotifResp{ID: n.ID}
			val, errno := answer(listener, n, r)
			switch {
			case errno == errContinue:
				resp.Flags = seccompUserNotifFlagContinue
			case errno != 0:
				resp.Error = -int32(errno)
			default:
				resp.Val = val
			}
			_ = ioctlPtr(listener, unix.SECCOMP_IOCTL_NOTIF_SEND, unsafe.Pointer(&resp))
		}(n)
	}
}

func ioctlPtr(fd int, req uint, arg unsafe.Pointer) error {
	if _, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), uintptr(req), uintptr(arg)); errno != 0 {
		return errno
	}
	return nil
}

// answer makes the call for the sandboxed process if it is allowed, on the process's own socket, with
// the broker's checked copy of the address.
func answer(listener int, n seccompNotif, r resolved) (int64, unix.Errno) {
	valid := func() bool {
		id := n.ID
		return ioctlPtr(listener, unix.SECCOMP_IOCTL_NOTIF_ID_VALID, unsafe.Pointer(&id)) == nil
	}
	// n.Pid is the thread that made the call, which is often not the process's first thread, as when a
	// program looks up names in a thread of its own. PIDFD_THREAD opens a pidfd for any thread.
	pidfd, err := unix.PidfdOpen(int(n.Pid), pidfdThread)
	if err != nil {
		return 0, unix.EACCES
	}
	defer unix.Close(pidfd)
	// The process could have ended, and its number been reused, before the pidfd was opened.
	if !valid() {
		return 0, unix.ENOENT
	}
	args := n.Data.Args
	var addr []byte
	if n.Data.Nr != unix.SYS_LISTEN {
		size := args[2]
		if size < 2 || size > 128 {
			return 0, unix.EINVAL
		}
		addr = make([]byte, size)
		local := []unix.Iovec{{Base: &addr[0]}}
		local[0].SetLen(int(size))
		remote := []unix.RemoteIovec{{Base: uintptr(args[1]), Len: int(size)}}
		if got, err := unix.ProcessVMReadv(int(n.Pid), local, remote, 0); err != nil || got != int(size) {
			return 0, unix.EFAULT
		}
	}
	sock, err := unix.PidfdGetfd(pidfd, int(int32(args[0])), 0)
	if err != nil {
		if errors.Is(err, unix.EBADF) {
			return 0, unix.EBADF
		}
		return 0, unix.EACCES
	}
	defer unix.Close(sock)
	if !valid() {
		return 0, unix.ENOENT
	}
	if n.Data.Nr != unix.SYS_LISTEN && binary.LittleEndian.Uint16(addr[:2]) == unix.AF_UNIX && unixPath(addr) != "" {
		switch {
		case n.Data.Nr == unix.SYS_BIND:
			// A Unix socket can only be bound to a Unix address, and Landlock lets the process make socket
			// files only in the session's folders, checked by the kernel after following links. So the
			// process binds it itself, and the socket keeps the address it asked for, which programs such
			// as Terraform's providers pass on to whoever connects.
			if domain, err := unix.GetsockoptInt(sock, unix.SOL_SOCKET, unix.SO_DOMAIN); err != nil || domain != unix.AF_UNIX {
				return 0, unix.EACCES
			}
			return 0, errContinue
		case !connectAllowed(addr, r):
			if !valid() {
				return 0, unix.ENOENT
			}
			return sessionSocketConnect(sock, unixPath(addr), int(n.Pid), r)
		}
	}
	switch n.Data.Nr {
	case unix.SYS_CONNECT:
		if !connectAllowed(addr, r) {
			return 0, unix.EACCES
		}
		return rawSockCall(unix.SYS_CONNECT, sock, addr)
	case unix.SYS_BIND:
		if !bindAllowed(addr) {
			return 0, unix.EACCES
		}
		return rawSockCall(unix.SYS_BIND, sock, addr)
	case unix.SYS_LISTEN:
		if !listenAllowed(sock) {
			return 0, unix.EACCES
		}
		if err := unix.Listen(sock, int(int32(args[1]))); err != nil {
			return 0, errnoOf(err)
		}
		return 0, 0
	}
	return 0, unix.ENOSYS
}

func rawSockCall(nr uintptr, sock int, addr []byte) (int64, unix.Errno) {
	_, _, errno := unix.Syscall(nr, uintptr(sock), uintptr(unsafe.Pointer(&addr[0])), uintptr(len(addr)))
	return 0, errno
}

func errnoOf(err error) unix.Errno {
	var e unix.Errno
	if errors.As(err, &e) {
		return e
	}
	return unix.EACCES
}

// sockAddr reads a socket address. ok is false for families other than IPv4, IPv6, netlink and
// AF_UNSPEC. A netlink address only reaches the kernel.
func sockAddr(b []byte) (family uint16, ip netip.Addr, port uint16, ok bool) {
	family = binary.LittleEndian.Uint16(b[:2])
	switch family {
	case unix.AF_UNSPEC, unix.AF_NETLINK:
		return family, netip.Addr{}, 0, true
	case unix.AF_INET:
		if len(b) < 8 {
			return family, ip, 0, false
		}
		return family, netip.AddrFrom4([4]byte(b[4:8])), binary.BigEndian.Uint16(b[2:4]), true
	case unix.AF_INET6:
		if len(b) < 24 {
			return family, ip, 0, false
		}
		return family, netip.AddrFrom16([16]byte(b[8:24])).Unmap(), binary.BigEndian.Uint16(b[2:4]), true
	}
	return family, ip, 0, false
}

// connectAllowed allows connections to this computer's loopback address, except DNS, which could carry
// what a command read out through the computer's resolver. Connecting to 0.0.0.0 or :: also reaches this
// computer. AF_UNSPEC drops a connection. Unix sockets elsewhere than the session's folders (see
// sessionSocketCall) are refused, because Docker's, the SSH agent and
// the desktop's all live there, except Docker's when the person agreed to it. With internet, every
// address is allowed, and so is systemd-resolved's socket, through which many systems look up names.
func connectAllowed(b []byte, r resolved) bool {
	family := binary.LittleEndian.Uint16(b[:2])
	if family == unix.AF_UNIX {
		path := unixPath(b)
		return (r.DockerSocket != "" && path == r.DockerSocket) || (r.Allow.Internet && path == resolvedSocket)
	}
	family, ip, port, ok := sockAddr(b)
	if !ok {
		return false
	}
	if family == unix.AF_UNSPEC || family == unix.AF_NETLINK {
		return true
	}
	if r.Allow.Internet {
		return true
	}
	return (ip.IsLoopback() || ip.IsUnspecified()) && port != dnsPort
}

// pidfdThread is PIDFD_THREAD, from Linux 6.9; the sandbox needs 6.12.
const pidfdThread = unix.O_EXCL

// resolvedSocket is where systemd-resolved answers name lookups.
const resolvedSocket = "/run/systemd/resolve/io.systemd.Resolve"

// unixPath returns the path in a Unix socket address, or "" for an abstract or unnamed one.
func unixPath(b []byte) string {
	path := b[2:]
	if len(path) == 0 || path[0] == 0 {
		return ""
	}
	if i := bytes.IndexByte(path, 0); i >= 0 {
		path = path[:i]
	}
	return string(path)
}

// errContinue tells the kernel to make the call as the process asked, because nothing in it can reach
// beyond what Landlock allows.
const errContinue = unix.Errno(^uintptr(0) >> 1)

// seccompUserNotifFlagContinue is SECCOMP_USER_NOTIF_FLAG_CONTINUE.
const seccompUserNotifFlagContinue = 1

// sessionSocketConnect connects sock to a Unix socket in the session's own writable folders, which
// programs such as Terraform's providers use to talk to each other. The broker finds the socket itself,
// under one of those folders and without following links, and then connects through its own open copy,
// so that a link there can't lead to a socket outside, such as Docker's or the SSH agent's.
func sessionSocketConnect(sock int, path string, pid int, r resolved) (int64, unix.Errno) {
	if !filepath.IsAbs(path) {
		cwd, err := os.Readlink("/proc/" + strconv.Itoa(pid) + "/cwd")
		if err != nil {
			return 0, unix.EACCES
		}
		path = filepath.Join(cwd, path)
	}
	path = filepath.Clean(path)
	for _, root := range r.writable() {
		rel, err := filepath.Rel(root, path)
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, "../") {
			continue
		}
		fd, err := openBeneath(root, rel)
		if err != nil {
			return 0, errnoOf(err)
		}
		defer unix.Close(fd)
		target := "/proc/self/fd/" + strconv.Itoa(fd)
		if len(target) >= len(unix.RawSockaddrUnix{}.Path) {
			return 0, unix.ENAMETOOLONG
		}
		addr := make([]byte, 2+len(target)+1)
		binary.LittleEndian.PutUint16(addr, unix.AF_UNIX)
		copy(addr[2:], target)
		return rawSockCall(unix.SYS_CONNECT, sock, addr)
	}
	return 0, unix.EACCES
}

// openBeneath opens rel under root without following links or leaving root.
func openBeneath(root, rel string) (int, error) {
	rootFD, err := unix.Open(root, unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, err
	}
	defer unix.Close(rootFD)
	return unix.Openat2(rootFD, rel, &unix.OpenHow{
		Flags:   unix.O_PATH | unix.O_CLOEXEC,
		Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_MAGICLINKS,
	})
}

// bindAllowed allows binding to the loopback address only, so nothing outside this computer can
// connect in and read what a command serves.
func bindAllowed(b []byte) bool {
	family, ip, _, ok := sockAddr(b)
	if family == unix.AF_NETLINK {
		return true
	}
	return ok && family != unix.AF_UNSPEC && ip.IsLoopback()
}

// listenAllowed allows listen on a socket bound to the loopback address. An unbound socket would be
// bound to every address by listen, so it is refused.
func listenAllowed(sock int) bool {
	sa, err := unix.Getsockname(sock)
	if err != nil {
		return false
	}
	switch a := sa.(type) {
	case *unix.SockaddrInet4:
		return netip.AddrFrom4(a.Addr).IsLoopback()
	case *unix.SockaddrInet6:
		return netip.AddrFrom16(a.Addr).Unmap().IsLoopback()
	case *unix.SockaddrUnix, *unix.SockaddrNetlink:
		return true
	}
	return false
}
