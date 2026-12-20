package supervisor

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Ranjandas/urumi/internal/pack"
	"github.com/Ranjandas/urumi/internal/sandbox"
	"github.com/Ranjandas/urumi/internal/store"
	"github.com/Ranjandas/urumi/internal/tmpl"
	"github.com/Ranjandas/urumi/pkg/driver"
	"github.com/Ranjandas/urumi/pkg/schema"
)

type osSignalAlias = os.Signal

func createPipe() (*os.File, *os.File, error) {
	return os.Pipe()
}

// ProcessExitInfo describes an unexpected process exit after startup completed.
type ProcessExitInfo struct {
	Name     string   `json:"name"`
	ExitCode *int     `json:"exitCode,omitempty"`
	Error    string   `json:"error,omitempty"`
	LogTail  []string `json:"logTail,omitempty"`
}

// LogPath is where a session kept in stateDir writes the output of its process name.
func LogPath(stateDir, name string) string {
	return filepath.Join(stateDir, "logs", name+".log")
}

// TargetPortBinding maps a supervised process port onto a scenario TargetEndpoint.
type TargetPortBinding struct {
	Target     string
	PortName   string
	PortNumber int
}

// sandboxPolicy is what the session's programs may reach when the sandbox is on.
func (m *Manager) sandboxPolicy() sandbox.Policy {
	return sandbox.ForSession(m.opts.StateDir, m.opts.PackDir)
}

// StartOptions configures supervised process startup for one session.
type StartOptions struct {
	SessionID        string
	PackID           string
	PackDir          string
	Profile          string
	Duration         string
	Workspace        string
	Home             string
	StateDir         string
	Vars             map[string]string
	HostEnv          map[string]string
	CleanEnv         bool
	Outputs          map[string]any
	Processes        []schema.ProcessSpec
	Store            *store.Store
	SupervisorBinary string
	LogSink          func(string)
	// HideLogs keeps the processes' own output out of LogSink. It still goes to each process's log
	// file, and the last lines still show when a process fails to start.
	HideLogs      bool
	OnProcessExit func(ProcessExitInfo)
}

// StartResult returns dynamic `<process>_<port>_port` outputs and target bindings.
type StartResult struct {
	Outputs        map[string]any
	TargetBindings []TargetPortBinding
}

type procRuntimeState struct {
	name          string
	logPath       string
	pid           int
	pgid          int
	startTime     string
	started       bool
	startupDone   bool
	replacedRetry bool
	exited        bool
	exitCode      *int
	exitErr       string
	startErr      string
	tail          []string
	startedCh     chan struct{}
	exitedCh      chan struct{}
}

// Manager coordinates one `urumi internal-supervise` daemon and its processes.
type Manager struct {
	opts StartOptions

	mu           sync.Mutex
	cmd          *exec.Cmd
	stdin        io.WriteCloser
	readLoopDone chan struct{}
	supPID       int
	supPGID      int
	supStartTime string
	readyCh      chan supervisorEvent
	detachedCh   chan struct{}
	stoppedAllCh chan struct{}
	active       map[string]*procRuntimeState
	startedOrder []string
	closing      atomic.Bool
	detached     atomic.Bool
	closed       bool
}

// AllocatePort picks a currently free loopback TCP port and releases the probe listener.
func AllocatePort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, fmt.Errorf("allocate loopback port: %w", err)
	}
	addr, ok := ln.Addr().(*net.TCPAddr)
	_ = ln.Close()
	if !ok || addr.Port <= 0 {
		return 0, errors.New("allocate loopback port: missing TCP port")
	}
	return addr.Port, nil
}

// StartProcesses spawns the session supervisor and starts all declared profile processes in order.
// On failure, any already-started processes are stopped cleanly and log tails are included in the error.
func StartProcesses(ctx context.Context, opts StartOptions) (*Manager, *StartResult, error) {
	if len(opts.Processes) == 0 {
		return nil, &StartResult{Outputs: map[string]any{}}, nil
	}

	mgr, err := spawnSupervisor(opts)
	if err != nil {
		return nil, nil, err
	}

	accumOutputs := make(map[string]any, len(opts.Outputs))
	for k, v := range opts.Outputs {
		accumOutputs[k] = v
	}
	procOutputs := make(map[string]any)
	var bindings []TargetPortBinding

	for _, proc := range opts.Processes {
		pOut, pBind, startErr := mgr.startSingleWithRetry(ctx, proc, accumOutputs)
		if startErr != nil {
			_ = mgr.Stop(context.Background())
			return nil, nil, startErr
		}
		for k, v := range pOut {
			accumOutputs[k] = v
			procOutputs[k] = v
		}
		if pBind != nil {
			bindings = append(bindings, *pBind)
		}
	}

	return mgr, &StartResult{
		Outputs:        procOutputs,
		TargetBindings: bindings,
	}, nil
}

func spawnSupervisor(opts StartOptions) (*Manager, error) {
	bin := strings.TrimSpace(opts.SupervisorBinary)
	if bin == "" {
		exe, err := os.Executable()
		if err != nil {
			return nil, fmt.Errorf("locate urumi binary for supervisor: %w", err)
		}
		bin = exe
	}

	cmd := exec.Command(bin, "internal-supervise")
	setSupervisorSysProcAttr(cmd)
	stdinPipe, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("supervisor stdin pipe: %w", err)
	}
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdinPipe.Close()
		return nil, fmt.Errorf("supervisor stdout pipe: %w", err)
	}
	var stderrBuf bytes.Buffer
	cmd.Stderr = &stderrBuf

	if err := cmd.Start(); err != nil {
		_ = stdinPipe.Close()
		return nil, fmt.Errorf("start supervisor: %w", err)
	}

	mgr := &Manager{
		opts:         opts,
		cmd:          cmd,
		stdin:        stdinPipe,
		readLoopDone: make(chan struct{}),
		readyCh:      make(chan supervisorEvent, 1),
		detachedCh:   make(chan struct{}, 1),
		stoppedAllCh: make(chan struct{}, 1),
		active:       make(map[string]*procRuntimeState),
	}

	go mgr.readEventsLoop(stdoutPipe)

	select {
	case ev, ok := <-mgr.readyCh:
		if !ok {
			_ = mgr.Stop(context.Background())
			return nil, fmt.Errorf("supervisor exited before ready (%s)", strings.TrimSpace(stderrBuf.String()))
		}
		mgr.supPID = ev.PID
		mgr.supPGID = ev.PGID
		mgr.supStartTime = ev.StartTime
	case <-time.After(10 * time.Second):
		_ = mgr.Stop(context.Background())
		return nil, errors.New("timed out waiting for supervisor ready event")
	}

	if opts.Store != nil && opts.SessionID != "" {
		_ = opts.Store.UpsertSessionProcess(context.Background(), &store.SessionProcessRecord{
			SessionID: opts.SessionID,
			Name:      "__supervisor__",
			Role:      "supervisor",
			PID:       mgr.supPID,
			PGID:      mgr.supPGID,
			StartTime: mgr.supStartTime,
			Command:   "internal-supervise",
			State:     "running",
		})
	}
	return mgr, nil
}

func (m *Manager) readEventsLoop(r io.Reader) {
	defer close(m.readLoopDone)
	readySent := false
	defer func() {
		if !readySent {
			close(m.readyCh)
		}
	}()

	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var ev supervisorEvent
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			continue
		}
		switch ev.Type {
		case "ready":
			if !readySent {
				readySent = true
				m.readyCh <- ev
			}
		case "started":
			m.mu.Lock()
			ps := m.active[ev.Name]
			if ps != nil && !ps.started {
				ps.pid = ev.PID
				ps.pgid = ev.PGID
				ps.startTime = ev.StartTime
				ps.started = true
				close(ps.startedCh)
			}
			m.mu.Unlock()
		case "log":
			m.mu.Lock()
			ps := m.active[ev.Name]
			if ps != nil {
				ps.tail = appendTail(ps.tail, ev.Line, defaultTailLines)
			}
			m.mu.Unlock()
			if m.opts.LogSink != nil && !m.opts.HideLogs && !m.detached.Load() {
				m.opts.LogSink(fmt.Sprintf("[%s] %s", ev.Name, ev.Line))
			}
		case "error":
			m.mu.Lock()
			ps := m.active[ev.Name]
			if ps != nil && !ps.started {
				ps.startErr = ev.Error
				ps.started = true
				close(ps.startedCh)
			}
			m.mu.Unlock()
		case "exited":
			var notify *ProcessExitInfo
			m.mu.Lock()
			ps := m.active[ev.Name]
			if ps != nil && !ps.exited {
				ps.exited = true
				ps.exitCode = ev.ExitCode
				ps.exitErr = ev.Error
				close(ps.exitedCh)
				if ps.startupDone && !ps.replacedRetry && !m.closing.Load() && !m.detached.Load() {
					tailCopy := append([]string(nil), ps.tail...)
					notify = &ProcessExitInfo{
						Name:     ps.name,
						ExitCode: ev.ExitCode,
						Error:    ev.Error,
						LogTail:  tailCopy,
					}
				}
			}
			m.mu.Unlock()

			if m.opts.Store != nil && m.opts.SessionID != "" && ev.Name != "" && !m.closing.Load() && !m.detached.Load() {
				_ = m.opts.Store.UpdateSessionProcessState(context.Background(), m.opts.SessionID, ev.Name, "exited", ev.ExitCode, ev.Error)
			}
			if notify != nil && m.opts.OnProcessExit != nil {
				m.opts.OnProcessExit(*notify)
			}
		case "detached":
			select {
			case m.detachedCh <- struct{}{}:
			default:
			}
		case "stopped":
			if ev.Name == "" {
				select {
				case m.stoppedAllCh <- struct{}{}:
				default:
				}
			}
		}
	}
	_ = m.cmd.Wait()
}

func (m *Manager) sendCmd(c supervisorCmd) error {
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || m.stdin == nil {
		return errors.New("supervisor connection closed")
	}
	_, err = m.stdin.Write(append(b, '\n'))
	return err
}

func (m *Manager) startSingleWithRetry(
	ctx context.Context,
	proc schema.ProcessSpec,
	accumOutputs map[string]any,
) (map[string]any, *TargetPortBinding, error) {
	maxAttempts := 1
	if len(proc.Ports) > 0 {
		maxAttempts = 2
	}

	var lastErr error
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		if m.opts.LogSink != nil {
			if attempt == 1 {
				m.opts.LogSink(fmt.Sprintf("[process:%s] starting (attempt %d/%d)...", proc.Name, attempt, maxAttempts))
			} else {
				m.opts.LogSink(fmt.Sprintf("[process:%s] retrying once with freshly allocated port(s)...", proc.Name))
			}
		}

		portsMap := make(map[string]int, len(proc.Ports))
		iterOutputs := make(map[string]any, len(accumOutputs)+len(proc.Ports))
		for k, v := range accumOutputs {
			iterOutputs[k] = v
		}
		procOutputs := make(map[string]any, len(proc.Ports))

		for _, portName := range proc.Ports {
			p, err := AllocatePort()
			if err != nil {
				return nil, nil, fmt.Errorf("process %q allocate port %q: %w", proc.Name, portName, err)
			}
			portsMap[portName] = p
			outKey := pack.ProcessPortOutputKey(proc.Name, portName)
			if outKey != "" {
				procOutputs[outKey] = p
				iterOutputs[outKey] = p
			}
		}

		renderedCmd, workdir, procEnv, hcHTTP, hcCmd, err := m.renderProcessSpec(proc, iterOutputs, portsMap)
		if err != nil {
			return nil, nil, fmt.Errorf("render process %q config: %w", proc.Name, err)
		}

		var base []string
		if !m.opts.CleanEnv {
			base = os.Environ()
		}
		metaEnv := map[string]string{
			"URUMI_SESSION_ID": m.opts.SessionID,
			"URUMI_PACK_DIR":   m.opts.PackDir,
			"URUMI_PROFILE":    m.opts.Profile,
		}
		if m.opts.Workspace != "" {
			metaEnv["URUMI_SESSION_WORKSPACE"] = m.opts.Workspace
		}
		if m.opts.Home != "" {
			metaEnv["URUMI_SESSION_HOME"] = m.opts.Home
		}
		cmdEnvMap := driver.BuildEnvMap(base, nil, m.opts.Vars, m.opts.HostEnv, procEnv, formatOutputsEnv(iterOutputs), metaEnv)
		cmdEnv := driver.BuildEnv(nil, nil, cmdEnvMap)

		resolvedBin, resErr := ResolveExecutable(renderedCmd[0], cmdEnvMap["PATH"], m.opts.PackDir, workdir)
		if resErr != nil {
			return nil, nil, fmt.Errorf("process %q command %q: %w", proc.Name, renderedCmd[0], resErr)
		}
		origCmdBase := filepath.Base(renderedCmd[0])
		renderedCmd[0] = resolvedBin

		if len(hcCmd) > 0 {
			resolvedHC, hcErr := ResolveExecutable(hcCmd[0], cmdEnvMap["PATH"], m.opts.PackDir, workdir)
			if hcErr != nil {
				return nil, nil, fmt.Errorf("process %q healthcheck command %q: %w", proc.Name, hcCmd[0], hcErr)
			}
			hcCmd[0] = resolvedHC
		}

		// The supervisor's helper starts exactly this command, so the sandbox goes on here.
		startCmd, startEnv, sbErr := sandbox.Command(m.sandboxPolicy(), renderedCmd, cmdEnv)
		if sbErr != nil {
			return nil, nil, fmt.Errorf("process %q: %w", proc.Name, sbErr)
		}

		logPath := ""
		if m.opts.StateDir != "" {
			logPath = LogPath(m.opts.StateDir, proc.Name)
		}

		ps := &procRuntimeState{
			name:      proc.Name,
			logPath:   logPath,
			startedCh: make(chan struct{}),
			exitedCh:  make(chan struct{}),
		}

		m.mu.Lock()
		if prev := m.active[proc.Name]; prev != nil {
			prev.replacedRetry = true
		}
		m.active[proc.Name] = ps
		if attempt == 1 {
			m.startedOrder = append(m.startedOrder, proc.Name)
		}
		m.mu.Unlock()

		var stopSig string
		var stopTimeoutMs int64
		if proc.Stop != nil {
			stopSig = proc.Stop.Signal
			if proc.Stop.Timeout != "" {
				if d, dErr := time.ParseDuration(proc.Stop.Timeout); dErr == nil && d > 0 {
					stopTimeoutMs = d.Milliseconds()
				}
			}
		}

		if err := m.sendCmd(supervisorCmd{
			Type:          "start",
			Name:          proc.Name,
			Command:       startCmd,
			Workdir:       workdir,
			Env:           startEnv,
			LogPath:       logPath,
			StopSignal:    stopSig,
			StopTimeoutMs: stopTimeoutMs,
		}); err != nil {
			return nil, nil, fmt.Errorf("send start for process %q: %w", proc.Name, err)
		}

		select {
		case <-ps.startedCh:
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		case <-time.After(10 * time.Second):
			return nil, nil, fmt.Errorf("timed out waiting for process %q to start", proc.Name)
		}

		if ps.startErr != "" {
			lastErr = fmt.Errorf("process %q failed to start: %s", proc.Name, ps.startErr)
			return nil, nil, lastErr
		}

		if m.opts.Store != nil && m.opts.SessionID != "" {
			_ = m.opts.Store.UpsertSessionProcess(context.Background(), &store.SessionProcessRecord{
				SessionID: m.opts.SessionID,
				Name:      proc.Name,
				Role:      "process",
				PID:       ps.pid,
				PGID:      ps.pgid,
				StartTime: ps.startTime,
				Command:   origCmdBase,
				LogPath:   logPath,
				State:     "running",
			})
		}

		earlyExit, healthErr := m.waitForHealth(ctx, proc, ps, portsMap, workdir, cmdEnv, hcHTTP, hcCmd)
		if healthErr == nil {
			m.mu.Lock()
			ps.startupDone = true
			m.mu.Unlock()

			var binding *TargetPortBinding
			if proc.Target != "" {
				portName := proc.Port
				if portName == "" && len(proc.Ports) == 1 {
					portName = proc.Ports[0]
				}
				if pNum, ok := portsMap[portName]; ok {
					binding = &TargetPortBinding{
						Target:     proc.Target,
						PortName:   portName,
						PortNumber: pNum,
					}
				}
			}
			if m.opts.LogSink != nil {
				m.opts.LogSink(fmt.Sprintf("[process:%s] healthy (pid=%d)", proc.Name, ps.pid))
			}
			return procOutputs, binding, nil
		}

		if earlyExit && attempt < maxAttempts {
			lastErr = healthErr
			continue
		}

		tail := m.collectTail(ps)
		if len(tail) > 0 && m.opts.LogSink != nil {
			m.opts.LogSink(fmt.Sprintf("[process:%s] last log lines before failure:", proc.Name))
			for _, line := range tail {
				m.opts.LogSink(fmt.Sprintf("[%s] %s", proc.Name, line))
			}
		}
		if len(tail) > 0 {
			return nil, nil, fmt.Errorf("%w\nlast logs (%s):\n%s", healthErr, proc.Name, strings.Join(tail, "\n"))
		}
		return nil, nil, healthErr
	}

	return nil, nil, lastErr
}

func (m *Manager) waitForHealth(
	ctx context.Context,
	proc schema.ProcessSpec,
	ps *procRuntimeState,
	portsMap map[string]int,
	workdir string,
	cmdEnv []string,
	hcHTTP string,
	hcCmd []string,
) (earlyExit bool, err error) {
	hc := proc.Healthcheck
	if hc == nil || (hc.HTTP == "" && hc.TCP == "" && len(hc.Command) == 0) {
		select {
		case <-ps.exitedCh:
			return true, fmt.Errorf("process %q exited during startup (%s)", proc.Name, ps.exitSummary())
		case <-time.After(1 * time.Second):
			return false, nil
		case <-ctx.Done():
			return false, ctx.Err()
		}
	}

	interval := 500 * time.Millisecond
	if hc.Interval != "" {
		if d, err := time.ParseDuration(hc.Interval); err == nil && d > 0 {
			interval = d
		}
	}
	timeout := 30 * time.Second
	if hc.Timeout != "" {
		if d, err := time.ParseDuration(hc.Timeout); err == nil && d > 0 {
			timeout = d
		}
	}

	hcCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	client := &http.Client{Timeout: 2 * time.Second}
	checkOnce := func() error {
		switch {
		case hcHTTP != "":
			req, err := http.NewRequestWithContext(hcCtx, http.MethodGet, hcHTTP, nil)
			if err != nil {
				return err
			}
			resp, err := client.Do(req)
			if err != nil {
				return err
			}
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
			if resp.StatusCode < 200 || resp.StatusCode >= 400 {
				return fmt.Errorf("http status %d", resp.StatusCode)
			}
			return nil
		case hc.TCP != "":
			port := portsMap[hc.TCP]
			d := net.Dialer{Timeout: 1 * time.Second}
			conn, err := d.DialContext(hcCtx, "tcp", fmt.Sprintf("127.0.0.1:%d", port))
			if err != nil {
				return err
			}
			_ = conn.Close()
			return nil
		case len(hcCmd) > 0:
			cmd := exec.CommandContext(hcCtx, hcCmd[0], hcCmd[1:]...)
			if workdir != "" {
				cmd.Dir = workdir
			}
			cmd.Env = cmdEnv
			if err := sandbox.WrapWith(cmd, m.sandboxPolicy()); err != nil {
				return err
			}
			out, err := cmd.CombinedOutput()
			if err != nil {
				return fmt.Errorf("%v (%s)", err, strings.TrimSpace(string(out)))
			}
			return nil
		default:
			return nil
		}
	}

	var lastProbeErr error
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ps.exitedCh:
			return true, fmt.Errorf("process %q exited before becoming healthy (%s)", proc.Name, ps.exitSummary())
		default:
		}

		if err := checkOnce(); err == nil {
			// Guard against an immediate crash right as check returns.
			select {
			case <-ps.exitedCh:
				return true, fmt.Errorf("process %q exited right after check (%s)", proc.Name, ps.exitSummary())
			default:
				return false, nil
			}
		} else {
			lastProbeErr = err
		}

		select {
		case <-ps.exitedCh:
			return true, fmt.Errorf("process %q exited before becoming healthy (%s)", proc.Name, ps.exitSummary())
		case <-hcCtx.Done():
			if ctx.Err() != nil {
				return false, ctx.Err()
			}
			return false, fmt.Errorf("process %q failed healthcheck within %s: %v", proc.Name, timeout, lastProbeErr)
		case <-ticker.C:
		}
	}
}

func (p *procRuntimeState) exitSummary() string {
	if p.exitCode != nil && p.exitErr != "" {
		return fmt.Sprintf("exit=%d: %s", *p.exitCode, p.exitErr)
	}
	if p.exitCode != nil {
		return fmt.Sprintf("exit=%d", *p.exitCode)
	}
	if p.exitErr != "" {
		return p.exitErr
	}
	return "unknown error"
}

func (m *Manager) collectTail(ps *procRuntimeState) []string {
	m.mu.Lock()
	tail := append([]string(nil), ps.tail...)
	logPath := ps.logPath
	m.mu.Unlock()
	if diskTail := ReadLastLogLines(logPath, defaultTailLines); len(diskTail) > len(tail) {
		return diskTail
	}
	return tail
}

func (m *Manager) renderProcessSpec(
	proc schema.ProcessSpec,
	outputs map[string]any,
	portsMap map[string]int,
) (cmd []string, workdir string, envMap map[string]string, hcHTTP string, hcCmd []string, err error) {
	sess := map[string]any{
		"id":       m.opts.SessionID,
		"profile":  m.opts.Profile,
		"duration": m.opts.Duration,
	}
	if m.opts.Workspace != "" {
		sess["workspace"] = m.opts.Workspace
	}
	if m.opts.Home != "" {
		sess["home"] = m.opts.Home
	}
	data := map[string]any{
		"session": sess,
		"outputs": outputs,
		"vars":    m.opts.Vars,
		"ports":   portsMap,
	}
	render := func(name, raw string) (string, error) {
		if raw == "" || !tmpl.Has(raw) {
			return raw, nil
		}
		t, err := tmpl.Parse(name, raw)
		if err != nil {
			return "", err
		}
		var buf bytes.Buffer
		if err := t.Option("missingkey=error").Execute(&buf, data); err != nil {
			return "", err
		}
		return buf.String(), nil
	}

	cmd = make([]string, len(proc.Command))
	for i, arg := range proc.Command {
		r, rErr := render(fmt.Sprintf("processes.%s.command[%d]", proc.Name, i), arg)
		if rErr != nil {
			return nil, "", nil, "", nil, rErr
		}
		cmd[i] = r
	}

	if proc.Workdir != "" {
		workdir, err = render(fmt.Sprintf("processes.%s.workdir", proc.Name), proc.Workdir)
		if err != nil {
			return nil, "", nil, "", nil, err
		}
	} else {
		workdir = m.opts.Workspace
	}

	if len(proc.Env) > 0 {
		envMap = make(map[string]string, len(proc.Env))
		for k, v := range proc.Env {
			r, rErr := render(fmt.Sprintf("processes.%s.env.%s", proc.Name, k), v)
			if rErr != nil {
				return nil, "", nil, "", nil, rErr
			}
			envMap[k] = r
		}
	}

	if proc.Healthcheck != nil {
		if proc.Healthcheck.HTTP != "" {
			hcHTTP, err = render(fmt.Sprintf("processes.%s.healthcheck.http", proc.Name), proc.Healthcheck.HTTP)
			if err != nil {
				return nil, "", nil, "", nil, err
			}
		}
		if len(proc.Healthcheck.Command) > 0 {
			hcCmd = make([]string, len(proc.Healthcheck.Command))
			for i, arg := range proc.Healthcheck.Command {
				r, rErr := render(fmt.Sprintf("processes.%s.healthcheck.command[%d]", proc.Name, i), arg)
				if rErr != nil {
					return nil, "", nil, "", nil, rErr
				}
				hcCmd[i] = r
			}
		}
	}

	return cmd, workdir, envMap, hcHTTP, hcCmd, nil
}

// Stop sends stop to the supervisor daemon so all processes shut down in reverse order,
// waits for exit, and updates session_processes records.
func (m *Manager) Stop(ctx context.Context) error {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	if m.closed || m.detached.Load() {
		m.mu.Unlock()
		return nil
	}
	m.closed = true
	m.closing.Store(true)
	stdin := m.stdin
	m.stdin = nil
	started := append([]string(nil), m.startedOrder...)
	activeCopy := make(map[string]*procRuntimeState, len(m.active))
	maps.Copy(activeCopy, m.active)
	m.mu.Unlock()

	if stdin != nil {
		if b, err := json.Marshal(supervisorCmd{Type: "stop"}); err == nil {
			_, _ = stdin.Write(append(b, '\n'))
		}
		_ = stdin.Close()
	}

	waitDeadline := 30 * time.Second
	if dl, ok := ctx.Deadline(); ok {
		if rem := time.Until(dl); rem > 0 && rem < waitDeadline {
			waitDeadline = rem
		}
	}

	select {
	case <-m.readLoopDone:
	case <-time.After(waitDeadline):
		if m.supPID > 1 {
			_, _ = StopVerifiedProcess(m.supPID, m.supPGID, m.supStartTime, "KILL", 2*time.Second)
		}
	}
	// The supervisor may have hung, or died without stopping anything. Stop whatever is still
	// running directly; after a clean stop these PIDs are gone and nothing is signalled.
	for i := len(started) - 1; i >= 0; i-- {
		ps := activeCopy[started[i]]
		if ps == nil {
			continue
		}
		m.mu.Lock()
		pid, pgid, startTime := ps.pid, ps.pgid, ps.startTime
		m.mu.Unlock()
		if pid > 1 {
			_, _ = StopVerifiedProcess(pid, pgid, startTime, "KILL", 2*time.Second)
		}
	}

	if m.opts.Store != nil && m.opts.SessionID != "" {
		for _, name := range started {
			_ = m.opts.Store.UpdateSessionProcessState(context.Background(), m.opts.SessionID, name, "stopped", nil, "")
		}
		_ = m.opts.Store.UpdateSessionProcessState(context.Background(), m.opts.SessionID, "__supervisor__", "stopped", nil, "")
	}
	return nil
}

// Detach instructs the supervisor to keep running processes alive after Urumi closes stdin/exits.
func (m *Manager) Detach(_ context.Context) error {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	if m.closed || m.detached.Load() {
		m.mu.Unlock()
		return nil
	}
	m.detached.Store(true)
	stdin := m.stdin
	m.stdin = nil
	m.closed = true
	m.mu.Unlock()

	if stdin != nil {
		if b, err := json.Marshal(supervisorCmd{Type: "detach"}); err == nil {
			_, _ = stdin.Write(append(b, '\n'))
		}
		select {
		case <-m.detachedCh:
		case <-time.After(2 * time.Second):
		}
		_ = stdin.Close()
	}
	return nil
}

// ResolveExecutable locates binName relative to packDir/workdir when it contains a path separator,
// or searches entries in pathValue (PATH-formatted) for an executable regular file.
func ResolveExecutable(binName, pathValue, packDir, workdir string) (string, error) {
	if binName == "" {
		return "", errors.New("empty executable name")
	}
	if runtime.GOOS == "windows" && filepath.Ext(binName) == "" {
		// Packs name programs without a suffix, such as `vault`.
		for _, ext := range []string{".exe", ".com", ".bat", ".cmd"} {
			if found, err := ResolveExecutable(binName+ext, pathValue, packDir, workdir); err == nil {
				return found, nil
			}
		}
	}
	isExec := func(p string) bool {
		info, err := os.Stat(p)
		if err != nil || info.IsDir() {
			return false
		}
		if runtime.GOOS == "windows" {
			return true
		}
		return info.Mode().Perm()&0o111 != 0
	}
	if strings.ContainsAny(binName, `/\`) {
		if filepath.IsAbs(binName) {
			if isExec(binName) {
				return binName, nil
			}
			return "", fmt.Errorf("executable %q not found or not executable", binName)
		}
		for _, base := range []string{packDir, workdir} {
			if base == "" {
				continue
			}
			cand := filepath.Clean(filepath.Join(base, binName))
			if isExec(cand) {
				return cand, nil
			}
		}
		if isExec(binName) {
			if abs, err := filepath.Abs(binName); err == nil {
				return abs, nil
			}
			return binName, nil
		}
		return "", fmt.Errorf("executable %q not found", binName)
	}

	for _, dir := range filepath.SplitList(pathValue) {
		if dir == "" {
			dir = "."
		}
		cand := filepath.Join(dir, binName)
		if isExec(cand) {
			return cand, nil
		}
	}
	return "", fmt.Errorf("executable %q not found in PATH", binName)
}

func appendTail(tail []string, line string, limit int) []string {
	tail = append(tail, line)
	if len(tail) > limit {
		drop := len(tail) - limit
		copy(tail, tail[drop:])
		tail = tail[:limit]
	}
	return tail
}

func formatOutputsEnv(outputs map[string]any) map[string]string {
	if len(outputs) == 0 {
		return nil
	}
	out := make(map[string]string, len(outputs))
	for k, v := range outputs {
		if v == nil {
			continue
		}
		sanitized := strings.Map(func(r rune) rune {
			if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
				return r
			}
			return '_'
		}, strings.ToUpper(k))
		if sanitized != "" {
			out["URUMI_OUTPUT_"+sanitized] = fmt.Sprint(v)
		}
	}
	return out
}
