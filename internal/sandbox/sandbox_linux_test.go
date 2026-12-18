package sandbox

import (
	"encoding/binary"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"golang.org/x/sys/unix"
)

const sharedTmp = "/tmp"

func platformBlocked(t *testing.T, l lab) []blockedCase {
	name := fmt.Sprintf("urumi-sandbox-test-%d", os.Getpid())
	ln, err := net.Listen("unix", "@"+name)
	must(t, err)
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "reached") })}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return []blockedCase{
		{"listen on every address", helperEnv + "=listen-all " + l.helper},
		{"read another program's environment", fmt.Sprintf("tr '\\0' '\\n' < /proc/%d/environ | grep -q HOME", l.otherPID)},
		{"connect to an abstract Unix socket", "curl -sf --max-time 5 --abstract-unix-socket " + name + " http://x/"},
		{"write the person's runtime folder", "f=/run/user/$(id -u)/urumi-sandbox-test-$$; [ -d /run/user/$(id -u) ] || f=/dev/shm/urumi-sandbox-test-$$; echo x > $f && rm $f"},
	}
}

func TestSandboxIsAvailableHere(t *testing.T) {
	if err := Available(); err != nil {
		if os.Getenv("URUMI_SANDBOX_REQUIRED") != "" {
			t.Fatalf("the sandbox must work here: %v", err)
		}
		t.Skipf("the sandbox can't run here, so its tests are skipped: %v", err)
	}
	abi, _ := landlockABI()
	t.Logf("kernel %s, Landlock version %d", kernelRelease(), abi)
}

func TestVisiblePath(t *testing.T) {
	ws := t.TempDir()
	r := resolved{Policy: Policy{Workspace: ws}, RealHome: "/home/a"}
	got := visiblePath(r, "/home/a/.nvm/bin:/usr/local/bin:/home/b/bin:/usr/bin::/tmp/x:"+ws+"/bin:/mnt/usb/bin:/home/linuxbrew/.linuxbrew/bin")
	if want := "/usr/local/bin:/usr/bin:" + ws + "/bin"; got != want {
		t.Errorf("visiblePath = %q, want %q", got, want)
	}
}

func TestReadRootsSkipsHiddenFolders(t *testing.T) {
	root := t.TempDir()
	for _, d := range []string{"a", "b/hidden/deep", "b/c"} {
		must(t, os.MkdirAll(filepath.Join(root, d), 0o755))
	}
	must(t, os.WriteFile(filepath.Join(root, "b", "file"), nil, 0o644))
	must(t, os.Symlink(filepath.Join(root, "b"), filepath.Join(root, "to-b")))
	must(t, os.Symlink(filepath.Join(root, "b", "c"), filepath.Join(root, "to-c")))
	must(t, os.Symlink(filepath.Join(root, "b", "hidden", "deep"), filepath.Join(root, "to-deep")))

	got := readRoots(root, []string{filepath.Join(root, "b", "hidden")})
	want := []string{
		filepath.Join(root, "a"),
		filepath.Join(root, "b", "c"),
		filepath.Join(root, "b", "file"),
		filepath.Join(root, "to-c"),
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("readRoots =\n%q\nwant\n%q", got, want)
	}
}

func TestFilterAssembles(t *testing.T) {
	for _, internet := range []bool{false, true} {
		insns, err := filterProgram(internet)
		if err != nil {
			t.Fatal(err)
		}
		if len(insns) > 255 {
			t.Fatalf("the filter has %d instructions; keep it short", len(insns))
		}
	}
}

func inet4(ip [4]byte, port uint16) []byte {
	b := make([]byte, 16)
	binary.LittleEndian.PutUint16(b, unix.AF_INET)
	binary.BigEndian.PutUint16(b[2:], port)
	copy(b[4:], ip[:])
	return b
}

func inet6(ip net.IP, port uint16) []byte {
	b := make([]byte, 28)
	binary.LittleEndian.PutUint16(b, unix.AF_INET6)
	binary.BigEndian.PutUint16(b[2:], port)
	copy(b[8:], ip.To16())
	return b
}

func TestBrokerAddressRules(t *testing.T) {
	unixAddr := make([]byte, 20)
	binary.LittleEndian.PutUint16(unixAddr, unix.AF_UNIX)
	copy(unixAddr[2:], "/run/docker.sock")
	otherUnix := make([]byte, 30)
	binary.LittleEndian.PutUint16(otherUnix, unix.AF_UNIX)
	copy(otherUnix[2:], "/run/docker.sock.evil")
	abstract := []byte{1, 0, 0, 'd', 'o', 'c', 'k', 'e', 'r'}
	resolver := make([]byte, 2+len(resolvedSocket)+1)
	binary.LittleEndian.PutUint16(resolver, unix.AF_UNIX)
	copy(resolver[2:], resolvedSocket)
	unspec := make([]byte, 16)
	cases := []struct {
		name          string
		addr          []byte
		connect, bind bool
		// With the internet, and with Docker, as the person agreed.
		internet, docker bool
	}{
		{"127.0.0.1", inet4([4]byte{127, 0, 0, 1}, 8080), true, true, true, true},
		{"127.0.0.53, not DNS", inet4([4]byte{127, 0, 0, 53}, 80), true, true, true, true},
		{"DNS on 127.0.0.53", inet4([4]byte{127, 0, 0, 53}, 53), false, true, true, false},
		{"0.0.0.0", inet4([4]byte{0, 0, 0, 0}, 8080), true, false, true, true},
		{"the internet", inet4([4]byte{1, 1, 1, 1}, 443), false, false, true, false},
		{"a private network", inet4([4]byte{192, 168, 1, 10}, 22), false, false, true, false},
		{"::1", inet6(net.IPv6loopback, 8080), true, true, true, true},
		{"::ffff:127.0.0.1", inet6(net.ParseIP("::ffff:127.0.0.1"), 8080), true, true, true, true},
		{"::ffff:1.1.1.1", inet6(net.ParseIP("::ffff:1.1.1.1"), 443), false, false, true, false},
		{"an IPv6 internet address", inet6(net.ParseIP("2606:4700::1111"), 443), false, false, true, false},
		{"a Unix socket", unixAddr, false, false, false, true},
		{"AF_UNSPEC", unspec, true, false, true, true},
		{"too short", []byte{2, 0}, false, false, false, false},
		{"another Unix socket", otherUnix, false, false, false, false},
		{"an abstract Unix socket", abstract, false, false, false, false},
		{"systemd-resolved", resolver, false, false, true, false},
	}
	local := resolved{}
	internet := resolved{Policy: Policy{Allow: Permissions{Internet: true}}}
	docker := resolved{DockerSocket: "/run/docker.sock"}
	for _, c := range cases {
		if got := connectAllowed(c.addr, local); got != c.connect {
			t.Errorf("connect to %s allowed = %v, want %v", c.name, got, c.connect)
		}
		if got := connectAllowed(c.addr, internet); got != c.internet {
			t.Errorf("with the internet, connect to %s allowed = %v, want %v", c.name, got, c.internet)
		}
		if got := connectAllowed(c.addr, docker); got != c.docker {
			t.Errorf("with Docker, connect to %s allowed = %v, want %v", c.name, got, c.docker)
		}
		if got := bindAllowed(c.addr, local); got != c.bind {
			t.Errorf("bind to %s allowed = %v, want %v", c.name, got, c.bind)
		}
		if family := binary.LittleEndian.Uint16(c.addr); family == unix.AF_INET || family == unix.AF_INET6 {
			if len(c.addr) >= 8 && !bindAllowed(c.addr, internet) {
				t.Errorf("with the internet, bind to %s refused", c.name)
			}
		}
	}
}
