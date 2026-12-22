package sandbox

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

// Urumi makes some checks itself instead of running a command: file, http, port and dns checks, and
// values that grading reads from files and environment variables. The operating system's sandbox doesn't
// hold Urumi, so this file holds those checks to the same limits, and to what the person agreed to.

// CheckAccess is what the person was told Urumi's own checks read on the computer, kept with the session
// so that a pack that changes while the lab runs gets no more.
type CheckAccess struct {
	// Files are the files outside the lab's folders that checks read, as written in urumi.yaml.
	Files []string `json:"files,omitempty"`
	// Env are the environment variables that checks read.
	Env []string `json:"env,omitempty"`
	// ComposeEnv are the environment variables that the Compose file takes from the computer. Docker Compose
	// gets no others, apart from Docker's own settings.
	ComposeEnv []string `json:"composeEnv,omitempty"`
	// NoCommands says that the scenario runs no commands on the computer. Then the sandbox has nothing to
	// limit, and turning it off gives these checks nothing more.
	NoCommands bool `json:"noCommands,omitempty"`
}

// ErrNotAllowed means a check asked for something that the person didn't agree to.
var ErrNotAllowed = errors.New("not allowed by what this scenario asks for")

// CheckPolicy returns the policy that Urumi's own checks must follow. Without a session's policy it
// refuses them, unless the sandbox is off.
func CheckPolicy(ctx context.Context) (Policy, error) {
	p, ok := FromContext(ctx)
	if !ok {
		if Enabled() {
			return Policy{}, errors.New("this check has no sandbox policy, so it was not run")
		}
		return Policy{Allow: Permissions{Off: true}}, nil
	}
	return p, p.err
}

// open reports whether the scenario's commands run on this computer without the sandbox. They can then
// read any file and connect anywhere, so limits on checks would protect nothing.
func (p Policy) open() bool {
	if p.Allow.Checks != nil && p.Allow.Checks.NoCommands {
		return false
	}
	return p.Allow.Off || !Enabled()
}

// AllowsEnv reports whether checks may read the environment variable name.
func (p Policy) AllowsEnv(name string) error {
	// A session that started before Urumi kept this list has none.
	if p.open() || p.Allow.Checks == nil || slices.Contains(p.Allow.Checks.Env, name) {
		return nil
	}
	return fmt.Errorf("the check reads your environment variable %s, which the scenario didn't say when it started: %w", name, ErrNotAllowed)
}

// CheckedFile is a file on the computer that a check may look at.
type CheckedFile struct {
	// Info describes the file itself, not what it links to.
	Info fs.FileInfo
	// Link is where the file points, if it is a link.
	Link string
	// open opens the file, through a link. It returns ErrNotRegular for anything but a regular file.
	open func() (*os.File, error)
}

// MaxCheckedFile is the size in bytes up to which checks look at a file's content.
const MaxCheckedFile = 20_000_000

// ErrTooLarge means a file is over MaxCheckedFile. SHA256 still works on it.
var ErrTooLarge = fmt.Errorf("the file is larger than %d MB, which is the most that a check reads", MaxCheckedFile/1_000_000)

// Read returns the file's content. It fails for a link that leaves the folders checks may read.
func (f CheckedFile) Read() ([]byte, error) {
	file, err := f.open()
	if err != nil {
		return nil, err
	}
	defer file.Close()
	b, err := io.ReadAll(io.LimitReader(file, MaxCheckedFile+1))
	if err == nil && len(b) > MaxCheckedFile {
		return nil, ErrTooLarge
	}
	return b, err
}

// SHA256 returns the checksum of the file's content, whatever its size.
func (f CheckedFile) SHA256() (string, error) {
	file, err := f.open()
	if err != nil {
		return "", err
	}
	defer file.Close()
	h := sha256.New()
	if _, err := io.Copy(h, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// CheckFile looks up path for a check. raw is the path as the pack wrote it, before its templates were
// filled in. Checks may read the lab's own folders, what the profile's sandbox.read names, and the files
// outside the lab that the person was told about. Links are followed first, because the lab's commands can
// make a link to a file that they can't read themselves. The error wraps fs.ErrNotExist if there is no
// such file.
func (p Policy) CheckFile(raw, path string) (CheckedFile, error) {
	if p.err != nil {
		return CheckedFile{}, p.err
	}
	if path == "" {
		return CheckedFile{}, errors.New("the check names no file")
	}
	if p.open() || p.agreedFile(raw, path) {
		return plainFile(path)
	}
	if !filepath.IsAbs(path) {
		return CheckedFile{}, fileError(path)
	}
	// The folder is resolved, but not the last part: the check may be about the link itself.
	path = filepath.Clean(path)
	spot := filepath.Join(realPath(filepath.Dir(path)), filepath.Base(path))
	info, link, err := p.lstat(spot)
	if err != nil {
		return CheckedFile{}, err
	}
	return CheckedFile{Info: info, Link: link, open: func() (*os.File, error) {
		return p.openReal(realPath(spot))
	}}, nil
}

// agreedFile reports whether path is a file outside the lab that the person was told about. Only a path
// without templates can be: what a template stands for isn't known when the person is asked.
func (p Policy) agreedFile(raw, path string) bool {
	if raw != path || p.Allow.Checks != nil && !slices.Contains(p.Allow.Checks.Files, raw) {
		return false
	}
	return !within(realPath(path), hiddenData())
}

// ErrNotRegular means a path leads to a folder, a named pipe or a device, which has no content to check.
var ErrNotRegular = errors.New("not a regular file")

func plainFile(path string) (CheckedFile, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return CheckedFile{}, err
	}
	f := CheckedFile{Info: info, open: func() (*os.File, error) {
		if info, err := os.Stat(path); err != nil {
			return nil, err
		} else if !info.Mode().IsRegular() {
			return nil, ErrNotRegular
		}
		return os.Open(path)
	}}
	if info.Mode()&fs.ModeSymlink != 0 {
		f.Link, _ = os.Readlink(path)
	}
	return f, nil
}

func fileError(path string) error {
	return fmt.Errorf("the check reads %s, which is outside the lab's folders. Name the file in the profile's sandbox.read, or write its full path in the check, so that people are asked: %w", path, ErrNotAllowed)
}

// checkRoots are the real paths checks may read.
func (p Policy) checkRoots() []string {
	var roots []string
	for _, dir := range append([]string{p.Workspace, p.Home, p.Tmp, p.PackDir, p.Work}, append(p.Allow.Read, p.Allow.Tools...)...) {
		if dir != "" {
			roots = append(roots, realPath(dir))
		}
	}
	return roots
}

// root returns the folder that holds the real path spot and may be read, and spot's path inside it.
func (p Policy) root(spot string) (string, string, error) {
	for _, root := range p.checkRoots() {
		if !within(spot, []string{root}) {
			continue
		}
		if info, err := os.Stat(root); err == nil && !info.IsDir() {
			root = filepath.Dir(root) // a single file that the profile names
		}
		rel, err := filepath.Rel(root, spot)
		if err != nil {
			continue
		}
		return root, rel, nil
	}
	return "", "", fileError(spot)
}

// lstat and openReal go through os.Root, so that a folder that a lab command swaps for a link after the
// path was resolved can't lead out of the lab.
func (p Policy) lstat(spot string) (fs.FileInfo, string, error) {
	dir, rel, err := p.root(spot)
	if err != nil {
		return nil, "", err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, "", err
	}
	defer root.Close()
	info, err := root.Lstat(rel)
	if err != nil {
		return nil, "", err
	}
	link := ""
	if info.Mode()&fs.ModeSymlink != 0 {
		link, _ = root.Readlink(rel)
	}
	return info, link, nil
}

func (p Policy) openReal(real string) (*os.File, error) {
	dir, rel, err := p.root(real)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	if info, err := root.Stat(rel); err != nil {
		return nil, err
	} else if !info.Mode().IsRegular() {
		return nil, ErrNotRegular
	}
	return root.Open(rel)
}

// CheckNetwork is where Urumi's own checks and web tabs may connect.
type CheckNetwork struct {
	open                bool
	internet            bool
	private             bool
	alwaysBlockMetadata bool
	lab                 []netip.Addr
}

// StrictMetadata returns a copy that always refuses link-local and known cloud metadata addresses
// and hostnames, even when the sandbox is off.
func (n CheckNetwork) StrictMetadata() CheckNetwork {
	n.alwaysBlockMetadata = true
	return n
}

// CheckNetwork returns where checks may connect: this computer and the lab's machines, or anywhere if the
// person let the scenario use the internet. labHosts are the addresses of the lab's machines, which its own
// scripts report, so only private addresses count.
func (p Policy) CheckNetwork(labHosts ...string) CheckNetwork {
	n := CheckNetwork{open: p.open(), internet: p.Allow.Internet}
	// Containers can already reach the network the computer is on.
	n.private = p.Allow.Docker || p.Allow.Checks != nil && p.Allow.Checks.NoCommands
	for _, host := range labHosts {
		if addr, err := parseAddr(host); err == nil && addr.IsPrivate() && !isLinkLocalOrMetadata(addr) {
			n.lab = append(n.lab, addr)
		}
	}
	return n
}

func parseAddr(host string) (netip.Addr, error) {
	addr, err := netip.ParseAddr(strings.Trim(host, "[]"))
	if err != nil {
		return addr, err
	}
	return addr.WithZone("").Unmap(), nil
}

func isLocalName(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	return host == "localhost" || strings.HasSuffix(host, ".localhost")
}

// cloudMetadataAddrs are cloud metadata addresses outside link-local ranges (for example AWS EC2 IPv6
// metadata and time sync, GCP IPv6 metadata, and Alibaba Cloud metadata).
var cloudMetadataAddrs = []netip.Addr{
	netip.MustParseAddr("fd00:ec2::254"),
	netip.MustParseAddr("fd00:ec2::23"),
	netip.MustParseAddr("fd20:ce::254"),
	netip.MustParseAddr("100.100.100.200"),
}

func isCloudMetadataHost(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	return host == "metadata.google.internal" || host == "metadata.goog"
}

func isLinkLocalOrMetadata(addr netip.Addr) bool {
	return addr.IsLinkLocalUnicast() || slices.Contains(cloudMetadataAddrs, addr)
}

// CheckMetadataHost returns an error if host is a link-local address or a known cloud metadata address
// or hostname.
func CheckMetadataHost(host string) error {
	if isCloudMetadataHost(host) {
		return fmt.Errorf("connects to %s, a cloud metadata address, which Urumi never allows: %w", host, ErrNotAllowed)
	}
	if addr, err := parseAddr(host); err == nil && isLinkLocalOrMetadata(addr) {
		return fmt.Errorf("connects to %s, a link-local or cloud metadata address, which Urumi never allows: %w", host, ErrNotAllowed)
	}
	return nil
}

// CheckHost returns an error if a check or web tab may not connect to host, a name or an address.
// Without the internet, it refuses names, because looking one up sends it to a server.
func (n CheckNetwork) CheckHost(host string) error {
	if n.alwaysBlockMetadata {
		if err := CheckMetadataHost(host); err != nil {
			return err
		}
	}
	if n.open || isLocalName(host) {
		return nil
	}
	if err := CheckMetadataHost(host); err != nil {
		return err
	}
	addr, err := parseAddr(host)
	if err != nil {
		if n.internet {
			return nil // checked again when its address is known
		}
		return hostError(host)
	}
	switch {
	case n.internet, addr.IsLoopback(), addr.IsUnspecified(), slices.Contains(n.lab, addr), n.private && addr.IsPrivate():
		return nil
	}
	return hostError(host)
}

func hostError(host string) error {
	return fmt.Errorf("connects to %s, which isn't this computer or one of the lab's machines. The profile needs sandbox.network: internet for that, so that people are asked: %w", host, ErrNotAllowed)
}

// Dialer returns a dialer that connects only where checks may.
func (n CheckNetwork) Dialer(timeout time.Duration) func(ctx context.Context, network, address string) (net.Conn, error) {
	d := net.Dialer{Timeout: timeout, Control: func(_, address string, _ syscall.RawConn) error {
		// The address is known here, so a name can't lead somewhere else than was checked.
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			return err
		}
		return n.CheckHost(host)
	}}
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, err
		}
		if err := n.CheckHost(host); err != nil {
			return nil, err
		}
		if !n.open && !n.internet && isLocalName(host) {
			// Don't look the name up, because some systems ask a server for it.
			conn, err := d.DialContext(ctx, network, net.JoinHostPort("127.0.0.1", port))
			if err != nil {
				if conn6, err6 := d.DialContext(ctx, network, net.JoinHostPort("::1", port)); err6 == nil {
					return conn6, nil
				}
			}
			return conn, err
		}
		return d.DialContext(ctx, network, address)
	}
}

// Transport returns an HTTP transport that connects only where allowed, keeping connections alive
// for reuse by long-lived proxies such as web tabs.
func (n CheckNetwork) Transport(timeout time.Duration) *http.Transport {
	t := &http.Transport{
		DialContext:           n.Dialer(timeout),
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
	if n.open || n.internet {
		t.Proxy = http.ProxyFromEnvironment
	}
	return t
}

// Client returns an HTTP client that connects only where checks may, also after a redirect.
func (n CheckNetwork) Client(timeout time.Duration) *http.Client {
	t := &http.Transport{DialContext: n.Dialer(timeout), ForceAttemptHTTP2: true, DisableKeepAlives: true}
	if n.open || n.internet {
		t.Proxy = http.ProxyFromEnvironment
	}
	return &http.Client{Timeout: timeout, Transport: t, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		// A proxy makes the connection itself, so the dialer sees only the proxy's address.
		return n.CheckHost(req.URL.Hostname())
	}}
}
