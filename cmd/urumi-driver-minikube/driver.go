package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Ranjandas/urumi/internal/driver"
	"github.com/Ranjandas/urumi/internal/hostinfo"
	"github.com/Ranjandas/urumi/internal/runcmd"
	pkgdriver "github.com/Ranjandas/urumi/pkg/driver"
	"github.com/Ranjandas/urumi/pkg/version"
)

const (
	clusterPrefix   = "urumi-"
	defaultCPUs     = "2"
	defaultMemoryMB = 4096
	defaultDisk     = "20g"
)

// vmDrivers are the minikube drivers that give each attempt a virtual machine. Others are refused:
// docker and podman repeat what kind does, and none would set up Kubernetes on the person's computer.
var vmDrivers = map[string]bool{"vfkit": true, "qemu": true, "kvm2": true}

// MinikubeDriver builds a one-node Kubernetes cluster in a virtual machine for each attempt.
type MinikubeDriver struct {
	mu      sync.RWMutex
	targets map[string][]pkgdriver.TargetEndpoint
}

// NewMinikubeDriver returns a driver ready for plugin.Serve.
func NewMinikubeDriver() *MinikubeDriver {
	return &MinikubeDriver{targets: make(map[string][]pkgdriver.TargetEndpoint)}
}

func (d *MinikubeDriver) Metadata(context.Context) (pkgdriver.DriverMetadata, error) {
	return pkgdriver.DriverMetadata{
		Name:        "minikube",
		Version:     version.Version,
		Description: "Kubernetes in a virtual machine (minikube)",
		// Scenarios only run commands inside the virtual machine, so they never see the person's environment.
		Capabilities: []string{pkgdriver.CapabilityCleanEnv},
	}, nil
}

// minikubeHome is a folder of Urumi's own. minikube commands that use it can't see, change or delete
// the person's clusters. The name must end in .minikube, or minikube adds a folder to it. Keep it
// short: the sockets inside must stay under the 104 characters that macOS allows.
func minikubeHome() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".urumi", ".minikube"), nil
}

// minikubeEnv is the person's environment without their minikube settings, which could otherwise
// change the kind of cluster that a scenario gets.
func minikubeEnv(home, kubeconfig string) []string {
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "MINIKUBE_") && !strings.HasPrefix(kv, "KUBECONFIG=") {
			env = append(env, kv)
		}
	}
	return append(env,
		"MINIKUBE_HOME="+home,
		"KUBECONFIG="+kubeconfig,
		"MINIKUBE_IN_STYLE=false",
		"MINIKUBE_WANTUPDATENOTIFICATION=false",
	)
}

func runMinikube(ctx context.Context, kubeconfig string, log pkgdriver.LogSink, args ...string) (runcmd.Result, error) {
	home, err := minikubeHome()
	if err != nil {
		return runcmd.Result{}, err
	}
	if err := os.MkdirAll(home, 0o700); err != nil {
		return runcmd.Result{}, err
	}
	cmd := exec.CommandContext(ctx, "minikube", args...)
	cmd.Env = minikubeEnv(home, kubeconfig)
	return runcmd.Run(ctx, cmd, runcmd.Options{OnLine: log, Combined: log != nil})
}

var labCluster = regexp.MustCompile(`^urumi-(sess-[0-9a-f]{16}|packtest-[0-9a-f]{8})$`)

func clusterName(sessionID string) (string, error) {
	name := clusterPrefix + sessionID
	if !labCluster.MatchString(name) {
		return "", fmt.Errorf("unexpected session ID %q", sessionID)
	}
	return name, nil
}

type options struct {
	vmDriver   string
	cpus       string
	memoryMB   int
	disk       string
	kubernetes string
	copyDirs   map[string]string // folder on the machine -> folder in the pack
}

func parseOptions(cfg map[string]any) (options, error) {
	opts := options{cpus: defaultCPUs, memoryMB: defaultMemoryMB, disk: defaultDisk}
	for key, value := range cfg {
		text := strings.TrimSpace(fmt.Sprint(value))
		switch key {
		case "vmDriver":
			if !vmDrivers[text] {
				return opts, fmt.Errorf("config.vmDriver must be vfkit, qemu or kvm2, not %q", text)
			}
			opts.vmDriver = text
		case "cpus":
			opts.cpus = text
		case "memoryMB":
			if _, err := fmt.Sscan(text, &opts.memoryMB); err != nil || opts.memoryMB < 2048 {
				return opts, fmt.Errorf("config.memoryMB must be a number, at least 2048, not %q", text)
			}
		case "diskSize":
			opts.disk = text
		case "kubernetesVersion":
			opts.kubernetes = text
		case "copy":
			dirs, ok := value.(map[string]any)
			if !ok {
				return opts, errors.New("config.copy must map folders on the machine to folders in the pack")
			}
			opts.copyDirs = make(map[string]string, len(dirs))
			for to, value := range dirs {
				from, _ := value.(string)
				if !path.IsAbs(to) || path.Clean(to) == "/" {
					return opts, fmt.Errorf("config.copy: %q must be a full path on the machine", to)
				}
				// The pack's own folder holds urumi.yaml and the solutions, so it can't be copied as a whole.
				if !filepath.IsLocal(from) || filepath.Clean(from) == "." {
					return opts, fmt.Errorf("config.copy: %q must be a folder inside the pack, not %q", to, from)
				}
				opts.copyDirs[path.Clean(to)] = filepath.Clean(from)
			}
		default:
			return opts, fmt.Errorf("unknown setting config.%s", key)
		}
	}
	if opts.vmDriver == "" {
		opts.vmDriver = defaultVMDriver()
	}
	return opts, nil
}

func defaultVMDriver() string {
	if runtime.GOOS != "darwin" {
		return "kvm2"
	}
	// Both work on macOS. vfkit starts faster, so QEMU is only used when it is what the person has.
	if !onPath("vfkit") && onPath(qemuBinary()) {
		return "qemu"
	}
	return "vfkit"
}

func qemuBinary() string {
	if runtime.GOARCH == "arm64" {
		return "qemu-system-aarch64"
	}
	return "qemu-system-x86_64"
}

func onPath(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}

func (d *MinikubeDriver) Preflight(_ context.Context, cfg pkgdriver.DriverConfig) ([]pkgdriver.PreflightResult, error) {
	opts, err := parseOptions(cfg.Config)
	if err != nil {
		return nil, err
	}
	if runtime.GOOS == "windows" {
		return []pkgdriver.PreflightResult{{
			Name:    "minikube.system",
			Message: "minikube labs don't run on Windows yet",
			FixHint: "Choose another profile, or use macOS or Linux.",
		}}, nil
	}

	program := func(name, hint string) pkgdriver.PreflightResult {
		if onPath(name) {
			return pkgdriver.PreflightResult{Name: "binary:" + name, OK: true, Message: name + " found"}
		}
		return pkgdriver.PreflightResult{Name: "binary:" + name, Message: name + " is not installed", FixHint: hint}
	}
	results := []pkgdriver.PreflightResult{
		program("minikube", "Install minikube: https://minikube.sigs.k8s.io/docs/start/"),
	}
	switch opts.vmDriver {
	case "vfkit":
		results = append(results, program("vfkit", "Run brew install vfkit. It needs macOS 14 or later."))
	case "qemu":
		results = append(results, program(qemuBinary(), "Install QEMU."))
	case "kvm2":
		results = append(results, program("virsh", "Install libvirt: https://minikube.sigs.k8s.io/docs/drivers/kvm2/"), checkKVM())
	}
	return append(results, checkMemory(opts.memoryMB)), nil
}

func checkKVM() pkgdriver.PreflightResult {
	res := pkgdriver.PreflightResult{Name: "minikube.kvm", OK: true, Message: "This computer can run virtual machines"}
	f, err := os.OpenFile("/dev/kvm", os.O_RDWR, 0)
	if err != nil {
		res.OK = false
		res.Message = fmt.Sprintf("virtual machines are not available: %v", err)
		res.FixHint = "Turn on virtualization in the computer's firmware settings, and add yourself to the kvm group."
		return res
	}
	_ = f.Close()
	return res
}

func checkMemory(needMB int) pkgdriver.PreflightResult {
	res := pkgdriver.PreflightResult{Name: "minikube.memory", OK: true}
	total, err := hostinfo.TotalMemory()
	totalMB := int(total >> 20)
	switch {
	case err != nil:
		res.Warning = true
		res.Message = fmt.Sprintf("the virtual machine needs %d MB of memory, but the computer's could not be measured: %v", needMB, err)
	case totalMB < 2*needMB:
		res.Warning = true
		res.Message = fmt.Sprintf("the virtual machine takes %d MB of this computer's %d MB of memory", needMB, totalMB)
		res.FixHint = "Close other programs, or choose another profile."
	default:
		res.Message = fmt.Sprintf("%d MB of memory (the virtual machine takes %d MB)", totalMB, needMB)
	}
	return res
}

func (d *MinikubeDriver) Provision(ctx context.Context, session pkgdriver.SessionContext, cfg pkgdriver.DriverConfig, log pkgdriver.LogSink) (*pkgdriver.ProvisionResult, error) {
	if log == nil {
		log = func(string) {}
	}
	opts, err := parseOptions(cfg.Config)
	if err != nil {
		return nil, err
	}
	name, err := clusterName(session.SessionID)
	if err != nil {
		return nil, err
	}
	for _, spec := range cfg.Targets {
		if spec.Transport.Type != "ssh" {
			return nil, fmt.Errorf("target %q: the minikube driver only supports the ssh transport, not %q", spec.ID, spec.Transport.Type)
		}
	}
	if err := os.MkdirAll(session.StateDir, 0o700); err != nil {
		return nil, fmt.Errorf("create session folder: %w", err)
	}
	kubeconfig := filepath.Join(session.StateDir, "kubeconfig")

	log("[minikube] starting a virtual machine. The first time, this downloads about 800 MB.")
	args := []string{
		"start", "--profile=" + name, "--driver=" + opts.vmDriver,
		"--cpus=" + opts.cpus, fmt.Sprintf("--memory=%dmb", opts.memoryMB), "--disk-size=" + opts.disk,
		"--interactive=false",
	}
	if opts.kubernetes != "" {
		args = append(args, "--kubernetes-version="+opts.kubernetes)
	}
	if res, err := runMinikube(ctx, kubeconfig, log, args...); err != nil {
		return nil, fmt.Errorf("minikube start: %w\n%s", err, runcmd.Tail(res.Stdout))
	}

	home, err := minikubeHome()
	if err != nil {
		return nil, err
	}
	node, err := readMachine(home, name)
	if err != nil {
		return nil, err
	}

	result := &pkgdriver.ProvisionResult{
		Targets: make(map[string]pkgdriver.TargetEndpoint),
		Outputs: map[string]any{
			"cluster_name": name,
			"kubeconfig":   kubeconfig,
			"node_host":    node.Host,
			"node_port":    node.Port,
			"node_user":    node.User,
			"node_ssh_key": node.keyPath,
		},
	}
	endpoint := pkgdriver.TargetEndpoint{
		Host: node.Host,
		Metadata: map[string]any{
			"sshKeyPath":        node.keyPath,
			"sshKnownHostsFile": filepath.Join(session.StateDir, "host_keys.json"),
		},
	}
	endpoint.ID, endpoint.Transport.Type, endpoint.Transport.User, endpoint.Transport.Port = "node", "ssh", node.User, node.Port

	var list []pkgdriver.TargetEndpoint
	for _, spec := range cfg.Targets {
		ep := endpoint
		ep.ID, ep.Label, ep.Default = spec.ID, spec.Label, spec.Default
		ep.Transport, ep.Capabilities = spec.Transport, spec.Capabilities
		ep.Transport.User, ep.Transport.Port = node.User, node.Port
		result.Targets[spec.ID] = ep
		list = append(list, ep)
	}

	log("[minikube] preparing the machine")
	if err := prepareNode(ctx, endpoint, list); err != nil {
		return nil, err
	}
	for _, to := range sortedKeys(opts.copyDirs) {
		if err := copyDir(ctx, endpoint, filepath.Join(session.PackDir, opts.copyDirs[to]), to); err != nil {
			return nil, fmt.Errorf("copy %s to the machine: %w", opts.copyDirs[to], err)
		}
	}

	d.mu.Lock()
	d.targets[session.SessionID] = list
	d.mu.Unlock()
	return result, nil
}

type machine struct {
	Host    string `json:"IPAddress"`
	Port    int    `json:"SSHPort"`
	User    string `json:"SSHUser"`
	keyPath string
}

// readMachine finds out how to reach a virtual machine. "minikube ip" is not enough: with QEMU, SSH
// is on a random port of this computer.
func readMachine(home, name string) (machine, error) {
	dir := filepath.Join(home, "machines", name)
	raw, err := os.ReadFile(filepath.Join(dir, "config.json"))
	if err != nil {
		return machine{}, fmt.Errorf("read the machine's address: %w", err)
	}
	var cfg struct{ Driver machine }
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return machine{}, fmt.Errorf("read the machine's address: %w", err)
	}
	m := cfg.Driver
	if m.Host == "" || m.Port == 0 || m.User == "" {
		return machine{}, errors.New("minikube did not say how to reach the machine")
	}
	m.keyPath = filepath.Join(dir, "id_rsa")
	return m, nil
}

// prepareNode gives the machine's user a working kubectl, and the folders that the targets start in.
func prepareNode(ctx context.Context, node pkgdriver.TargetEndpoint, targets []pkgdriver.TargetEndpoint) error {
	script := `set -eu
sudo ln -sf /var/lib/minikube/binaries/*/kubectl /usr/bin/kubectl
mkdir -p ~/.kube
(umask 077; sudo cat /etc/kubernetes/admin.conf > ~/.kube/config)
`
	for _, t := range targets {
		dirs := []string{t.Transport.Workdir}
		if t.Capabilities.Editor != nil {
			dirs = append(dirs, t.Capabilities.Editor.RootPath)
		}
		for _, dir := range dirs {
			if dir != "" {
				q := quote(dir)
				script += fmt.Sprintf("[ -d %s ] || { sudo mkdir -p %s && sudo chown \"$(id -un)\" %s; }\n", q, q, q)
			}
		}
	}
	return runOnNode(ctx, node, script)
}

func runOnNode(ctx context.Context, node pkgdriver.TargetEndpoint, script string) error {
	res, err := driver.SSHExec(ctx, node, pkgdriver.ExecRequest{Cmd: script, Timeout: 2 * time.Minute})
	if err == nil && res.ExitCode != 0 {
		err = fmt.Errorf("exit code %d: %s", res.ExitCode, runcmd.Tail(res.Stderr))
	}
	if err != nil {
		return fmt.Errorf("prepare the machine: %w", err)
	}
	return nil
}

// copyDir puts a folder of the pack on the machine, owned by root.
func copyDir(ctx context.Context, node pkgdriver.TargetEndpoint, from, to string) error {
	sftp, err := driver.NewSFTPFS(node)
	if err != nil {
		return err
	}
	const staging = "/tmp/urumi-copy"
	err = filepath.WalkDir(from, func(file string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(from, file)
		if err != nil {
			return err
		}
		dest := path.Join(staging, filepath.ToSlash(rel))
		if entry.IsDir() {
			return sftp.MkdirAll(ctx, dest)
		}
		// A link could point at any file on the person's computer.
		if !entry.Type().IsRegular() {
			return fmt.Errorf("%s is not a regular file", rel)
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		data, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		return sftp.WriteFile(ctx, dest, data, uint32(info.Mode().Perm()))
	})
	if err != nil {
		return err
	}
	q := quote(to)
	return runOnNode(ctx, node, fmt.Sprintf(
		"set -eu\nsudo mkdir -p %s\nsudo cp -R %s/. %s/\nsudo chown -R root:root %s\nrm -rf %s\n", q, staging, q, q, staging))
}

func quote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func (d *MinikubeDriver) Status(ctx context.Context, session pkgdriver.SessionContext) (*pkgdriver.EnvironmentStatus, error) {
	name, err := clusterName(session.SessionID)
	if err != nil {
		return nil, err
	}
	// The command fails when anything is stopped, so only its output counts.
	res, err := runMinikube(ctx, "", nil, "status", "--profile="+name, "--output=json")
	var st struct{ Host, APIServer string }
	_ = json.Unmarshal([]byte(res.Stdout), &st)
	switch {
	case st.Host == "Running" && st.APIServer == "Running":
		return &pkgdriver.EnvironmentStatus{Ready: true, Phase: "ready", Message: "the cluster is running"}, nil
	case st.Host == "Running":
		// A scenario can ask for a broken cluster, so the lab is still usable.
		return &pkgdriver.EnvironmentStatus{Ready: true, Phase: "degraded", Message: "the machine is running, but Kubernetes is not"}, nil
	case st.Host != "":
		return &pkgdriver.EnvironmentStatus{Phase: "stopped", Message: "the machine is " + strings.ToLower(st.Host)}, nil
	case errors.Is(err, exec.ErrNotFound) || ctx.Err() != nil:
		return &pkgdriver.EnvironmentStatus{Phase: "unknown", Message: err.Error()}, nil
	default:
		return &pkgdriver.EnvironmentStatus{Phase: "stopped", Message: "the cluster does not exist"}, nil
	}
}

func (d *MinikubeDriver) Targets(_ context.Context, session pkgdriver.SessionContext) ([]pkgdriver.TargetEndpoint, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	list, ok := d.targets[session.SessionID]
	if !ok {
		return nil, fmt.Errorf("session %q is not known to the minikube driver", session.SessionID)
	}
	return append([]pkgdriver.TargetEndpoint(nil), list...), nil
}

func (d *MinikubeDriver) Exec(ctx context.Context, target pkgdriver.TargetEndpoint, req pkgdriver.ExecRequest) (*pkgdriver.ExecResult, error) {
	return driver.SSHExec(ctx, target, req)
}

func (d *MinikubeDriver) OpenPTY(ctx context.Context, target pkgdriver.TargetEndpoint, opts pkgdriver.PTYOptions) (pkgdriver.PTYSession, error) {
	if len(opts.Shell) == 0 {
		opts.Shell = target.Transport.Shell
	}
	if len(opts.Shell) == 0 {
		opts.Shell = []string{"/bin/bash"}
	}
	if opts.Workdir == "" {
		opts.Workdir = target.Transport.Workdir
	}
	if opts.Workdir != "" {
		quoted := make([]string, len(opts.Shell))
		for i, arg := range opts.Shell {
			quoted[i] = quote(arg)
		}
		opts.Shell = []string{"cd", quote(opts.Workdir), "&&", "exec"}
		opts.Shell = append(opts.Shell, quoted...)
	}
	return driver.SSHOpenPTY(ctx, target, opts)
}

func (d *MinikubeDriver) FileSystem(_ context.Context, target pkgdriver.TargetEndpoint) (pkgdriver.TargetFS, error) {
	return driver.NewSFTPFS(target)
}

func (d *MinikubeDriver) Teardown(ctx context.Context, session pkgdriver.SessionContext, log pkgdriver.LogSink) error {
	if log == nil {
		log = func(string) {}
	}
	name, err := clusterName(session.SessionID)
	if err != nil {
		return err
	}
	home, err := minikubeHome()
	if err != nil {
		return err
	}
	left := leftovers(home, name)
	if len(left) == 0 {
		return nil // the start failed before it made anything, or the lab is already gone
	}
	log("[minikube] deleting " + name)
	if res, err := runMinikube(ctx, filepath.Join(session.StateDir, "kubeconfig"), log, "delete", "--profile="+name); err != nil {
		return fmt.Errorf("minikube delete: %w\n%s", err, runcmd.Tail(res.Stdout))
	}
	if left := leftovers(home, name); len(left) > 0 {
		return fmt.Errorf("minikube said it deleted %s, but %s is still there", name, strings.Join(left, " and "))
	}
	d.mu.Lock()
	delete(d.targets, session.SessionID)
	d.mu.Unlock()
	return nil
}

func leftovers(home, name string) []string {
	var left []string
	for _, kind := range []string{"machines", "profiles"} {
		dir := filepath.Join(home, kind, name)
		if _, err := os.Stat(dir); err == nil {
			left = append(left, dir)
		}
	}
	return left
}

// DiscoverOrphans lists the clusters in Urumi's own minikube folder. Another running copy of Urumi may
// be using one, so each is marked as unverified: cleanup then only removes labs in its own database.
func (d *MinikubeDriver) DiscoverOrphans(context.Context) ([]pkgdriver.OrphanResource, error) {
	home, err := minikubeHome()
	if err != nil {
		return nil, err
	}
	var found []pkgdriver.OrphanResource
	seen := map[string]bool{}
	for _, kind := range []string{"machines", "profiles"} {
		entries, err := os.ReadDir(filepath.Join(home, kind))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		for _, e := range entries {
			if seen[e.Name()] || !labCluster.MatchString(e.Name()) {
				continue
			}
			seen[e.Name()] = true
			found = append(found, pkgdriver.OrphanResource{
				Driver:     "minikube",
				SessionID:  strings.TrimPrefix(e.Name(), clusterPrefix),
				ID:         e.Name(),
				Kind:       "minikube-cluster",
				Name:       e.Name(),
				Unverified: true,
			})
		}
	}
	return found, nil
}
