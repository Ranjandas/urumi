package packtest

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Ranjandas/urumi/internal/engine"
	"github.com/Ranjandas/urumi/internal/grader"
	"github.com/Ranjandas/urumi/internal/pack"
	"github.com/Ranjandas/urumi/internal/runcmd"
	"github.com/Ranjandas/urumi/internal/sandbox"
	"github.com/Ranjandas/urumi/internal/store"
	"github.com/Ranjandas/urumi/internal/supervisor"
	pkgdriver "github.com/Ranjandas/urumi/pkg/driver"
	"github.com/Ranjandas/urumi/pkg/schema"
)

// Options configures end-to-end automated testing of an pack.
type Options struct {
	PackDir          string
	Profile          string
	Registry         *pkgdriver.Registry
	Store            *store.Store
	SupervisorBinary string
	KeepOnFail       bool
	// ProcessLogs shows the output of the profile's supervised processes as it comes. Without it, the
	// output goes only to each process's log file, and its last lines show when a process stops or the
	// test fails.
	ProcessLogs bool
	Log         func(string)
}

// processLogTailLines is how many of a process's last log lines pack test shows when it stops early or
// the test fails.
const processLogTailLines = 20

// BaselinePassingCheck identifies a grading check that already passed before any solution ran.
type BaselinePassingCheck struct {
	QuestionID    string `json:"questionId"`
	QuestionTitle string `json:"questionTitle"`
	CheckID       string `json:"checkId"`
	Description   string `json:"description,omitempty"`
}

// Report summarizes validation, baseline failure, solve-all execution, and solved grading.
type Report struct {
	PackDir               string                 `json:"packDir"`
	PackID                string                 `json:"packId"`
	Profile               string                 `json:"profile"`
	Driver                string                 `json:"driver"`
	SessionID             string                 `json:"sessionId"`
	StateDir              string                 `json:"stateDir,omitempty"`
	Passed                bool                   `json:"passed"`
	FailureReason         string                 `json:"failureReason,omitempty"`
	BaselinePassingChecks []BaselinePassingCheck `json:"baselinePassingChecks,omitempty"`
	BaselineReport        *grader.Report         `json:"baselineReport,omitempty"`
	SolvedReport          *grader.Report         `json:"solvedReport,omitempty"`
	DurationMs            int64                  `json:"durationMs"`
}

// Run executes an end-to-end CI test on a pack:
// validate -> provision -> baseline grade (must fail) -> solve-all.sh -> solved grade (must 100% pass) -> teardown.
func Run(ctx context.Context, opts Options) (*Report, error) {
	start := time.Now()
	logLine := opts.Log
	if logLine == nil {
		logLine = func(string) {}
	}

	absPack, err := filepath.Abs(opts.PackDir)
	if err != nil {
		return nil, fmt.Errorf("resolve pack dir: %w", err)
	}

	report := &Report{
		PackDir: absPack,
	}
	defer func() {
		report.DurationMs = time.Since(start).Milliseconds()
	}()

	logLine("[validate] validating the scenario's schema and references...")
	valRep, err := pack.Validate(absPack)
	if err != nil {
		report.FailureReason = err.Error()
		return report, err
	}
	if !valRep.Valid {
		msg := fmt.Sprintf("pack validation failed (%d issue(s))", len(valRep.Issues))
		if len(valRep.Issues) > 0 {
			msg += ": " + valRep.Issues[0].Path + " " + valRep.Issues[0].Message
		}
		report.FailureReason = msg
		return report, errors.New(msg)
	}

	p, err := pack.Load(absPack)
	if err != nil {
		report.FailureReason = err.Error()
		return report, err
	}
	report.PackID = p.Metadata.ID

	profName, profSpec, err := selectProfile(p, opts.Profile)
	if err != nil {
		report.FailureReason = err.Error()
		return report, err
	}
	report.Profile = profName
	report.Driver = profSpec.Driver

	if opts.Registry == nil {
		err := errors.New("driver registry is required")
		report.FailureReason = err.Error()
		return report, err
	}
	drv, ok := opts.Registry.Get(profSpec.Driver)
	if !ok {
		err := fmt.Errorf("unknown infrastructure driver %q", profSpec.Driver)
		report.FailureReason = err.Error()
		return report, err
	}
	if err := engine.CheckDriverEnvCapability(ctx, drv, profSpec.Env); err != nil {
		report.FailureReason = err.Error()
		return report, err
	}

	sessionID := newPackTestSessionID()
	report.SessionID = sessionID

	stateDir, err := os.MkdirTemp("", "urumi-packtest-*")
	if err != nil {
		report.FailureReason = fmt.Sprintf("create temp state dir: %v", err)
		return report, err
	}
	report.StateDir = stateDir
	// The pack's commands on this computer run in the sandbox when it is on, with what the profile asks
	// for. So do the solution scripts of exec labs; other labs' solutions drive their containers or
	// machines with Docker or a cluster tool, which the sandbox keeps away from the pack's own commands.
	review := pack.Review(absPack, p, profName, sandbox.Enabled())
	perms, err := sandbox.PermissionsOf(profSpec.Sandbox)
	if err == nil {
		perms.Checks = &review.Checks
		err = sandbox.Record(stateDir, perms)
	}
	if err != nil {
		report.FailureReason = fmt.Sprintf("record the sandbox permissions: %v", err)
		_ = os.RemoveAll(stateDir)
		return report, err
	}
	ctx = sandbox.WithPolicy(ctx, sandbox.ForSession(stateDir, absPack))

	envState, err := engine.PrepareSessionEnvPass1(stateDir, sessionID, p.Metadata.ID, absPack, profName, p.Settings.Duration, profSpec)
	if err != nil {
		report.FailureReason = fmt.Sprintf("prepare session environment: %v", err)
		_ = os.RemoveAll(stateDir)
		return report, err
	}

	sessCtx := pkgdriver.SessionContext{
		SessionID:  sessionID,
		PackID:     p.Metadata.ID,
		ScenarioID: p.Metadata.ID,
		PackDir:    absPack,
		Profile:    profName,
		StateDir:   stateDir,
		Env:        envState.HostEnv,
		CleanEnv:   envState.CleanEnv,
	}
	drvCfg := pkgdriver.DriverConfig{
		Driver:        profSpec.Driver,
		Config:        profSpec.Config,
		Targets:       profSpec.Targets,
		OutputMapping: profSpec.OutputMapping,
		Preflight:     p.Settings.Preflight,
	}

	provisioned := false
	var supMgr *supervisor.Manager
	var targetsMap map[string]pkgdriver.TargetEndpoint
	var mergedOutputs map[string]any
	var hookEnv map[string]string

	// shownTails records the processes whose last log lines were already shown, so a failed test
	// doesn't show them twice.
	var shownTails sync.Map
	showTail := func(name string, lines []string) {
		if len(lines) > processLogTailLines {
			lines = lines[len(lines)-processLogTailLines:]
		}
		if len(lines) == 0 {
			return
		}
		if _, loaded := shownTails.LoadOrStore(name, true); loaded {
			return
		}
		logLine(fmt.Sprintf("[process:%s] last %d log lines:", name, len(lines)))
		for _, line := range lines {
			logLine(fmt.Sprintf("[%s] %s", name, line))
		}
	}

	defer func() {
		if supMgr != nil && !report.Passed && !opts.ProcessLogs {
			for _, proc := range profSpec.Processes {
				showTail(proc.Name, supervisor.ReadLastLogLines(supervisor.LogPath(stateDir, proc.Name), processLogTailLines))
			}
		}
		if opts.KeepOnFail && !report.Passed {
			if supMgr != nil {
				_ = supMgr.Detach(context.Background())
				logLine(fmt.Sprintf("[cleanup] process logs are in %s", filepath.Join(stateDir, "logs")))
			}
			logLine(fmt.Sprintf("[cleanup] --keep-on-fail set; preserving lab environment at %s", stateDir))
			return
		}
		tdCtx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		teardownOK := true
		var stopProcFn func(context.Context) error
		if supMgr != nil {
			stopProcFn = supMgr.Stop
		}
		if provisioned {
			logLine("[cleanup] tearing down provisioned lab environment...")
			if tdErr := engine.TeardownLab(tdCtx, engine.TeardownOptions{
				SessionID:          sessionID,
				PackDir:            absPack,
				Driver:             drv,
				SessionCtx:         sessCtx,
				Hooks:              profSpec.Hooks,
				HookVars:           maps.Clone(envState.Vars),
				Outputs:            mergedOutputs,
				Targets:            targetsMap,
				SessionEnv:         envState.HostEnv,
				CleanEnv:           envState.CleanEnv,
				SessionWorkspace:   envState.Workspace,
				SessionHome:        envState.Home,
				StopProcesses:      stopProcFn,
				Log:                logLine,
				WarnOnlyOnPreStop:  true,
				WarnOnlyOnPostStop: true,
			}); tdErr != nil {
				teardownOK = false
				logLine("[cleanup] teardown warning: " + tdErr.Error())
			}
		} else if stopProcFn != nil {
			if spErr := stopProcFn(tdCtx); spErr != nil {
				teardownOK = false
				logLine("[cleanup] process cleanup warning: " + spErr.Error())
			}
		}
		if teardownOK {
			_ = engine.RemoveSessionDirs(stateDir)
			_ = os.RemoveAll(stateDir)
		} else {
			logLine(fmt.Sprintf("[cleanup] teardown failed; preserving session folders at %s", stateDir))
		}
	}()

	logLine(fmt.Sprintf("[preflight] running preflight checks (profile=%s driver=%s)...", profName, profSpec.Driver))
	tools := engine.DefaultToolCache()
	preflightRes, err := engine.RunPreflight(ctx, drv, drvCfg, absPack, stateDir, profSpec, tools)
	if err != nil {
		report.FailureReason = fmt.Sprintf("preflight: %v", err)
		return report, err
	}
	for _, res := range preflightRes {
		if !res.OK {
			err := fmt.Errorf("preflight check %q failed: %s", res.Name, res.Message)
			report.FailureReason = err.Error()
			return report, err
		}
		if res.Warning {
			logLine(fmt.Sprintf("[preflight] warning: %s: %s", res.Name, res.Message))
		}
	}

	if len(profSpec.Tools) > 0 {
		plans := engine.PlanTools(ctx, profSpec, tools)
		for _, line := range engine.DescribeToolPlans(plans) {
			logLine("[tools] " + line)
		}
		dirs, err := engine.FetchTools(ctx, plans, tools, nil)
		if err != nil {
			report.FailureReason = fmt.Sprintf("tools: %v", err)
			return report, err
		}
		if err := sandbox.RecordTools(stateDir, dirs); err != nil {
			report.FailureReason = fmt.Sprintf("tools: %v", err)
			return report, err
		}
		engine.ApplyToolDirs(envState, dirs)
		sessCtx.Env = envState.HostEnv
		ctx = sandbox.WithPolicy(ctx, sandbox.ForSession(stateDir, absPack))
	}

	var hookOutputs map[string]any
	if len(profSpec.Hooks.PreStart) > 0 {
		logLine("[pre_start] running pre_start hooks...")
		hr, err := engine.RunHooksWithOptions(ctx, engine.HookRunOptions{
			Phase:            "pre_start",
			SessionID:        sessionID,
			PackDir:          absPack,
			Hooks:            profSpec.Hooks.PreStart,
			SessionEnv:       envState.HostEnv,
			ProfileVars:      envState.Vars,
			CleanEnv:         envState.CleanEnv,
			SessionWorkspace: envState.Workspace,
			SessionHome:      envState.Home,
			InitialEnv:       hookEnv,
			LogSink:          logLine,
		})
		if err != nil {
			report.FailureReason = fmt.Sprintf("pre_start hook: %v", err)
			return report, err
		}
		hookEnv = hr.Env
		hookOutputs = hr.Outputs
		engine.UpdateAfterPreStartHooks(envState, profSpec, hookEnv)
		sessCtx.Env = envState.HostEnv
	}

	var procBindings []supervisor.TargetPortBinding
	if len(profSpec.Processes) > 0 {
		if opts.ProcessLogs {
			logLine("[processes] starting supervised lab processes...")
		} else {
			logLine("[processes] starting supervised lab processes (their output shows only if one stops or the test fails; add --process-logs to see all of it)...")
		}
		startedMgr, procRes, procErr := supervisor.StartProcesses(ctx, supervisor.StartOptions{
			SessionID:        sessionID,
			PackID:           p.Metadata.ID,
			PackDir:          absPack,
			Profile:          profName,
			Duration:         p.Settings.Duration,
			Workspace:        envState.Workspace,
			Home:             envState.Home,
			StateDir:         stateDir,
			Vars:             envState.Vars,
			HostEnv:          envState.HostEnv,
			CleanEnv:         envState.CleanEnv,
			Outputs:          hookOutputs,
			Processes:        profSpec.Processes,
			Store:            opts.Store,
			SupervisorBinary: opts.SupervisorBinary,
			LogSink:          logLine,
			HideLogs:         !opts.ProcessLogs,
			OnProcessExit: func(info supervisor.ProcessExitInfo) {
				why := info.Error
				if info.ExitCode != nil {
					why = fmt.Sprintf("exit code %d", *info.ExitCode)
				}
				logLine(fmt.Sprintf("[process:%s] stopped unexpectedly (%s)", info.Name, why))
				if !opts.ProcessLogs {
					showTail(info.Name, info.LogTail)
				}
			},
		})
		if procErr != nil {
			report.FailureReason = fmt.Sprintf("processes: %v", procErr)
			return report, procErr
		}
		supMgr = startedMgr
		procBindings = procRes.TargetBindings
		if len(procRes.Outputs) > 0 {
			if hookOutputs == nil {
				hookOutputs = make(map[string]any, len(procRes.Outputs))
			}
			for k, v := range procRes.Outputs {
				hookOutputs[k] = v
			}
			sessCtx.Env = pkgdriver.BuildEnvMap(nil, nil, sessCtx.Env, engine.FormatOutputsEnv(procRes.Outputs))
		}
	}

	logLine("[provision] provisioning lab environment...")
	// Resources may exist even if the driver returns an error, so cleanup has to run from here on.
	provisioned = true
	prov, err := drv.Provision(ctx, sessCtx, drvCfg, logLine)
	if err != nil {
		report.FailureReason = fmt.Sprintf("provision: %v", err)
		return report, err
	}

	mergedOutputs = make(map[string]any, len(prov.Outputs)+len(hookOutputs))
	for k, v := range prov.Outputs {
		mergedOutputs[k] = v
	}
	for k, v := range hookOutputs {
		mergedOutputs[k] = v
	}

	provTargets := engine.ApplyProcessTargetBindings(profSpec, prov.Targets, procBindings)
	var rc engine.RuntimeContext
	_, targetsMap, rc, err = engine.PrepareSessionEnvPass2(envState, profSpec, provTargets, mergedOutputs, hookEnv)
	if err != nil {
		report.FailureReason = fmt.Sprintf("render templates: %v", err)
		return report, err
	}
	sessCtx.Env = envState.HostEnv
	sessCtx.CleanEnv = envState.CleanEnv

	if len(profSpec.Hooks.PostStart) > 0 {
		logLine("[post_start] running post_start hooks...")
		targetExec := engine.NewTargetExecFuncWithEnv(drv, targetsMap, envState.HostEnv, envState.CleanEnv)
		hr, err := engine.RunHooksWithOptions(ctx, engine.HookRunOptions{
			Phase:            "post_start",
			SessionID:        sessionID,
			PackDir:          absPack,
			Hooks:            profSpec.Hooks.PostStart,
			SessionEnv:       envState.HostEnv,
			ProfileVars:      envState.Vars,
			CleanEnv:         envState.CleanEnv,
			SessionWorkspace: envState.Workspace,
			SessionHome:      envState.Home,
			InitialEnv:       hookEnv,
			InitialOutputs:   mergedOutputs,
			TargetExec:       targetExec,
			LogSink:          logLine,
		})
		if err != nil {
			report.FailureReason = fmt.Sprintf("post_start hook: %v", err)
			return report, err
		}
		hookEnv = hr.Env
		mergedOutputs = hr.Outputs
		if err := engine.ApplyPostStartHooks(envState, profSpec, mergedOutputs, hookEnv, targetsMap); err != nil {
			report.FailureReason = fmt.Sprintf("post_start hook: %v", err)
			return report, err
		}
		sessCtx.Env = envState.HostEnv
	}

	rc = buildPackRuntimeContext(sessionID, profName, p.Settings.Duration, envState.Workspace, envState.Home, targetsMap, mergedOutputs, envState.Vars)
	if _, err := engine.RenderScenario(absPack, p, profName, rc); err != nil {
		report.FailureReason = fmt.Sprintf("render templates: %v", err)
		return report, err
	}

	logLine("[baseline] grading untouched environment (expecting failure)...")
	baseline := grader.Grade(ctx, grader.Options{
		SessionID: sessionID,
		PackDir:   absPack,
		Mode:      "practice",
		Pack:      p,
		Answers:   map[string]store.AnswerRecord{},
		Runtime:   rc,
		Driver:    drv,
		Targets:   targetsMap,
		BaseEnv:   envState.HostEnv,
		CleanEnv:  envState.CleanEnv,
	})
	report.BaselineReport = baseline
	logWarnings(logLine, "baseline", baseline)
	for _, q := range baseline.Questions {
		for _, c := range q.Checks {
			if !c.Passed {
				continue
			}
			report.BaselinePassingChecks = append(report.BaselinePassingChecks, BaselinePassingCheck{
				QuestionID:    q.QuestionID,
				QuestionTitle: q.Title,
				CheckID:       c.CheckID,
				Description:   c.Description,
			})
			detail := c.Description
			if detail == "" {
				detail = c.Expected
			}
			logLine(fmt.Sprintf("[baseline] WARNING: check %s/%s already passed at baseline (%s)", q.QuestionID, c.CheckID, detail))
		}
	}

	if baseline.Passed {
		err := fmt.Errorf("baseline grade unexpectedly passed (%.1f/%.1f >= %.1f%%)", baseline.Score, baseline.MaxScore, baseline.PassingScore)
		report.FailureReason = err.Error()
		return report, err
	}
	if hasAllLabQuestionsPassing(baseline) {
		err := errors.New("all lab questions passed at baseline before running solution")
		report.FailureReason = err.Error()
		return report, err
	}
	logLine(fmt.Sprintf("[baseline] OK (scored %.1f/%.1f, %.1f%%)", baseline.Score, baseline.MaxScore, baseline.Percentage))

	hasLabQuestions := false
	for _, q := range p.Questions {
		if q.Type == "lab" {
			hasLabQuestions = true
			break
		}
	}

	solveScript := filepath.Join(absPack, "solutions", "solve-all.sh")
	if _, statErr := os.Stat(solveScript); statErr == nil {
		logLine("[solve] executing solutions/solve-all.sh...")
		if err := runSolveScript(ctx, profSpec.Driver == "exec", absPack, solveScript, sessionID, profName, mergedOutputs, envState.Vars, hookEnv, envState.HostEnv, envState.CleanEnv, envState.Workspace, envState.Home, logLine); err != nil {
			report.FailureReason = err.Error()
			return report, err
		}
	} else if hasLabQuestions {
		err := fmt.Errorf("solutions/solve-all.sh not found in %s", absPack)
		report.FailureReason = err.Error()
		return report, err
	}

	solvedAnswers := buildCanonicalAnswers(p)
	logLine("[solved] grading solved environment (expecting 100% pass)...")
	scrubber := grader.NewScrubber()
	solved := grader.Grade(ctx, grader.Options{
		Scrubber:  scrubber,
		SessionID: sessionID,
		PackDir:   absPack,
		Mode:      "practice",
		Pack:      p,
		Answers:   solvedAnswers,
		Runtime:   rc,
		Driver:    drv,
		Targets:   targetsMap,
		BaseEnv:   envState.HostEnv,
		CleanEnv:  envState.CleanEnv,
	})
	report.SolvedReport = solved
	logWarnings(logLine, "solved", solved)
	if short := scrubber.ShortValues(); len(short) > 0 {
		logLine(fmt.Sprintf("[solved] WARNING: results show the value of %s, because it is very short. Set secret: true on its envFrom source to hide it, or secret: false if it isn't a secret", strings.Join(short, ", ")))
	}

	if !solved.Passed || solved.Score < solved.MaxScore {
		err := fmt.Errorf("solved grade did not achieve 100%% (passed=%v incomplete=%v errors=%d score=%.1f/%.1f)", solved.Passed, solved.IsIncomplete(), solved.EffectiveErrorCount(), solved.Score, solved.MaxScore)
		report.FailureReason = err.Error()
		return report, err
	}

	report.Passed = true
	logLine(fmt.Sprintf("[solved] PASS (%.1f/%.1f, %.1f%%)", solved.Score, solved.MaxScore, solved.Percentage))
	return report, nil
}

// logWarnings shows the mistakes that grading found in the checks themselves.
func logWarnings(logLine func(string), phase string, rep *grader.Report) {
	for _, q := range rep.Questions {
		for _, c := range q.Checks {
			if c.Warning != "" {
				logLine(fmt.Sprintf("[%s] WARNING: check %s/%s: %s", phase, q.QuestionID, c.CheckID, c.Warning))
			}
		}
	}
}

func selectProfile(p *schema.Scenario, requested string) (string, schema.ProfileSpec, error) {
	if p == nil || len(p.Infrastructure.Profiles) == 0 {
		return "", schema.ProfileSpec{}, errors.New("the scenario defines no infrastructure profiles")
	}
	name := strings.TrimSpace(requested)
	if name == "" {
		name = strings.TrimSpace(p.Infrastructure.DefaultProfile)
	}
	if name == "" {
		keys := make([]string, 0, len(p.Infrastructure.Profiles))
		for k := range p.Infrastructure.Profiles {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		name = keys[0]
	}
	spec, ok := p.Infrastructure.Profiles[name]
	if !ok {
		return "", schema.ProfileSpec{}, fmt.Errorf("unknown infrastructure profile %q", name)
	}
	return name, spec, nil
}

func buildPackRuntimeContext(
	sessionID, profile, duration, workspace, home string,
	targets map[string]pkgdriver.TargetEndpoint,
	outputs map[string]any,
	vars map[string]string,
) engine.RuntimeContext {
	ti := make(map[string]engine.TargetInfo, len(targets))
	for id, ep := range targets {
		ti[id] = engine.TargetInfo{
			ID:         ep.ID,
			Label:      ep.Label,
			Host:       ep.Host,
			PublicHost: ep.PublicHost,
			Ports:      ep.Ports,
			URLs:       ep.URLs,
			Metadata:   ep.Metadata,
		}
	}
	sessMap := map[string]any{
		"id":       sessionID,
		"profile":  profile,
		"duration": duration,
	}
	if workspace != "" {
		sessMap["workspace"] = workspace
	}
	if home != "" {
		sessMap["home"] = home
	}
	return engine.RuntimeContext{
		Session: sessMap,
		Targets: ti,
		Outputs: outputs,
		Vars:    vars,
	}
}

func hasAllLabQuestionsPassing(rep *grader.Report) bool {
	if rep == nil {
		return false
	}
	labCount := 0
	for _, q := range rep.Questions {
		if q.Type == "lab" {
			labCount++
			if !q.Passed {
				return false
			}
		}
	}
	return labCount > 0
}

func buildCanonicalAnswers(p *schema.Scenario) map[string]store.AnswerRecord {
	out := make(map[string]store.AnswerRecord)
	if p == nil {
		return out
	}
	for _, q := range p.Questions {
		if q.Answer == nil {
			continue
		}
		switch q.Type {
		case "single_choice", "multi_choice":
			out[q.ID] = store.AnswerRecord{
				QuestionID: q.ID,
				Selected:   append([]string(nil), q.Answer.Correct...),
			}
		case "short_answer":
			if len(q.Answer.Accepted) > 0 {
				out[q.ID] = store.AnswerRecord{
					QuestionID: q.ID,
					TextAnswer: q.Answer.Accepted[0],
				}
			}
		}
	}
	return out
}

func runSolveScript(
	ctx context.Context,
	sandboxed bool,
	packDir, scriptPath, sessionID, profile string,
	outputs map[string]any,
	profileVars map[string]string,
	hookEnv map[string]string,
	sessionEnv map[string]string,
	cleanEnv bool,
	workspace, home string,
	logLine func(string),
) error {
	cmd := exec.CommandContext(ctx, "sh", scriptPath)
	cmd.Dir = packDir

	var base []string
	if !cleanEnv {
		base = os.Environ()
	}
	metaEnv := map[string]string{
		"URUMI_SESSION_ID": sessionID,
		"URUMI_PACK_DIR":   packDir,
		"URUMI_PROFILE":    profile,
	}
	if workspace != "" {
		metaEnv["URUMI_SESSION_WORKSPACE"] = workspace
	}
	if home != "" {
		metaEnv["URUMI_SESSION_HOME"] = home
	}
	cmd.Env = pkgdriver.BuildEnv(base, nil, profileVars, sessionEnv, hookEnv, engine.FormatOutputsEnv(outputs), metaEnv)
	if sandboxed {
		if err := sandbox.Wrap(ctx, cmd); err != nil {
			return fmt.Errorf("solutions/solve-all.sh: %w", err)
		}
	}

	out, err := runcmd.Run(ctx, cmd, runcmd.Options{
		Combined: true,
		OnLine:   func(line string) { logLine("  [solve-all] " + strings.TrimSpace(line)) },
	})
	if err != nil {
		return fmt.Errorf("solutions/solve-all.sh failed: %w (%s)", err, runcmd.Tail(out.Stdout))
	}
	return nil
}

func newPackTestSessionID() string {
	buf := make([]byte, 4)
	_, _ = rand.Read(buf)
	return "packtest-" + hex.EncodeToString(buf)
}
