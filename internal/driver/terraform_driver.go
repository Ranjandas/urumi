package driver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/Ranjandas/urumi/internal/sandbox"
	"github.com/Ranjandas/urumi/internal/supervisor"
	"github.com/Ranjandas/urumi/pkg/driver"
)

type tfSession struct {
	Session driver.SessionContext
	WorkDir string
	Targets []driver.TargetEndpoint
}

// TerraformDriver provisions infrastructure using Terraform or OpenTofu.
type TerraformDriver struct {
	mu           sync.RWMutex
	stateBaseDir string
	sessions     map[string]tfSession
	sshPool      *sshPool
}

// NewTerraformDriver constructs a built-in terraform/tofu driver.
func NewTerraformDriver(stateBaseDir string) *TerraformDriver {
	if stateBaseDir == "" {
		if home, err := os.UserHomeDir(); err == nil {
			stateBaseDir = filepath.Join(home, ".urumi", "sessions")
		} else {
			stateBaseDir = filepath.Join(os.TempDir(), "urumi-sessions")
		}
	}
	return &TerraformDriver{
		stateBaseDir: stateBaseDir,
		sessions:     make(map[string]tfSession),
		sshPool:      newSSHPool(),
	}
}

func (d *TerraformDriver) closeSessionSSH(sessionID string) {
	if d.sshPool == nil {
		return
	}
	d.mu.RLock()
	targets := d.sessions[sessionID].Targets
	d.mu.RUnlock()
	for _, ep := range targets {
		d.sshPool.closeTarget(ep)
	}
}

func (d *TerraformDriver) Metadata(_ context.Context) (driver.DriverMetadata, error) {
	return driver.DriverMetadata{
		Name:         "terraform",
		Version:      "1.0.0",
		Builtin:      true,
		Description:  "Terraform / OpenTofu infrastructure driver with SSH/SFTP target support",
		Capabilities: []string{driver.CapabilityCleanEnv},
	}, nil
}

func resolveTerraformBinary(cfg driver.DriverConfig) (string, error) {
	if explicit, ok := cfg.Config["binary"].(string); ok && strings.TrimSpace(explicit) != "" {
		return exec.LookPath(explicit)
	}
	if p, err := exec.LookPath("tofu"); err == nil {
		return p, nil
	}
	if p, err := exec.LookPath("terraform"); err == nil {
		return p, nil
	}
	return "", fmt.Errorf("neither 'tofu' nor 'terraform' binary found in PATH")
}

func (d *TerraformDriver) Preflight(_ context.Context, cfg driver.DriverConfig) ([]driver.PreflightResult, error) {
	var res []driver.PreflightResult

	if bin, err := resolveTerraformBinary(cfg); err != nil {
		res = append(res, driver.PreflightResult{
			Name:    "terraform.binary",
			OK:      false,
			Message: err.Error(),
			FixHint: "Install OpenTofu (`brew install opentofu`) or Terraform (`brew install terraform`).",
		})
	} else {
		res = append(res, driver.PreflightResult{
			Name:    "terraform.binary",
			OK:      true,
			Message: bin,
		})
	}

	if cfg.Preflight != nil && cfg.Preflight.CostWarning != "" {
		res = append(res, driver.PreflightResult{
			Name:    "cloud.costWarning",
			OK:      true,
			Message: cfg.Preflight.CostWarning,
		})
	}
	return res, nil
}

func (d *TerraformDriver) Provision(ctx context.Context, session driver.SessionContext, cfg driver.DriverConfig, log driver.LogSink) (*driver.ProvisionResult, error) {
	binPath, err := resolveTerraformBinary(cfg)
	if err != nil {
		return nil, err
	}

	relDir, _ := cfg.Config["dir"].(string)
	if strings.TrimSpace(relDir) == "" {
		relDir = "./infra"
	}
	absPack, err := filepath.Abs(session.PackDir)
	if err != nil {
		return nil, err
	}
	srcDir := filepath.Clean(filepath.Join(absPack, relDir))
	rel, err := filepath.Rel(absPack, srcDir)
	if err != nil || strings.HasPrefix(rel, "..") {
		return nil, fmt.Errorf("terraform config.dir %q escapes pack dir", relDir)
	}

	workDir := filepath.Join(d.stateBaseDir, session.SessionID, "tf")
	if err := stageInfraDir(srcDir, workDir); err != nil {
		return nil, fmt.Errorf("stage terraform workspace: %w", err)
	}
	defer tightenTerraformStateFiles(workDir)

	rec := terraformRecord{Binary: binPath}
	tf := newTerraformCLI(session, rec, workDir, log)
	rec.Version = tf.version(ctx)
	if start, ok, err := supervisor.ReadProcessStartTime(os.Getpid()); err == nil && ok {
		rec.OwnerPID, rec.OwnerStart = os.Getpid(), start
	}
	if err := writeTerraformRecord(filepath.Dir(workDir), rec); err != nil {
		return nil, fmt.Errorf("save the terraform tool used: %w", err)
	}

	if err := tf.step(ctx, "init"); err != nil {
		return nil, err
	}
	if err := tf.step(ctx, "apply", "-auto-approve"); err != nil {
		return nil, err
	}
	rawOuts, err := tf.outputs(ctx)
	if err != nil {
		return nil, err
	}

	outputs := make(map[string]any, len(rawOuts))
	for k, meta := range rawOuts {
		var val any
		if err := json.Unmarshal(meta.Value, &val); err == nil {
			outputs[k] = val
		}
	}

	res := resolveTerraformTargets(cfg, outputs)
	policy, err := sandbox.CheckPolicy(ctx)
	if err != nil {
		return nil, err
	}
	for _, ep := range res.Targets {
		// Urumi connects to the lab's machines itself, outside the sandbox.
		if ep.Transport.Type == "ssh" {
			if err := policy.CheckNetwork(ep.Host).CheckHost(ep.Host); err != nil {
				return nil, fmt.Errorf("connect to the lab's machine %s: %w", ep.ID, err)
			}
		}
		ep.Metadata[metaHostKeyFile] = filepath.Join(filepath.Dir(workDir), "host_keys.json")
	}
	res.SensitiveOutputs = collectSensitiveOutputKeys(rawOuts, cfg.OutputMapping)

	targetList := make([]driver.TargetEndpoint, 0, len(cfg.Targets))
	for _, spec := range cfg.Targets {
		if ep, ok := res.Targets[spec.ID]; ok {
			targetList = append(targetList, ep)
		}
	}
	d.mu.Lock()
	d.sessions[session.SessionID] = tfSession{
		Session: session,
		WorkDir: workDir,
		Targets: targetList,
	}
	d.mu.Unlock()

	return res, nil
}

func collectSensitiveOutputKeys(rawOuts map[string]terraformOutput, outputMapping map[string]string) []string {
	set := make(map[string]struct{})
	for k, meta := range rawOuts {
		if meta.Sensitive {
			set[k] = struct{}{}
		}
	}
	for destPath, outKey := range outputMapping {
		if strings.HasSuffix(destPath, ".sshPrivateKey") || strings.HasSuffix(destPath, ".sshPassword") || strings.HasSuffix(destPath, ".sshKeyPath") {
			if trimmed := strings.TrimSpace(outKey); trimmed != "" {
				set[trimmed] = struct{}{}
			}
		}
	}
	if len(set) == 0 {
		return nil
	}
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func resolveTerraformTargets(cfg driver.DriverConfig, outputs map[string]any) *driver.ProvisionResult {
	res := &driver.ProvisionResult{
		Targets: make(map[string]driver.TargetEndpoint, len(cfg.Targets)),
		Outputs: outputs,
	}

	var dynamicTargets map[string]map[string]any
	if ct, ok := outputs["urumi_targets"].(map[string]any); ok {
		dynamicTargets = make(map[string]map[string]any, len(ct))
		for id, raw := range ct {
			if m, ok := raw.(map[string]any); ok {
				dynamicTargets[id] = m
			}
		}
	}

	for _, spec := range cfg.Targets {
		ep := driver.TargetEndpoint{
			ID:           spec.ID,
			Label:        spec.Label,
			Default:      spec.Default,
			Host:         spec.Transport.Host,
			Ports:        map[string]int{},
			URLs:         map[string]string{},
			Metadata:     map[string]any{},
			Transport:    spec.Transport,
			Capabilities: spec.Capabilities,
		}
		if spec.Transport.Port > 0 {
			ep.Ports["default"] = spec.Transport.Port
		}
		if dyn, ok := dynamicTargets[spec.ID]; ok {
			if h, ok := dyn["host"].(string); ok && h != "" {
				ep.Host = h
			}
			if ph, ok := dyn["publicHost"].(string); ok && ph != "" {
				ep.PublicHost = ph
			}
			if hk, ok := dyn["sshHostKey"].(string); ok && hk != "" {
				ep.Metadata[metaHostKey] = hk
			}
			if u, ok := dyn["user"].(string); ok && u != "" {
				ep.Transport.User = u
			}
			if p, ok := dyn["port"].(float64); ok && p > 0 {
				ep.Transport.Port = int(p)
				ep.Ports["ssh"] = int(p)
			}
		}
		// Apply explicit outputMapping rules like "targets.workstation.host": "workstation_ip"
		for destPath, outKey := range cfg.OutputMapping {
			val, exists := outputs[outKey]
			if !exists {
				continue
			}
			prefix := "targets." + spec.ID + "."
			if !strings.HasPrefix(destPath, prefix) {
				continue
			}
			field := strings.TrimPrefix(destPath, prefix)
			switch field {
			case "host":
				ep.Host = fmt.Sprint(val)
			case "publicHost":
				ep.PublicHost = fmt.Sprint(val)
			case "user":
				ep.Transport.User = fmt.Sprint(val)
			case "sshPrivateKey":
				ep.Metadata["sshPrivateKey"] = fmt.Sprint(val)
			case "sshHostKey":
				ep.Metadata[metaHostKey] = fmt.Sprint(val)
			}
		}
		if ep.Host == "" {
			ep.Host = "127.0.0.1"
		}
		res.Targets[spec.ID] = ep
	}
	return res
}

func (d *TerraformDriver) Status(_ context.Context, session driver.SessionContext) (*driver.EnvironmentStatus, error) {
	d.mu.RLock()
	st, ok := d.sessions[session.SessionID]
	d.mu.RUnlock()
	if !ok {
		return &driver.EnvironmentStatus{Ready: false, Phase: "unknown", Message: "session not found"}, nil
	}
	if _, err := os.Stat(st.WorkDir); err != nil {
		return &driver.EnvironmentStatus{Ready: false, Phase: "missing", Message: err.Error()}, nil
	}
	return &driver.EnvironmentStatus{Ready: true, Phase: "ready"}, nil
}

func (d *TerraformDriver) Targets(_ context.Context, session driver.SessionContext) ([]driver.TargetEndpoint, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	st, ok := d.sessions[session.SessionID]
	if !ok {
		return nil, fmt.Errorf("session %q not found in terraform driver", session.SessionID)
	}
	out := make([]driver.TargetEndpoint, len(st.Targets))
	copy(out, st.Targets)
	return out, nil
}

func (d *TerraformDriver) Exec(ctx context.Context, target driver.TargetEndpoint, req driver.ExecRequest) (*driver.ExecResult, error) {
	if target.Transport.Type == "ssh" {
		return sshExecWithPool(ctx, target, req, d.sshPool)
	}
	return LocalExec(ctx, target, req)
}

func (d *TerraformDriver) OpenPTY(ctx context.Context, target driver.TargetEndpoint, opts driver.PTYOptions) (driver.PTYSession, error) {
	if target.Transport.Type == "ssh" {
		return SSHOpenPTY(ctx, target, opts)
	}
	return LocalOpenPTY(ctx, target, opts)
}

func (d *TerraformDriver) FileSystem(_ context.Context, target driver.TargetEndpoint) (driver.TargetFS, error) {
	if target.Transport.Type == "ssh" {
		return newSFTPFSWithPool(target, d.sshPool)
	}
	return NewLocalFS(localEditorRoot(target))
}

func (d *TerraformDriver) Teardown(ctx context.Context, session driver.SessionContext, log driver.LogSink) error {
	d.closeSessionSSH(session.SessionID)
	sessionDir := filepath.Join(d.stateBaseDir, session.SessionID)
	workDir := filepath.Join(sessionDir, "tf")
	if _, err := os.Stat(workDir); os.IsNotExist(err) {
		return nil
	}
	// A build that stopped before apply, such as a failed init, has no state and created nothing.
	// Destroy would fail there, so only remove the files.
	if !hasTFState(workDir) {
		_ = os.RemoveAll(sessionDir)
		d.mu.Lock()
		delete(d.sessions, session.SessionID)
		d.mu.Unlock()
		return nil
	}
	rec, err := readTerraformRecord(sessionDir)
	if err != nil {
		return fmt.Errorf("cannot destroy the lab whose state is in %s: %w", workDir, err)
	}

	tf := newTerraformCLI(session, rec, workDir, log)
	// Terraform writes this file when it can't save the state. Destroy doesn't read it, so without this step it
	// would find nothing to remove, and the only record of the lab's resources would be deleted below.
	if _, err := os.Stat(filepath.Join(workDir, erroredState)); err == nil {
		if _, err := tf.run(ctx, log, "state", "push", erroredState); err != nil {
			return fmt.Errorf("cannot restore the state that was not saved (%s): %w", filepath.Join(workDir, erroredState), err)
		}
		if err := os.Remove(filepath.Join(workDir, erroredState)); err != nil {
			return err
		}
	}
	var destroyErr error
	for attempt := 1; attempt <= 2 && ctx.Err() == nil; attempt++ {
		if destroyErr = tf.step(ctx, "destroy", "-auto-approve"); destroyErr == nil {
			break
		}
	}
	if destroyErr == nil {
		destroyErr = ctx.Err()
	}
	if destroyErr != nil {
		return fmt.Errorf("terraform destroy failed (state preserved at %s): %w", workDir, destroyErr)
	}

	// Confirm zero managed resources remain in state before deleting workspace.
	if n, err := countTFStateResources(filepath.Join(workDir, "terraform.tfstate")); err == nil && n > 0 {
		return fmt.Errorf("terraform destroy completed but %d resource(s) remain in state", n)
	}

	_ = os.RemoveAll(sessionDir)
	d.mu.Lock()
	delete(d.sessions, session.SessionID)
	d.mu.Unlock()
	return nil
}

func (d *TerraformDriver) DiscoverOrphans(_ context.Context) ([]driver.OrphanResource, error) {
	entries, err := os.ReadDir(d.stateBaseDir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	var orphans []driver.OrphanResource
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		statePath, about := leftoverState(filepath.Join(d.stateBaseDir, e.Name(), "tf"))
		if statePath == "" {
			continue
		}
		if raw, err := os.ReadFile(terraformRecordPath(filepath.Join(d.stateBaseDir, e.Name()))); err == nil {
			var rec terraformRecord
			if json.Unmarshal(raw, &rec) == nil && rec.ownedByOther() {
				continue
			}
		}
		orphans = append(orphans, driver.OrphanResource{
			Driver:    "terraform",
			SessionID: e.Name(),
			ID:        statePath,
			Kind:      "tfstate",
			Name:      fmt.Sprintf("%s (%s)", e.Name(), about),
		})
	}
	return orphans, nil
}

const erroredState = "errored.tfstate"

// leftoverState returns the file that shows that a lab may still have resources, and what it says about them. A lab
// that was removed has no work folder, so a remote backend there means that nobody destroyed the lab.
func leftoverState(workDir string) (path, about string) {
	path = filepath.Join(workDir, erroredState)
	if _, err := os.Stat(path); err == nil {
		return path, "its state was not saved"
	}
	path = filepath.Join(workDir, "terraform.tfstate")
	n, err := countTFStateResources(path)
	switch {
	case err == nil && n > 0:
		return path, fmt.Sprintf("%d resource(s)", n)
	case err != nil && !errors.Is(err, os.ErrNotExist):
		return path, "its state can't be read"
	}
	path = filepath.Join(workDir, ".terraform", "terraform.tfstate")
	if _, err := os.Stat(path); err == nil {
		return path, "its state is in a remote backend"
	}
	return "", ""
}

func countTFStateResources(statePath string) (int, error) {
	raw, err := os.ReadFile(statePath)
	if err != nil {
		return 0, err
	}
	var st struct {
		Resources []json.RawMessage `json:"resources"`
	}
	if err := json.Unmarshal(raw, &st); err != nil {
		return 0, err
	}
	return len(st.Resources), nil
}

func isSharedBaseDir(dir string) bool {
	cleaned := filepath.Clean(dir)
	if cleaned == filepath.Clean(string(filepath.Separator)) || cleaned == "." {
		return true
	}
	if cleaned == filepath.Clean(os.TempDir()) {
		return true
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" && cleaned == filepath.Clean(home) {
		return true
	}
	return false
}

// stageInfraDir copies srcDir into dstDir while skipping .terraform, graders, and solutions.
func stageInfraDir(srcDir, dstDir string) error {
	sessDir := filepath.Dir(dstDir)
	baseDir := filepath.Dir(sessDir)
	if err := os.MkdirAll(dstDir, 0o700); err != nil {
		return err
	}
	if !isSharedBaseDir(baseDir) {
		if err := os.Chmod(baseDir, 0o700); err != nil {
			return err
		}
	}
	if !isSharedBaseDir(sessDir) {
		if err := os.Chmod(sessDir, 0o700); err != nil {
			return err
		}
	}
	if err := os.Chmod(dstDir, 0o700); err != nil {
		return err
	}
	return filepath.WalkDir(srcDir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(srcDir, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		base := strings.ToLower(d.Name())
		if d.IsDir() && (base == ".terraform" || base == "graders" || base == "solutions") {
			return filepath.SkipDir
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		target := filepath.Join(dstDir, rel)
		if d.IsDir() {
			if err := os.MkdirAll(target, 0o700); err != nil {
				return err
			}
			return os.Chmod(target, 0o700)
		}
		fileMode := os.FileMode(0o600)
		if info, infoErr := d.Info(); infoErr == nil && info.Mode()&0o100 != 0 {
			fileMode = 0o700
		}
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, fileMode)
		if err != nil {
			return err
		}
		if _, copyErr := io.Copy(out, in); copyErr != nil {
			_ = out.Close()
			return copyErr
		}
		if closeErr := out.Close(); closeErr != nil {
			return closeErr
		}
		return os.Chmod(target, fileMode)
	})
}

func tightenTerraformStateFiles(workDir string) {
	for _, name := range []string{
		"terraform.tfstate",
		"terraform.tfstate.backup",
		"errored.tfstate",
		filepath.Join(".terraform", "terraform.tfstate"),
	} {
		_ = os.Chmod(filepath.Join(workDir, name), 0o600)
	}
}

// hasTFState reports whether Terraform may have created something: a local state, a state it could
// not save, or a configured remote backend.
func hasTFState(workDir string) bool {
	for _, name := range []string{"terraform.tfstate", erroredState, filepath.Join(".terraform", "terraform.tfstate")} {
		if _, err := os.Stat(filepath.Join(workDir, name)); !errors.Is(err, os.ErrNotExist) {
			return true
		}
	}
	return false
}

// TrustHostKey accepts a changed SSH host key, for example after a scenario task rebuilt the machine.
func (d *TerraformDriver) TrustHostKey(target driver.TargetEndpoint, fingerprint string) error {
	cfg, err := parseSSHTargetConfig(target)
	if err != nil {
		return err
	}
	if err := rememberHostKey(target, cfg.Addr, fingerprint); err != nil {
		return err
	}
	if d.sshPool != nil {
		d.sshPool.closeTarget(target)
	}
	return nil
}
