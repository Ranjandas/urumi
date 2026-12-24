package driver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Ranjandas/urumi/internal/runcmd"
	"github.com/Ranjandas/urumi/internal/terminal"
	"github.com/Ranjandas/urumi/pkg/driver"
)

const composeProjectPrefix = "urumi-"

// Every container, volume and network of a lab carries these labels. Cleanup trusts only them: a
// project name proves nothing, because Compose names projects after their folder.
const (
	labelManaged  = "urumi.managed"
	labelSession  = "urumi.session"
	labelInstance = "urumi.instance"
)

// composeGrace lets a cancelled docker compose finish what it is doing.
const composeGrace = 10 * time.Second

type composeSession struct {
	Session     driver.SessionContext
	ProjectName string
	ComposeFile string
	Targets     []driver.TargetEndpoint
}

// ComposeDriver provisions multi-container lab topologies using `docker compose`.
type ComposeDriver struct {
	instance string
	mu       sync.RWMutex
	sessions map[string]composeSession
}

// NewComposeDriver constructs a built-in docker-compose driver that owns the labs of dataDir.
func NewComposeDriver(dataDir string) *ComposeDriver {
	return &ComposeDriver{
		instance: InstanceID(dataDir),
		sessions: make(map[string]composeSession),
	}
}

// ComposeProjectName returns the isolated Docker Compose project name for a session.
func ComposeProjectName(sessionID string) string {
	safe := strings.ToLower(strings.TrimSpace(sessionID))
	safe = strings.ReplaceAll(safe, "_", "-")
	return composeProjectPrefix + safe
}

func (d *ComposeDriver) Metadata(_ context.Context) (driver.DriverMetadata, error) {
	return driver.DriverMetadata{
		Name:         "docker-compose",
		Version:      "1.0.0",
		Builtin:      true,
		Description:  "Docker Compose multi-container lab driver",
		Capabilities: []string{driver.CapabilityCleanEnv},
	}, nil
}

func (d *ComposeDriver) Preflight(ctx context.Context, _ driver.DriverConfig) ([]driver.PreflightResult, error) {
	var res []driver.PreflightResult

	dockerPath, err := exec.LookPath("docker")
	if err != nil {
		return []driver.PreflightResult{{
			Name:    "docker",
			OK:      false,
			Message: "docker binary not found in PATH",
			FixHint: "Install Docker Desktop, OrbStack, or Docker Engine and retry.",
		}}, nil
	}
	res = append(res, driver.PreflightResult{Name: "docker", OK: true, Message: dockerPath})

	infoErr := exec.CommandContext(ctx, "docker", "info").Run()
	if infoErr != nil {
		res = append(res, driver.PreflightResult{
			Name:    "docker.daemon",
			OK:      false,
			Message: "Docker daemon is not reachable",
			FixHint: "Start Docker daemon (`open -a Docker` or `systemctl start docker`).",
		})
	} else {
		res = append(res, driver.PreflightResult{Name: "docker.daemon", OK: true, Message: "daemon reachable"})
	}

	composeErr := exec.CommandContext(ctx, "docker", "compose", "version").Run()
	if composeErr != nil {
		res = append(res, driver.PreflightResult{
			Name:    "docker.compose",
			OK:      false,
			Message: "docker compose plugin not available",
			FixHint: "Install Docker Compose v2 plugin.",
		})
	} else {
		res = append(res, driver.PreflightResult{Name: "docker.compose", OK: true, Message: "compose v2 ready"})
	}
	return res, nil
}

func (d *ComposeDriver) Provision(ctx context.Context, session driver.SessionContext, cfg driver.DriverConfig, log driver.LogSink) (*driver.ProvisionResult, error) {
	relFile, _ := cfg.Config["file"].(string)
	if strings.TrimSpace(relFile) == "" {
		return nil, fmt.Errorf("docker-compose driver requires config.file")
	}
	absPack, err := filepath.Abs(session.PackDir)
	if err != nil {
		return nil, err
	}
	composeFile := filepath.Clean(filepath.Join(absPack, relFile))
	rel, err := filepath.Rel(absPack, composeFile)
	if err != nil || strings.HasPrefix(rel, "..") {
		return nil, fmt.Errorf("compose file %q escapes pack dir", relFile)
	}

	project := ComposeProjectName(session.SessionID)
	compose := func(onLine func(string), args ...string) (runcmd.Result, error) {
		return runDocker(ctx, session, absPack, onLine, append([]string{"compose", "-p", project}, args...)...)
	}
	overrideFile, err := d.writeLabelOverride(session, compose, composeFile)
	if err != nil {
		return nil, err
	}
	defer os.Remove(overrideFile)

	args := []string{"-f", composeFile, "-f", overrideFile, "up", "-d"}
	if buildFlag, ok := cfg.Config["build"].(bool); ok && buildFlag {
		args = append(args, "--build")
	}
	if pullPolicy, ok := cfg.Config["pullPolicy"].(string); ok && pullPolicy != "" {
		args = append(args, "--pull", pullPolicy)
	}

	d.mu.Lock()
	d.sessions[session.SessionID] = composeSession{
		Session:     session,
		ProjectName: project,
		ComposeFile: composeFile,
	}
	d.mu.Unlock()

	if log != nil {
		log(fmt.Sprintf("[docker-compose] provisioning project %s", project))
	}
	if out, err := compose(log, args...); err != nil {
		return nil, fmt.Errorf("docker compose up failed: %w (%s)", err, runcmd.Tail(out.Stderr))
	}

	ps, err := compose(nil, "-f", composeFile, "ps", "--format", "json")
	if err != nil {
		return nil, fmt.Errorf("docker compose ps failed: %w (%s)", err, runcmd.Tail(ps.Stderr))
	}
	services := parseComposePS(ps.Stdout)

	res := &driver.ProvisionResult{
		Targets: make(map[string]driver.TargetEndpoint, len(cfg.Targets)),
		Outputs: make(map[string]any),
	}
	var targetList []driver.TargetEndpoint

	for _, spec := range cfg.Targets {
		svcName := spec.Transport.Service
		if svcName == "" {
			svcName = spec.ID
		}
		psInfo := services[svcName]
		containerName := psInfo.Name
		if containerName == "" {
			containerName = project + "-" + svcName + "-1"
		}

		ports := make(map[string]int)
		urls := make(map[string]string)
		publicHost := ""
		if spec.Transport.Port > 0 {
			ports["default"] = spec.Transport.Port
			path := spec.Transport.Path
			if path == "" {
				path = "/"
			}
			hostPort := 0
			if port, portErr := compose(nil, "-f", composeFile, "port", svcName, strconv.Itoa(spec.Transport.Port)); portErr == nil {
				hostPort = parseComposePortOutput(port.Stdout)
			}
			if hostPort > 0 {
				ports["host"] = hostPort
				publicHost = "127.0.0.1"
				hostURL := fmt.Sprintf("http://127.0.0.1:%d%s", hostPort, path)
				urls["web"] = hostURL
				outPrefix := sanitizeOutputKey(spec.ID)
				res.Outputs[outPrefix+"_port"] = hostPort
				res.Outputs[outPrefix+"_url"] = hostURL
			} else if spec.Transport.Type == "http-proxy" {
				urls["web"] = fmt.Sprintf("http://%s:%d%s", svcName, spec.Transport.Port, path)
			}
		}

		ep := driver.TargetEndpoint{
			ID:           spec.ID,
			Label:        spec.Label,
			Default:      spec.Default,
			Host:         svcName,
			PublicHost:   publicHost,
			Ports:        ports,
			URLs:         urls,
			Transport:    spec.Transport,
			Capabilities: spec.Capabilities,
			Metadata: map[string]any{
				"project":       project,
				"service":       svcName,
				"containerName": containerName,
				"containerId":   psInfo.ID,
				"state":         psInfo.State,
			},
		}
		res.Targets[spec.ID] = ep
		targetList = append(targetList, ep)
	}

	res.Outputs["compose_project"] = project

	d.mu.Lock()
	d.sessions[session.SessionID] = composeSession{
		Session:     session,
		ProjectName: project,
		ComposeFile: composeFile,
		Targets:     targetList,
	}
	d.mu.Unlock()

	return res, nil
}

func (d *ComposeDriver) Status(ctx context.Context, session driver.SessionContext) (*driver.EnvironmentStatus, error) {
	d.mu.RLock()
	cs, ok := d.sessions[session.SessionID]
	d.mu.RUnlock()
	if !ok {
		return &driver.EnvironmentStatus{Ready: false, Phase: "unknown", Message: "session not active"}, nil
	}
	ps, err := runDocker(ctx, session, session.PackDir, nil, "compose", "-p", cs.ProjectName, "-f", cs.ComposeFile, "ps", "--format", "json")
	if err != nil {
		return &driver.EnvironmentStatus{Ready: false, Phase: "error", Message: err.Error()}, nil
	}
	svcs := parseComposePS(ps.Stdout)
	targetStates := make(map[string]string, len(svcs))
	ready := len(svcs) > 0
	for k, v := range svcs {
		targetStates[k] = v.State
		if !strings.EqualFold(v.State, "running") {
			ready = false
		}
	}
	phase := "ready"
	if !ready {
		phase = "starting"
	}
	return &driver.EnvironmentStatus{Ready: ready, Phase: phase, Targets: targetStates}, nil
}

func (d *ComposeDriver) Targets(_ context.Context, session driver.SessionContext) ([]driver.TargetEndpoint, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	cs, ok := d.sessions[session.SessionID]
	if !ok {
		return nil, fmt.Errorf("session %q not found in docker-compose driver", session.SessionID)
	}
	out := make([]driver.TargetEndpoint, len(cs.Targets))
	copy(out, cs.Targets)
	return out, nil
}

func (d *ComposeDriver) Exec(ctx context.Context, target driver.TargetEndpoint, req driver.ExecRequest) (*driver.ExecResult, error) {
	container, err := containerNameFromTarget(target)
	if err != nil {
		return nil, err
	}
	execCtx := ctx
	if req.Timeout > 0 {
		var cancel context.CancelFunc
		execCtx, cancel = context.WithTimeout(ctx, req.Timeout)
		defer cancel()
	}

	args := []string{"exec"}
	workdir := req.Workdir
	if workdir == "" {
		workdir = target.Transport.Workdir
	}
	if workdir != "" {
		args = append(args, "-w", workdir)
	}
	env, err := NewDockerExecEnv(req.Env)
	if err != nil {
		return nil, err
	}
	defer env.Close()
	args = append(args, env.Flags()...)
	args = append(args, container)
	if len(req.Args) > 0 {
		args = append(args, req.Cmd)
		args = append(args, req.Args...)
	} else {
		args = append(args, "sh", "-c", req.Cmd)
	}

	cmd := exec.CommandContext(execCtx, "docker", args...)
	env.Apply(cmd)
	res, err := execResult(runcmd.Run(execCtx, cmd, runcmd.Options{}))
	if err == nil && res.ExitCode == 125 {
		msg := strings.TrimSpace(res.Stderr)
		if msg == "" {
			msg = "docker exec failed (exit 125)"
		}
		return res, errors.New(msg)
	}
	return res, err
}

func (d *ComposeDriver) OpenPTY(ctx context.Context, target driver.TargetEndpoint, opts driver.PTYOptions) (driver.PTYSession, error) {
	container, err := containerNameFromTarget(target)
	if err != nil {
		return nil, err
	}

	shell := opts.Shell
	if len(shell) == 0 {
		shell = target.Transport.Shell
	}
	if len(shell) == 0 {
		shell = []string{"/bin/sh"}
	}

	args := []string{"exec", "-it"}
	workdir := opts.Workdir
	if workdir == "" {
		workdir = target.Transport.Workdir
	}
	if workdir != "" {
		args = append(args, "-w", workdir)
	}
	ptyEnv := make(map[string]string, len(opts.Env)+1)
	for k, v := range opts.Env {
		ptyEnv[k] = v
	}
	if ptyEnv["TERM"] == "" {
		ptyEnv["TERM"] = "xterm-256color"
	}
	env, err := NewDockerExecEnv(ptyEnv)
	if err != nil {
		return nil, err
	}
	args = append(args, env.Flags()...)
	args = append(args, container)
	args = append(args, shell...)

	cmd := exec.Command("docker", args...)
	env.Apply(cmd)
	sess, err := terminal.Start(ctx, cmd, opts.Rows, opts.Cols)
	if err != nil {
		env.Close()
		return nil, fmt.Errorf("start docker exec pty: %w", err)
	}
	go func() {
		_ = sess.Wait()
		env.Close()
	}()
	return sess, nil
}

func (d *ComposeDriver) FileSystem(_ context.Context, target driver.TargetEndpoint) (driver.TargetFS, error) {
	container, err := containerNameFromTarget(target)
	if err != nil {
		return nil, err
	}
	root := "/"
	if target.Capabilities.Editor != nil && target.Capabilities.Editor.RootPath != "" {
		root = target.Capabilities.Editor.RootPath
	}
	return NewContainerFS(container, root), nil
}

// Teardown removes everything in the session's project: containers, networks, volumes and the images
// built for it. Docker finds these by project name, so the pack's files may be broken or gone.
func (d *ComposeDriver) Teardown(ctx context.Context, session driver.SessionContext, log driver.LogSink) error {
	project := ComposeProjectName(session.SessionID)
	if log != nil {
		log(fmt.Sprintf("[docker-compose] tearing down project %s", project))
	}
	// Run it in an empty folder, because docker compose would read a compose file it finds there.
	emptyDir, err := os.MkdirTemp("", "urumi-down-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(emptyDir)
	out, err := runDocker(ctx, session, emptyDir, log, "compose", "-p", project, "down", "-v", "--remove-orphans", "--rmi", "local")
	if err != nil {
		return fmt.Errorf("docker compose down failed: %w (%s)", err, runcmd.Tail(out.Stderr))
	}

	d.mu.Lock()
	delete(d.sessions, session.SessionID)
	d.mu.Unlock()
	return nil
}

// writeLabelOverride writes a Compose file that adds the ownership labels to everything composeFile
// creates. The caller removes it.
func (d *ComposeDriver) writeLabelOverride(session driver.SessionContext, compose func(func(string), ...string) (runcmd.Result, error), composeFile string) (string, error) {
	out, err := compose(nil, "-f", composeFile, "config", "--format", "json")
	if err != nil {
		return "", fmt.Errorf("docker compose config failed: %w (%s)", err, runcmd.Tail(out.Stderr))
	}
	override, err := labelOverride([]byte(out.Stdout), map[string]string{
		labelManaged:  "true",
		labelSession:  session.SessionID,
		labelInstance: d.instance,
	})
	if err != nil {
		return "", err
	}
	f, err := os.CreateTemp("", "urumi-labels-*.json")
	if err != nil {
		return "", err
	}
	_, err = f.Write(override)
	if err = errors.Join(err, f.Close()); err != nil {
		_ = os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}

// labelOverride returns a Compose file that adds labels to each service, network and volume in the
// resolved config. External networks and volumes are not ours, so they are left out.
func labelOverride(config []byte, labels map[string]string) ([]byte, error) {
	var cfg map[string]json.RawMessage
	if err := json.Unmarshal(config, &cfg); err != nil {
		return nil, fmt.Errorf("parse docker compose config: %w", err)
	}
	out := make(map[string]map[string]any)
	for _, section := range []string{"services", "networks", "volumes"} {
		if len(cfg[section]) == 0 {
			continue
		}
		var items map[string]struct {
			External bool `json:"external"`
		}
		if err := json.Unmarshal(cfg[section], &items); err != nil {
			return nil, fmt.Errorf("parse %s in docker compose config: %w", section, err)
		}
		for name, item := range items {
			if item.External {
				continue
			}
			if out[section] == nil {
				out[section] = make(map[string]any)
			}
			out[section][name] = map[string]any{"labels": labels}
		}
	}
	return json.Marshal(out)
}

// DiscoverOrphans finds labs of this data folder by their labels. It returns an error if Docker is installed but
// doesn't answer: there may be labs that come back when it starts.
func (d *ComposeDriver) DiscoverOrphans(ctx context.Context) ([]driver.OrphanResource, error) {
	if _, err := exec.LookPath("docker"); err != nil {
		return nil, nil
	}
	var found []driver.OrphanResource
	for _, q := range []struct {
		kind string
		list []string
	}{
		{"container", []string{"ps", "-a"}},
		{"volume", []string{"volume", "ls"}},
		{"network", []string{"network", "ls"}},
	} {
		args := append(q.list, "--filter", "label="+labelInstance+"="+d.instance, "--format", "{{json .}}")
		out, err := runDocker(ctx, driver.SessionContext{}, "", nil, args...)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if reason := runcmd.Tail(out.Stderr); reason != "" {
				return nil, errors.New(reason)
			}
			return nil, fmt.Errorf("docker %s: %w", args[0], err)
		}
		found = append(found, parseLabelled(q.kind, out.Stdout)...)
	}
	return found, nil
}

type composePSItem struct {
	ID      string `json:"ID"`
	Name    string `json:"Name"`
	Service string `json:"Service"`
	State   string `json:"State"`
}

func parseComposePS(raw string) map[string]composePSItem {
	out := make(map[string]composePSItem)
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return out
	}
	if strings.HasPrefix(trimmed, "[") {
		var items []composePSItem
		if err := json.Unmarshal([]byte(trimmed), &items); err == nil {
			for _, it := range items {
				out[it.Service] = it
			}
			return out
		}
	}
	for _, line := range strings.Split(trimmed, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var it composePSItem
		if err := json.Unmarshal([]byte(line), &it); err == nil && it.Service != "" {
			out[it.Service] = it
		}
	}
	return out
}

// dockerRow is one line of docker ls output in JSON. Containers have Names; others have Name.
type dockerRow struct {
	ID     string `json:"ID"`
	Names  string `json:"Names"`
	Name   string `json:"Name"`
	Labels string `json:"Labels"`
}

func parseDockerRows(ndjson string) []dockerRow {
	var rows []dockerRow
	for _, line := range strings.Split(ndjson, "\n") {
		var row dockerRow
		if json.Unmarshal([]byte(strings.TrimSpace(line)), &row) == nil {
			rows = append(rows, row)
		}
	}
	return rows
}

func (r dockerRow) label(name string) string {
	for _, part := range strings.Split(r.Labels, ",") {
		if k, v, ok := strings.Cut(strings.TrimSpace(part), "="); ok && k == name {
			return v
		}
	}
	return ""
}

func parseLabelled(kind, ndjson string) []driver.OrphanResource {
	var found []driver.OrphanResource
	for _, row := range parseDockerRows(ndjson) {
		session := row.label(labelSession)
		if session == "" {
			continue
		}
		name := row.Names + row.Name
		id := row.ID
		if id == "" {
			id = name
		}
		found = append(found, driver.OrphanResource{Driver: "docker-compose", SessionID: session, ID: id, Kind: kind, Name: name})
	}
	return found
}

func containerNameFromTarget(t driver.TargetEndpoint) (string, error) {
	if t.Metadata != nil {
		if name, ok := t.Metadata["containerName"].(string); ok && name != "" {
			return name, nil
		}
	}
	if t.Transport.Service != "" {
		return t.Transport.Service, nil
	}
	return "", fmt.Errorf("target %q missing container metadata", t.ID)
}

func runDocker(ctx context.Context, session driver.SessionContext, dir string, onLine func(string), args ...string) (runcmd.Result, error) {
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Dir = dir
	cmd.Env = dockerEnv(session, composeEnvNames(ctx)...)
	return runcmd.Run(ctx, cmd, runcmd.Options{Grace: composeGrace, OnLine: onLine})
}

func parseComposePortOutput(raw string) int {
	for _, line := range strings.Split(strings.TrimSpace(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if idx := strings.LastIndexByte(line, ':'); idx >= 0 && idx+1 < len(line) {
			if p, err := strconv.Atoi(strings.TrimSpace(line[idx+1:])); err == nil && p > 0 {
				return p
			}
		}
	}
	return 0
}

func sanitizeOutputKey(id string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(id)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	res := strings.Trim(b.String(), "_")
	if res == "" {
		return "target"
	}
	return res
}
