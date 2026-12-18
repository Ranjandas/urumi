package driver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/Ranjandas/urumi/internal/pack"
	"github.com/Ranjandas/urumi/internal/runcmd"
	"github.com/Ranjandas/urumi/internal/sandbox"
	"github.com/Ranjandas/urumi/pkg/driver"
)

const execSessionRecordFile = "exec-session.json"

type persistedExecSession struct {
	SessionID  string                  `json:"sessionId"`
	PackID     string                  `json:"packId,omitempty"`
	ScenarioID string                  `json:"scenarioId,omitempty"`
	PackDir    string                  `json:"packDir"`
	Profile    string                  `json:"profile,omitempty"`
	Down       string                  `json:"down"`
	Status     string                  `json:"status,omitempty"`
	Env        map[string]string       `json:"env,omitempty"`
	CleanEnv   bool                    `json:"cleanEnv,omitempty"`
	Targets    []driver.TargetEndpoint `json:"targets,omitempty"`
}

type execSessionState struct {
	Session driver.SessionContext
	Config  driver.DriverConfig
	Targets []driver.TargetEndpoint
}

// ExecDriver provisions labs using pack-defined scripts (up, status, targets, down).
type ExecDriver struct {
	mu       sync.RWMutex
	sessions map[string]execSessionState
}

// NewExecDriver constructs a built-in exec script driver.
func NewExecDriver() *ExecDriver {
	return &ExecDriver{
		sessions: make(map[string]execSessionState),
	}
}

func (d *ExecDriver) Metadata(_ context.Context) (driver.DriverMetadata, error) {
	return driver.DriverMetadata{
		Name:         "exec",
		Version:      "1.0.0",
		Builtin:      true,
		Description:  "Script-based universal escape-hatch driver (up, status, targets, down)",
		Capabilities: []string{driver.CapabilityCleanEnv},
	}, nil
}

func (d *ExecDriver) Preflight(_ context.Context, cfg driver.DriverConfig) ([]driver.PreflightResult, error) {
	var results []driver.PreflightResult
	for _, key := range []string{"up", "down"} {
		val, _ := cfg.Config[key].(string)
		ok := strings.TrimSpace(val) != ""
		msg := "configured"
		if !ok {
			msg = fmt.Sprintf("missing config.%s script", key)
		}
		results = append(results, driver.PreflightResult{
			Name:    "exec." + key,
			OK:      ok,
			Message: msg,
		})
	}
	if runtime.GOOS == "windows" {
		res := driver.PreflightResult{Name: "exec.sh", OK: true, Message: "sh found"}
		if _, err := exec.LookPath("sh"); err != nil {
			res.OK = false
			res.Message = "this scenario's scripts need sh, which is not on PATH"
			res.FixHint = `Install Git for Windows and add C:\Program Files\Git\bin to PATH`
		}
		results = append(results, res)
	}
	return results, nil
}

func (d *ExecDriver) Provision(ctx context.Context, session driver.SessionContext, cfg driver.DriverConfig, log driver.LogSink) (*driver.ProvisionResult, error) {
	upScript, _ := cfg.Config["up"].(string)
	if strings.TrimSpace(upScript) == "" {
		return nil, fmt.Errorf("exec driver requires config.up")
	}
	downScript, _ := cfg.Config["down"].(string)
	statusScript, _ := cfg.Config["status"].(string)

	// Persist session metadata before running up so crashes during provisioning
	// can still run down via urumi cleanup.
	persisted := persistedExecSession{
		SessionID:  session.SessionID,
		PackID:     session.PackID,
		ScenarioID: session.ScenarioID,
		PackDir:    session.PackDir,
		Profile:    session.Profile,
		Down:       downScript,
		Status:     statusScript,
		Env:        maps.Clone(session.Env),
		CleanEnv:   session.CleanEnv,
	}
	if session.StateDir != "" {
		if err := writeExecSessionRecord(session.StateDir, persisted); err != nil {
			return nil, fmt.Errorf("persist exec session record: %w", err)
		}
	}

	if log != nil {
		log(fmt.Sprintf("[exec] running up script: %s", upScript))
	}
	if _, err := d.runPackScript(ctx, session, upScript, log); err != nil {
		return nil, fmt.Errorf("exec up failed: %w", err)
	}

	res := &driver.ProvisionResult{
		Targets: make(map[string]driver.TargetEndpoint),
		Outputs: make(map[string]any),
	}

	if targetsScript, _ := cfg.Config["targets"].(string); strings.TrimSpace(targetsScript) != "" {
		out, err := d.runPackScript(ctx, session, targetsScript, nil)
		if err != nil {
			return nil, fmt.Errorf("exec targets script failed: %w", err)
		}
		var parsed struct {
			Targets map[string]driver.TargetEndpoint `json:"targets"`
			Outputs map[string]any                   `json:"outputs"`
		}
		if err := json.Unmarshal([]byte(out), &parsed); err != nil {
			return nil, fmt.Errorf("parse targets JSON from %s: %w", targetsScript, err)
		}
		for k, v := range parsed.Outputs {
			res.Outputs[k] = v
		}
		for _, spec := range cfg.Targets {
			ep := parsed.Targets[spec.ID]
			ep.ID = spec.ID
			if ep.Label == "" {
				ep.Label = spec.Label
			}
			ep.Default = spec.Default
			ep.Transport = spec.Transport
			ep.Capabilities = spec.Capabilities
			if ep.Host == "" {
				ep.Host = "127.0.0.1"
			}
			res.Targets[spec.ID] = ep
		}
	} else {
		for _, spec := range cfg.Targets {
			res.Targets[spec.ID] = driver.TargetEndpoint{
				ID:           spec.ID,
				Label:        spec.Label,
				Default:      spec.Default,
				Host:         "127.0.0.1",
				Transport:    spec.Transport,
				Capabilities: spec.Capabilities,
			}
		}
	}

	targetList := make([]driver.TargetEndpoint, 0, len(cfg.Targets))
	for _, spec := range cfg.Targets {
		if ep, ok := res.Targets[spec.ID]; ok {
			targetList = append(targetList, ep)
		}
	}
	d.mu.Lock()
	d.sessions[session.SessionID] = execSessionState{
		Session: session,
		Config:  cfg,
		Targets: targetList,
	}
	d.mu.Unlock()

	if session.StateDir != "" {
		persisted.Targets = targetList
		if err := writeExecSessionRecord(session.StateDir, persisted); err != nil {
			return nil, fmt.Errorf("update exec session record: %w", err)
		}
	}

	return res, nil
}

func (d *ExecDriver) Status(ctx context.Context, session driver.SessionContext) (*driver.EnvironmentStatus, error) {
	d.mu.RLock()
	st, ok := d.sessions[session.SessionID]
	d.mu.RUnlock()

	statusScript := ""
	runSession := session
	if ok {
		statusScript, _ = st.Config.Config["status"].(string)
	} else if rec, err := readExecSessionRecord(session.StateDir); err == nil {
		statusScript = rec.Status
		runSession = mergeSessionFromRecord(session, rec)
	} else {
		return &driver.EnvironmentStatus{Ready: false, Phase: "unknown", Message: "session not active in exec driver"}, nil
	}

	if strings.TrimSpace(statusScript) == "" {
		return &driver.EnvironmentStatus{Ready: true, Phase: "ready"}, nil
	}
	out, err := d.runPackScript(ctx, runSession, statusScript, nil)
	if err != nil {
		return &driver.EnvironmentStatus{Ready: false, Phase: "degraded", Message: err.Error()}, nil
	}
	return &driver.EnvironmentStatus{Ready: true, Phase: "ready", Message: strings.TrimSpace(out)}, nil
}

func (d *ExecDriver) Targets(_ context.Context, session driver.SessionContext) ([]driver.TargetEndpoint, error) {
	d.mu.RLock()
	st, ok := d.sessions[session.SessionID]
	d.mu.RUnlock()
	if ok {
		out := make([]driver.TargetEndpoint, len(st.Targets))
		copy(out, st.Targets)
		return out, nil
	}
	if rec, err := readExecSessionRecord(session.StateDir); err == nil && len(rec.Targets) > 0 {
		out := make([]driver.TargetEndpoint, len(rec.Targets))
		copy(out, rec.Targets)
		return out, nil
	}
	return nil, fmt.Errorf("session %q not found in exec driver", session.SessionID)
}

func (d *ExecDriver) Exec(ctx context.Context, target driver.TargetEndpoint, req driver.ExecRequest) (*driver.ExecResult, error) {
	return LocalExec(ctx, target, req)
}

func (d *ExecDriver) OpenPTY(ctx context.Context, target driver.TargetEndpoint, opts driver.PTYOptions) (driver.PTYSession, error) {
	return LocalOpenPTY(ctx, target, opts)
}

func (d *ExecDriver) FileSystem(_ context.Context, target driver.TargetEndpoint) (driver.TargetFS, error) {
	return NewLocalFS(localEditorRoot(target))
}

func (d *ExecDriver) Teardown(ctx context.Context, session driver.SessionContext, log driver.LogSink) error {
	downScript, runSession, err := d.resolveTeardownConfig(session)
	if err != nil {
		return err
	}

	if log != nil {
		log(fmt.Sprintf("[exec] running down script: %s", downScript))
	}
	if _, err := d.runPackScript(ctx, runSession, downScript, log); err != nil {
		return fmt.Errorf("exec down failed: %w", err)
	}

	d.mu.Lock()
	delete(d.sessions, session.SessionID)
	d.mu.Unlock()

	if session.StateDir != "" {
		recPath := filepath.Join(session.StateDir, execSessionRecordFile)
		if err := os.Remove(recPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("remove exec session record: %w", err)
		}
	}
	return nil
}

func (d *ExecDriver) resolveTeardownConfig(session driver.SessionContext) (string, driver.SessionContext, error) {
	runSession := session

	d.mu.RLock()
	st, inMem := d.sessions[session.SessionID]
	d.mu.RUnlock()

	var downScript string
	if inMem {
		downScript, _ = st.Config.Config["down"].(string)
		if runSession.PackDir == "" {
			runSession.PackDir = st.Session.PackDir
		}
		if runSession.PackID == "" {
			runSession.PackID = st.Session.PackID
		}
		if runSession.ScenarioID == "" {
			runSession.ScenarioID = st.Session.ScenarioID
		}
		if runSession.Profile == "" {
			runSession.Profile = st.Session.Profile
		}
		runSession.Env = driver.BuildEnvMap(nil, nil, st.Session.Env, runSession.Env)
		runSession.CleanEnv = runSession.CleanEnv || st.Session.CleanEnv
	} else if session.StateDir != "" {
		rec, err := readExecSessionRecord(session.StateDir)
		if err == nil {
			downScript = rec.Down
			runSession = mergeSessionFromRecord(runSession, rec)
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", runSession, fmt.Errorf("read exec session record: %w", err)
		}
	}

	if strings.TrimSpace(downScript) == "" {
		if strings.TrimSpace(runSession.PackDir) == "" {
			return "", runSession, fmt.Errorf("cannot tear down exec session %q: missing down script and pack directory", session.SessionID)
		}
		p, err := pack.Load(runSession.PackDir)
		if err != nil {
			return "", runSession, fmt.Errorf("cannot tear down exec session %q: load pack %q: %w", session.SessionID, runSession.PackDir, err)
		}
		profName := runSession.Profile
		if profName == "" {
			profName = p.Infrastructure.DefaultProfile
		}
		prof, ok := p.Infrastructure.Profiles[profName]
		if !ok {
			return "", runSession, fmt.Errorf("cannot tear down exec session %q: profile %q not found in pack", session.SessionID, profName)
		}
		downScript, _ = prof.Config["down"].(string)
	}

	if strings.TrimSpace(downScript) == "" {
		return "", runSession, fmt.Errorf("cannot tear down exec session %q: no down script configured", session.SessionID)
	}
	return downScript, runSession, nil
}

func writeExecSessionRecord(stateDir string, rec persistedExecSession) error {
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(stateDir, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	target := filepath.Join(stateDir, execSessionRecordFile)
	tmp := target + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, target)
}

func readExecSessionRecord(stateDir string) (persistedExecSession, error) {
	if stateDir == "" {
		return persistedExecSession{}, os.ErrNotExist
	}
	data, err := os.ReadFile(filepath.Join(stateDir, execSessionRecordFile))
	if err != nil {
		return persistedExecSession{}, err
	}
	var rec persistedExecSession
	if err := json.Unmarshal(data, &rec); err != nil {
		return persistedExecSession{}, err
	}
	return rec, nil
}

func mergeSessionFromRecord(session driver.SessionContext, rec persistedExecSession) driver.SessionContext {
	out := session
	if out.PackDir == "" {
		out.PackDir = rec.PackDir
	}
	if out.PackID == "" {
		out.PackID = rec.PackID
	}
	if out.ScenarioID == "" {
		out.ScenarioID = rec.ScenarioID
	}
	if out.Profile == "" {
		out.Profile = rec.Profile
	}
	out.CleanEnv = out.CleanEnv || rec.CleanEnv
	out.Env = driver.BuildEnvMap(nil, nil, rec.Env, out.Env)
	return out
}

func (d *ExecDriver) DiscoverOrphans(_ context.Context) ([]driver.OrphanResource, error) {
	return nil, nil
}

func (d *ExecDriver) runPackScript(ctx context.Context, session driver.SessionContext, relOrCmd string, log driver.LogSink) (string, error) {
	absPack, err := filepath.Abs(session.PackDir)
	if err != nil {
		return "", err
	}

	trimmed := strings.TrimSpace(relOrCmd)
	var cmd *exec.Cmd
	if strings.HasPrefix(trimmed, "./") || strings.HasPrefix(trimmed, "../") {
		cleaned := filepath.Clean(filepath.Join(absPack, trimmed))
		rel, err := filepath.Rel(absPack, cleaned)
		if err != nil || strings.HasPrefix(rel, "..") {
			return "", fmt.Errorf("script %q escapes pack dir", relOrCmd)
		}
		cmd = driver.ScriptCommand(ctx, cleaned)
	} else {
		cmd = exec.CommandContext(ctx, "sh", "-c", trimmed)
	}
	cmd.Dir = absPack
	extra := map[string]string{
		"URUMI_SESSION_ID":  session.SessionID,
		"URUMI_PACK_ID":     session.PackID,
		"URUMI_SCENARIO_ID": scenarioIDOf(session),
		"URUMI_PACK_DIR":    absPack,
	}
	var base []string
	if !session.CleanEnv {
		base = os.Environ()
	}
	cmd.Env = driver.BuildEnv(base, nil, session.Env, extra)
	if err := sandbox.WrapWith(cmd, sandbox.ForSession(session.StateDir, absPack)); err != nil {
		return "", err
	}

	out, err := runcmd.Run(ctx, cmd, runcmd.Options{OnStderrLine: log})
	if err != nil {
		return out.Stdout, fmt.Errorf("%w: %s", err, runcmd.Tail(out.Stderr))
	}
	return out.Stdout, nil
}

// scenarioIDOf is the session's scenario ID. A scenario that is its own pack has the pack's ID.
func scenarioIDOf(session driver.SessionContext) string {
	if session.ScenarioID != "" {
		return session.ScenarioID
	}
	return session.PackID
}
