package sandbox

import (
	"context"
	"errors"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// checkLab is a session folder with a file outside it that no check may read.
func checkLab(t *testing.T) (Policy, string) {
	t.Helper()
	t.Setenv(EnvVar, "")
	state, packDir := t.TempDir(), t.TempDir()
	p := ForSession(state, packDir)
	p.Allow.Checks = &CheckAccess{}
	for _, dir := range []string{p.Workspace, p.Home, p.Tmp} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	secret := filepath.Join(t.TempDir(), "secret")
	write(t, secret, "SECRET")
	write(t, filepath.Join(p.Workspace, "answer"), "mine")
	return p, secret
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func link(t *testing.T, to, at string) {
	t.Helper()
	if err := os.Symlink(to, at); err != nil {
		t.Skipf("can't make links here: %v", err)
	}
}

const templated = "${{ .session.workspace }}/x"

func TestCheckFileStaysInTheLab(t *testing.T) {
	p, secret := checkLab(t)
	read := func(raw, path string) (string, error) {
		f, err := p.CheckFile(raw, path)
		if err != nil {
			return "", err
		}
		b, err := f.Read()
		return string(b), err
	}

	if got, err := read(templated, filepath.Join(p.Workspace, "answer")); err != nil || got != "mine" {
		t.Errorf("a file in the workspace: %q, %v", got, err)
	}
	if _, err := read(templated, filepath.Join(p.Workspace, "missing")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a missing file: %v", err)
	}
	up, err := filepath.Rel(p.Workspace, secret)
	if err != nil {
		t.Fatal(err)
	}
	for name, path := range map[string]string{
		"a full path":           secret,
		"parent folder":         p.Workspace + string(filepath.Separator) + up,
		"relative":              "answer",
		"the session's records": filepath.Join(filepath.Dir(p.Workspace), permissionsFile),
	} {
		if got, err := read(templated, path); !errors.Is(err, ErrNotAllowed) {
			t.Errorf("%s: read %q, %v; want it refused", name, got, err)
		}
		if got, err := read(path, path); !errors.Is(err, ErrNotAllowed) {
			t.Errorf("%s, but nobody was told: read %q, %v; want it refused", name, got, err)
		}
	}

	p.Allow.Checks.Files = []string{secret}
	if got, err := read(secret, secret); err != nil || got != "SECRET" {
		t.Errorf("a file that people were told about: %q, %v", got, err)
	}
	if _, err := read(templated, secret); !errors.Is(err, ErrNotAllowed) {
		t.Errorf("the same file through a template: %v", err)
	}
	p.Allow.Checks.Files = nil
	p.Allow.Read = []string{secret}
	if got, err := read(templated, secret); err != nil || got != "SECRET" {
		t.Errorf("a file in sandbox.read: %q, %v", got, err)
	}
}

func TestCheckFileDoesNotFollowLinksOutOfTheLab(t *testing.T) {
	p, secret := checkLab(t)
	out := filepath.Join(p.Workspace, "out")
	link(t, secret, out)
	f, err := p.CheckFile(templated, out)
	if err != nil || f.Link != secret {
		t.Errorf("a check of the link itself: %+v, %v", f, err)
	}
	if b, err := f.Read(); err == nil {
		t.Errorf("read %q through a link", b)
	}

	dir := filepath.Join(p.Workspace, "dir")
	link(t, filepath.Dir(secret), dir)
	if _, err := p.CheckFile(templated, filepath.Join(dir, "secret")); !errors.Is(err, ErrNotAllowed) {
		t.Errorf("a file in a linked folder: %v", err)
	}

	in := filepath.Join(p.Home, "in")
	link(t, filepath.Join(p.Workspace, "answer"), in)
	f, err = p.CheckFile(templated, in)
	if err != nil {
		t.Fatal(err)
	}
	if b, err := f.Read(); err != nil || string(b) != "mine" {
		t.Errorf("a link inside the lab: %q, %v", b, err)
	}
}

func TestChecksNeverReadUrumisData(t *testing.T) {
	p, _ := checkLab(t)
	db := filepath.Join(t.TempDir(), "urumi.db")
	write(t, db, "DATA")
	HideData(db)
	t.Cleanup(func() { dataPaths = nil })
	p.Allow.Checks.Files = []string{db}
	if _, err := p.CheckFile(db, db); !errors.Is(err, ErrNotAllowed) {
		t.Errorf("a check of the database: %v", err)
	}
	copied := db + ".before-upgrade" // store.CopySuffix
	write(t, copied, "DATA")
	p.Allow.Checks.Files = []string{copied}
	if _, err := p.CheckFile(copied, copied); !errors.Is(err, ErrNotAllowed) {
		t.Errorf("a check of the copy from before an upgrade: %v", err)
	}
	p.Allow.Read = []string{filepath.Dir(db)}
	if _, err := p.resolve(); err == nil {
		t.Error("sandbox.read may name the folder with the database")
	}
}

func TestTurningTheSandboxOffFreesChecksOnlyWithCommands(t *testing.T) {
	p, secret := checkLab(t)
	p.Allow.Off = true
	if _, err := p.CheckFile(templated, secret); err != nil {
		t.Errorf("commands run without the sandbox, so a check may read it too: %v", err)
	}
	p.Allow.Checks.NoCommands = true
	if _, err := p.CheckFile(templated, secret); !errors.Is(err, ErrNotAllowed) {
		t.Errorf("nobody was asked about sandbox: off in a container lab: %v", err)
	}
}

func TestAllowsEnv(t *testing.T) {
	p, _ := checkLab(t)
	p.Allow.Checks.Env = []string{"TOLD"}
	if p.AllowsEnv("TOLD") != nil || p.AllowsEnv("OTHER") == nil {
		t.Error("checks may read only the variables that people were told about")
	}
}

func TestCheckPolicyNeedsASession(t *testing.T) {
	t.Setenv(EnvVar, "")
	if _, err := CheckPolicy(context.Background()); err == nil {
		t.Error("a check without a policy ran with the sandbox on")
	}
}

func TestCheckHost(t *testing.T) {
	t.Setenv(EnvVar, "")
	local := Policy{}.CheckNetwork("192.168.64.2", "203.0.113.9", "lab.example.com")
	internet := Policy{Allow: Permissions{Internet: true}}.CheckNetwork()
	containers := Policy{Allow: Permissions{Checks: &CheckAccess{NoCommands: true}}}.CheckNetwork()
	off := Policy{Allow: Permissions{Off: true}}.CheckNetwork()
	for _, c := range []struct {
		host                             string
		local, internet, containers, off bool
	}{
		{"127.0.0.1", true, true, true, true},
		{"::1", true, true, true, true},
		{"[::1]", true, true, true, true},
		{"::ffff:127.0.0.1", true, true, true, true},
		{"0.0.0.0", true, true, true, true},
		{"localhost", true, true, true, true},
		{"web.localhost", true, true, true, true},
		{"localhost.example.com", false, true, false, true},
		{"192.168.64.2", true, true, true, true},
		{"192.168.64.3", false, true, true, true},
		{"203.0.113.9", false, true, false, true},
		{"lab.example.com", false, true, false, true},
		{"example.com", false, true, false, true},
		{"8.8.8.8", false, true, false, true},
		{"169.254.169.254", false, false, false, true},
		{"::ffff:169.254.169.254", false, false, false, true},
		{"fe80::1%en0", false, false, false, true},
		{"fd00:ec2::254", false, false, false, true},
		{"fd00:ec2::23", false, false, false, true},
		{"fd20:ce::254", false, false, false, true},
		{"100.100.100.200", false, false, false, true},
		{"metadata.google.internal", false, false, false, true},
		{"metadata.goog", false, false, false, true},
	} {
		for name, n := range map[string]struct {
			net  CheckNetwork
			want bool
		}{"local": {local, c.local}, "internet": {internet, c.internet}, "containers": {containers, c.containers}, "off": {off, c.off}} {
			if got := n.net.CheckHost(c.host); (got == nil) != n.want {
				t.Errorf("%s, %s: %v, want allowed %v", name, c.host, got, n.want)
			}
		}
	}
}

func TestCheckClientStopsRedirectsAndLookups(t *testing.T) {
	t.Setenv(EnvVar, "")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if to := r.URL.Query().Get("to"); to != "" {
			http.Redirect(w, r, to, http.StatusFound)
		}
	}))
	defer srv.Close()
	client := Policy{}.CheckNetwork().Client(5 * time.Second)
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	for _, url := range []string{srv.URL, srv.URL + "?to=/", "http://localhost:" + port, "http://web.localhost:" + port} {
		resp, err := client.Get(url)
		if err != nil {
			t.Errorf("%s: %v", url, err)
			continue
		}
		resp.Body.Close()
	}
	for _, url := range []string{srv.URL + "?to=http://example.com/", srv.URL + "?to=http://169.254.169.254/", "http://example.com/"} {
		if resp, err := client.Get(url); !errors.Is(err, ErrNotAllowed) {
			if err == nil {
				resp.Body.Close()
			}
			t.Errorf("%s: %v, want it refused", url, err)
		}
	}
}

func TestStrictMetadataBlocksEvenWhenSandboxOff(t *testing.T) {
	t.Setenv(EnvVar, "off")
	netPolicy := Policy{Allow: Permissions{Off: true}}.CheckNetwork("fd00:ec2::254", "fd20:ce::254").StrictMetadata()
	for _, host := range []string{
		"169.254.169.254",
		"::ffff:169.254.169.254",
		"fe80::1%en0",
		"fd00:ec2::254",
		"fd00:ec2::23",
		"fd20:ce::254",
		"100.100.100.200",
		"metadata.google.internal",
		"metadata.goog.",
	} {
		if err := netPolicy.CheckHost(host); !errors.Is(err, ErrNotAllowed) {
			t.Errorf("StrictMetadata().CheckHost(%q) = %v, want ErrNotAllowed", host, err)
		}
	}
	for _, host := range []string{"127.0.0.1", "example.com"} {
		if err := netPolicy.CheckHost(host); err != nil {
			t.Errorf("StrictMetadata().CheckHost(%q) = %v, want nil", host, err)
		}
	}
}

func TestCheckNetworkTransport(t *testing.T) {
	t.Setenv(EnvVar, "")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()

	tr := Policy{}.CheckNetwork().Transport(5 * time.Second)
	defer tr.CloseIdleConnections()
	if tr.DisableKeepAlives {
		t.Fatal("Transport must keep connections alive")
	}
	client := &http.Client{Transport: tr, Timeout: 5 * time.Second}
	resp, err := client.Get(srv.URL)
	if err != nil {
		t.Fatalf("GET local server: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET local server status = %d, want 200", resp.StatusCode)
	}
	if resp, err := client.Get("http://example.com/"); !errors.Is(err, ErrNotAllowed) {
		if err == nil {
			resp.Body.Close()
		}
		t.Fatalf("GET example.com: %v, want ErrNotAllowed", err)
	}
}
