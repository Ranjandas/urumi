package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/Ranjandas/urumi/internal/driver"
	"github.com/Ranjandas/urumi/internal/terminal"
	pkgdriver "github.com/Ranjandas/urumi/pkg/driver"
	"github.com/Ranjandas/urumi/pkg/version"
)

type kindSessionState struct {
	ClusterName string
	Kubeconfig  string
	Container   string
	Targets     []pkgdriver.TargetEndpoint
}

// KindDriver implements pkgdriver.Driver for local Kubernetes-in-Docker (kind) scenario clusters.
type KindDriver struct {
	mu       sync.RWMutex
	sessions map[string]kindSessionState
}

// NewKindDriver constructs a kind driver instance ready for plugin.Serve.
func NewKindDriver() *KindDriver {
	return &KindDriver{
		sessions: make(map[string]kindSessionState),
	}
}

func (d *KindDriver) Metadata(_ context.Context) (pkgdriver.DriverMetadata, error) {
	return pkgdriver.DriverMetadata{
		Name:        "kind",
		Version:     version.Version,
		Builtin:     false,
		Description: "Kubernetes-in-Docker (kind) external driver plugin",
	}, nil
}

func (d *KindDriver) Preflight(ctx context.Context, _ pkgdriver.DriverConfig) ([]pkgdriver.PreflightResult, error) {
	var results []pkgdriver.PreflightResult

	if _, err := exec.LookPath("docker"); err != nil {
		results = append(results, pkgdriver.PreflightResult{
			Name:    "binary:docker",
			OK:      false,
			Message: "docker binary not found in PATH",
			FixHint: "Install Docker Desktop or Docker Engine and ensure docker is running.",
		})
	} else {
		cmd := exec.CommandContext(ctx, "docker", "info")
		if err := cmd.Run(); err != nil {
			results = append(results, pkgdriver.PreflightResult{
				Name:    "docker:daemon",
				OK:      false,
				Message: fmt.Sprintf("docker daemon unreachable: %v", err),
				FixHint: "Start the Docker daemon cleanly before launching kind labs.",
			})
		} else {
			results = append(results, pkgdriver.PreflightResult{
				Name:    "docker:daemon",
				OK:      true,
				Message: "Docker daemon is reachable",
			})
		}
	}

	if _, err := exec.LookPath("kind"); err != nil {
		results = append(results, pkgdriver.PreflightResult{
			Name:    "binary:kind",
			OK:      false,
			Message: "kind binary not found in PATH",
			FixHint: "Install kind (e.g. brew install kind or go install sigs.k8s.io/kind@latest).",
		})
	} else {
		results = append(results, pkgdriver.PreflightResult{
			Name:    "binary:kind",
			OK:      true,
			Message: "kind CLI found",
		})
	}

	return results, nil
}

// ClusterName returns a deterministic kind cluster name scoped to an Urumi session.
func ClusterName(sessionID string) string {
	san := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			return r
		case r >= 'A' && r <= 'Z':
			return r + ('a' - 'A')
		case r == '-', r == '_':
			return '-'
		default:
			return -1
		}
	}, sessionID)
	san = strings.Trim(san, "-")
	if san == "" {
		san = "default"
	}
	if len(san) > 40 {
		san = san[:40]
	}
	return "urumi-" + san
}

func (d *KindDriver) Provision(ctx context.Context, session pkgdriver.SessionContext, cfg pkgdriver.DriverConfig, log pkgdriver.LogSink) (*pkgdriver.ProvisionResult, error) {
	if err := os.MkdirAll(session.StateDir, 0o700); err != nil {
		return nil, fmt.Errorf("create session state dir: %w", err)
	}
	if err := os.Chmod(session.StateDir, 0o700); err != nil {
		return nil, fmt.Errorf("chmod session state dir: %w", err)
	}
	clusterName := ClusterName(session.SessionID)
	kubeconfigPath := filepath.Join(session.StateDir, "kubeconfig")
	containerName := clusterName + "-control-plane"

	args := []string{"create", "cluster", "--name", clusterName, "--kubeconfig", kubeconfigPath}
	if cfgFile, _ := stringConfig(cfg.Config, "config", "file"); cfgFile != "" {
		if !filepath.IsAbs(cfgFile) && session.PackDir != "" {
			cfgFile = filepath.Join(session.PackDir, cfgFile)
		}
		args = append(args, "--config", cfgFile)
	}
	if img, _ := stringConfig(cfg.Config, "image"); img != "" {
		args = append(args, "--image", img)
	}
	if waitDur, _ := stringConfig(cfg.Config, "wait"); waitDur != "" {
		args = append(args, "--wait", waitDur)
	}

	if log != nil {
		log(fmt.Sprintf("[kind] creating cluster %s", clusterName))
	}
	if err := runStreamed(ctx, session.PackDir, log, "kind", args...); err != nil {
		return nil, fmt.Errorf("kind create cluster failed: %w", err)
	}
	if err := os.Chmod(kubeconfigPath, 0o600); err != nil {
		return nil, fmt.Errorf("chmod kubeconfig: %w", err)
	}

	res := &pkgdriver.ProvisionResult{
		Targets: make(map[string]pkgdriver.TargetEndpoint),
		Outputs: map[string]any{
			"cluster_name":            clusterName,
			"kubeconfig":              kubeconfigPath,
			"kubectl_context":         "kind-" + clusterName,
			"control_plane_container": containerName,
		},
	}

	var targetList []pkgdriver.TargetEndpoint
	for _, spec := range cfg.Targets {
		ep := pkgdriver.TargetEndpoint{
			ID:           spec.ID,
			Label:        spec.Label,
			Default:      spec.Default,
			Host:         "127.0.0.1",
			Transport:    spec.Transport,
			Capabilities: spec.Capabilities,
			Metadata: map[string]any{
				"cluster_name":            clusterName,
				"kubeconfig":              kubeconfigPath,
				"kubectl_context":         "kind-" + clusterName,
				"control_plane_container": containerName,
			},
		}
		if spec.Transport.Type == "docker-exec" {
			targetContainer := containerName
			if spec.Transport.Service != "" && spec.Transport.Service != "control-plane" {
				targetContainer = clusterName + "-" + spec.Transport.Service
			}
			ep.Host = targetContainer
			ep.Metadata["container"] = targetContainer
		}
		res.Targets[spec.ID] = ep
		targetList = append(targetList, ep)
	}

	d.mu.Lock()
	d.sessions[session.SessionID] = kindSessionState{
		ClusterName: clusterName,
		Kubeconfig:  kubeconfigPath,
		Container:   containerName,
		Targets:     targetList,
	}
	d.mu.Unlock()

	return res, nil
}

func (d *KindDriver) Status(ctx context.Context, session pkgdriver.SessionContext) (*pkgdriver.EnvironmentStatus, error) {
	clusterName := ClusterName(session.SessionID)
	d.mu.RLock()
	st, ok := d.sessions[session.SessionID]
	d.mu.RUnlock()
	if ok && st.ClusterName != "" {
		clusterName = st.ClusterName
	}

	out, err := exec.CommandContext(ctx, "kind", "get", "clusters").CombinedOutput()
	if err != nil {
		return &pkgdriver.EnvironmentStatus{
			Ready:   false,
			Phase:   "degraded",
			Message: fmt.Sprintf("kind get clusters failed: %v", err),
		}, nil
	}
	clusters := ParseKindClusters(string(out))
	for _, c := range clusters {
		if c == clusterName {
			return &pkgdriver.EnvironmentStatus{
				Ready:   true,
				Phase:   "ready",
				Message: fmt.Sprintf("kind cluster %s running", clusterName),
			}, nil
		}
	}
	return &pkgdriver.EnvironmentStatus{
		Ready:   false,
		Phase:   "stopped",
		Message: fmt.Sprintf("kind cluster %s not found", clusterName),
	}, nil
}

func (d *KindDriver) Targets(_ context.Context, session pkgdriver.SessionContext) ([]pkgdriver.TargetEndpoint, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	st, ok := d.sessions[session.SessionID]
	if !ok {
		return nil, fmt.Errorf("session %q not found in kind driver", session.SessionID)
	}
	out := make([]pkgdriver.TargetEndpoint, len(st.Targets))
	copy(out, st.Targets)
	return out, nil
}

func (d *KindDriver) Exec(ctx context.Context, target pkgdriver.TargetEndpoint, req pkgdriver.ExecRequest) (*pkgdriver.ExecResult, error) {
	execCtx := ctx
	if req.Timeout > 0 {
		var cancel context.CancelFunc
		execCtx, cancel = context.WithTimeout(ctx, req.Timeout)
		defer cancel()
	}

	env := injectKubeconfigEnv(target, req.Env)
	workdir := req.Workdir
	if workdir == "" {
		workdir = target.Transport.Workdir
	}

	var cmd *exec.Cmd
	if target.Transport.Type == "docker-exec" {
		container, _ := target.Metadata["container"].(string)
		if container == "" {
			return nil, errors.New("docker-exec kind target missing container metadata")
		}
		args := []string{"exec"}
		if workdir != "" {
			args = append(args, "-w", workdir)
		}
		dockerEnv, err := driver.NewDockerExecEnv(env)
		if err != nil {
			return nil, err
		}
		defer dockerEnv.Close()
		args = append(args, dockerEnv.Flags()...)
		args = append(args, container)
		if len(req.Args) > 0 {
			args = append(args, req.Cmd)
			args = append(args, req.Args...)
		} else {
			args = append(args, "sh", "-c", req.Cmd)
		}
		cmd = exec.CommandContext(execCtx, "docker", args...)
		dockerEnv.Apply(cmd)
	} else {
		if len(req.Args) > 0 {
			cmd = exec.CommandContext(execCtx, req.Cmd, req.Args...)
		} else {
			cmd = exec.CommandContext(execCtx, "sh", "-c", req.Cmd)
		}
		if workdir != "" {
			cmd.Dir = workdir
		}
		if len(env) > 0 {
			cmd.Env = mergeProcessEnv(os.Environ(), env)
		}
	}

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	exitCode := 0
	if err != nil {
		if execCtx.Err() != nil {
			return &pkgdriver.ExecResult{
				Stdout:   stdout.String(),
				Stderr:   stderr.String(),
				ExitCode: 1,
			}, execCtx.Err()
		}
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			exitCode = exitErr.ExitCode()
			if target.Transport.Type == "docker-exec" && exitCode == 125 {
				msg := strings.TrimSpace(stderr.String())
				if msg == "" {
					msg = fmt.Sprintf("docker exec failed (exit %d)", exitCode)
				}
				return &pkgdriver.ExecResult{
					Stdout:   stdout.String(),
					Stderr:   stderr.String(),
					ExitCode: exitCode,
				}, errors.New(msg)
			}
			err = nil
		}
	}
	return &pkgdriver.ExecResult{
		Stdout:   stdout.String(),
		Stderr:   stderr.String(),
		ExitCode: exitCode,
	}, err
}

func (d *KindDriver) OpenPTY(ctx context.Context, target pkgdriver.TargetEndpoint, opts pkgdriver.PTYOptions) (pkgdriver.PTYSession, error) {
	shell := opts.Shell
	if len(shell) == 0 {
		shell = target.Transport.Shell
	}
	env := injectKubeconfigEnv(target, opts.Env)
	workdir := opts.Workdir
	if workdir == "" {
		workdir = target.Transport.Workdir
	}

	var cmd *exec.Cmd
	dockerEnv := &driver.DockerExecEnv{}
	if target.Transport.Type == "docker-exec" {
		container, _ := target.Metadata["container"].(string)
		if container == "" {
			return nil, errors.New("docker-exec kind target missing container metadata")
		}
		args := []string{"exec", "-it"}
		if workdir != "" {
			args = append(args, "-w", workdir)
		}
		var err error
		dockerEnv, err = driver.NewDockerExecEnv(env)
		if err != nil {
			return nil, err
		}
		args = append(args, dockerEnv.Flags()...)
		args = append(args, container)
		if len(shell) == 0 {
			shell = []string{"/bin/sh"}
		}
		args = append(args, shell...)
		cmd = exec.Command("docker", args...)
		dockerEnv.Apply(cmd)
	} else {
		shell = terminal.HostShell(shell)
		cmd = exec.Command(shell[0], shell[1:]...)
		if workdir != "" {
			cmd.Dir = workdir
		}
		procEnv := mergeProcessEnv(os.Environ(), env)
		procEnv = append(procEnv, "TERM=xterm-256color")
		cmd.Env = procEnv
	}

	sess, err := terminal.Start(ctx, cmd, opts.Rows, opts.Cols)
	if err != nil {
		dockerEnv.Close()
		return nil, fmt.Errorf("start kind pty: %w", err)
	}
	go func() {
		_ = sess.Wait()
		dockerEnv.Close()
	}()
	return sess, nil
}

func (d *KindDriver) FileSystem(_ context.Context, target pkgdriver.TargetEndpoint) (pkgdriver.TargetFS, error) {
	if target.Transport.Type == "docker-exec" {
		container, _ := target.Metadata["container"].(string)
		if container == "" {
			return nil, errors.New("docker-exec kind target missing container metadata")
		}
		root := "/"
		if target.Capabilities.Editor != nil && target.Capabilities.Editor.RootPath != "" {
			root = target.Capabilities.Editor.RootPath
		}
		return driver.NewContainerFS(container, root), nil
	}

	root := "/"
	if target.Capabilities.Editor != nil && target.Capabilities.Editor.RootPath != "" {
		root = target.Capabilities.Editor.RootPath
	} else if kc, ok := target.Metadata["kubeconfig"].(string); ok && kc != "" {
		root = filepath.Dir(kc)
	}
	return &kindLocalFS{root: root}, nil
}

func (d *KindDriver) Teardown(ctx context.Context, session pkgdriver.SessionContext, log pkgdriver.LogSink) error {
	clusterName := ClusterName(session.SessionID)
	kubeconfigPath := ""
	d.mu.RLock()
	st, ok := d.sessions[session.SessionID]
	d.mu.RUnlock()
	if ok {
		if st.ClusterName != "" {
			clusterName = st.ClusterName
		}
		kubeconfigPath = st.Kubeconfig
	}

	if log != nil {
		log(fmt.Sprintf("[kind] deleting cluster %s", clusterName))
	}
	if err := runStreamed(ctx, "", log, "kind", "delete", "cluster", "--name", clusterName); err != nil {
		return fmt.Errorf("kind delete cluster failed: %w", err)
	}
	if kubeconfigPath != "" {
		_ = os.Remove(kubeconfigPath)
	}
	d.mu.Lock()
	delete(d.sessions, session.SessionID)
	d.mu.Unlock()
	return nil
}

func (d *KindDriver) DiscoverOrphans(ctx context.Context) ([]pkgdriver.OrphanResource, error) {
	if _, err := exec.LookPath("kind"); err != nil {
		return nil, nil
	}
	out, err := exec.CommandContext(ctx, "kind", "get", "clusters").CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("kind get clusters: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return ParseOrphanClusters(string(out)), nil
}

// ParseKindClusters extracts non-empty cluster names from `kind get clusters` output.
func ParseKindClusters(raw string) []string {
	var clusters []string
	for _, line := range strings.Split(raw, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			clusters = append(clusters, trimmed)
		}
	}
	return clusters
}

var labCluster = regexp.MustCompile(`^urumi-(sess-[0-9a-f]{16}|packtest-[0-9a-f]{8})$`)

// ParseOrphanClusters finds clusters named like an Urumi lab in `kind get clusters` output. Kind
// clusters have no labels, so ownership cannot be verified here.
func ParseOrphanClusters(raw string) []pkgdriver.OrphanResource {
	var orphans []pkgdriver.OrphanResource
	for _, name := range ParseKindClusters(raw) {
		if !labCluster.MatchString(name) {
			continue
		}
		orphans = append(orphans, pkgdriver.OrphanResource{
			Driver:     "kind",
			SessionID:  strings.TrimPrefix(name, "urumi-"),
			ID:         name,
			Kind:       "kind-cluster",
			Name:       name,
			Unverified: true,
		})
	}
	return orphans
}

func injectKubeconfigEnv(target pkgdriver.TargetEndpoint, base map[string]string) map[string]string {
	out := make(map[string]string, len(base)+1)
	for k, v := range base {
		out[k] = v
	}
	if _, hasKC := out["KUBECONFIG"]; !hasKC && target.Transport.Type != "docker-exec" {
		if kc, ok := target.Metadata["kubeconfig"].(string); ok && kc != "" {
			out["KUBECONFIG"] = kc
		}
	}
	return out
}

func mergeProcessEnv(base []string, overrides map[string]string) []string {
	envMap := make(map[string]string, len(base)+len(overrides))
	for _, kv := range base {
		if k, v, ok := strings.Cut(kv, "="); ok {
			envMap[k] = v
		}
	}
	for k, v := range overrides {
		envMap[k] = v
	}
	res := make([]string, 0, len(envMap))
	for k, v := range envMap {
		res = append(res, k+"="+v)
	}
	return res
}

func stringConfig(m map[string]any, keys ...string) (string, bool) {
	for _, key := range keys {
		if v, ok := m[key].(string); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v), true
		}
	}
	return "", false
}

func runStreamed(ctx context.Context, dir string, log pkgdriver.LogSink, bin string, args ...string) error {
	cmd := exec.CommandContext(ctx, bin, args...)
	if dir != "" {
		cmd.Dir = dir
	}
	pr, pw := io.Pipe()
	cmd.Stdout = pw
	cmd.Stderr = pw

	if err := cmd.Start(); err != nil {
		_ = pr.Close()
		_ = pw.Close()
		return err
	}

	var tail bytes.Buffer
	var readWG sync.WaitGroup
	readWG.Add(1)
	go func() {
		defer readWG.Done()
		sc := bufio.NewScanner(pr)
		sc.Buffer(nil, 4*1024*1024)
		for sc.Scan() {
			line := sc.Text()
			if log != nil {
				log(line)
			}
			tail.WriteString(line)
			tail.WriteByte('\n')
		}
		_, _ = io.Copy(io.Discard, pr) // so that the command can finish after a line that is too long
	}()

	waitErr := cmd.Wait()
	_ = pw.Close()
	readWG.Wait()
	_ = pr.Close()

	if waitErr != nil {
		msg := strings.TrimSpace(tail.String())
		if msg != "" {
			return fmt.Errorf("%w: %s", waitErr, msg)
		}
		return waitErr
	}
	return nil
}

type kindLocalFS struct {
	root string
}

func (f *kindLocalFS) resolve(rel string) (string, error) {
	cleaned := filepath.Clean("/" + strings.TrimPrefix(rel, "/"))
	target := filepath.Join(f.root, cleaned)
	absRoot, err := filepath.Abs(f.root)
	if err != nil {
		return "", err
	}
	absTarget, err := filepath.Abs(target)
	if err != nil {
		return "", err
	}
	if absTarget != absRoot && !strings.HasPrefix(absTarget, absRoot+string(filepath.Separator)) {
		return "", fmt.Errorf("path escapes root jail: %s", rel)
	}
	return absTarget, nil
}

func (f *kindLocalFS) List(_ context.Context, path string) ([]pkgdriver.FileEntry, error) {
	full, err := f.resolve(path)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(full)
	if err != nil {
		return nil, err
	}
	out := make([]pkgdriver.FileEntry, 0, len(entries))
	for _, entry := range entries {
		info, iErr := entry.Info()
		if iErr != nil {
			continue
		}
		out = append(out, pkgdriver.FileEntry{
			Name:  entry.Name(),
			Path:  filepath.ToSlash(filepath.Join("/", strings.TrimPrefix(path, "/"), entry.Name())),
			IsDir: entry.IsDir(),
			Size:  info.Size(),
			Mode:  info.Mode().String(),
			ModAt: info.ModTime(),
		})
	}
	return out, nil
}

func (f *kindLocalFS) Stat(_ context.Context, path string) (*pkgdriver.FileStat, error) {
	full, err := f.resolve(path)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(full)
	if err != nil {
		return nil, err
	}
	return &pkgdriver.FileStat{
		Path:  path,
		IsDir: info.IsDir(),
		Size:  info.Size(),
		Mode:  info.Mode().String(),
		ModAt: info.ModTime(),
	}, nil
}

func (f *kindLocalFS) ReadFile(_ context.Context, path string) ([]byte, error) {
	full, err := f.resolve(path)
	if err != nil {
		return nil, err
	}
	return os.ReadFile(full)
}

func (f *kindLocalFS) WriteFile(_ context.Context, path string, data []byte, perm uint32) error {
	full, err := f.resolve(path)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return err
	}
	if perm == 0 {
		perm = 0o644
	}
	return os.WriteFile(full, data, os.FileMode(perm))
}

func (f *kindLocalFS) MkdirAll(_ context.Context, path string) error {
	full, err := f.resolve(path)
	if err != nil {
		return err
	}
	return os.MkdirAll(full, 0o755)
}
