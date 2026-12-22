package engine

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/Ranjandas/urumi/internal/sandbox"

	"github.com/Ranjandas/urumi/pkg/driver"
	"github.com/Ranjandas/urumi/pkg/schema"
)

// NewTargetExecFunc returns a TargetExecFunc backed by drv and targets.
func NewTargetExecFunc(drv driver.Driver, targets map[string]driver.TargetEndpoint) TargetExecFunc {
	return NewTargetExecFuncWithEnv(drv, targets, nil, false)
}

// NewTargetExecFuncWithEnv returns a TargetExecFunc that applies sessionEnv and cleanEnv
// when executing hooks on host targets (local-pty), while keeping container/SSH hooks isolated.
func NewTargetExecFuncWithEnv(drv driver.Driver, targets map[string]driver.TargetEndpoint, sessionEnv map[string]string, cleanEnv bool) TargetExecFunc {
	if drv == nil {
		return nil
	}
	return func(ctx context.Context, targetID, cmd string, env map[string]string) (string, string, int, error) {
		target, ok := targets[targetID]
		if !ok {
			return "", "", 1, fmt.Errorf("unknown hook target %q", targetID)
		}
		reqEnv := env
		reqClean := false
		if driver.IsHostTarget(target) {
			reqEnv = driver.BuildEnvMap(nil, nil, sessionEnv, env)
			reqClean = cleanEnv
		}
		res, err := drv.Exec(ctx, target, driver.ExecRequest{
			Cmd:      "sh",
			Args:     []string{"-lc", cmd},
			Env:      reqEnv,
			CleanEnv: reqClean,
		})
		if err != nil {
			return "", "", 1, err
		}
		return res.Stdout, res.Stderr, res.ExitCode, nil
	}
}

// TeardownOptions configures shared pre_stop -> driver.Teardown -> post_stop execution.
type TeardownOptions struct {
	SessionID          string
	PackDir            string
	Driver             driver.Driver
	SessionCtx         driver.SessionContext
	Hooks              schema.HookGroups
	HookVars           map[string]string
	Outputs            map[string]any
	Targets            map[string]driver.TargetEndpoint
	SessionEnv         map[string]string
	CleanEnv           bool
	SessionWorkspace   string
	SessionHome        string
	StopProcesses      func(ctx context.Context) error
	Log                driver.LogSink
	WarnOnlyOnPreStop  bool
	WarnOnlyOnPostStop bool
}

// TeardownLab runs pre_stop hooks, Driver.Teardown, and post_stop hooks in order.
// A failing pre_stop hook never prevents Driver.Teardown or post_stop from running.
func TeardownLab(ctx context.Context, opts TeardownOptions) error {
	if _, ok := sandbox.FromContext(ctx); !ok && opts.SessionCtx.StateDir != "" {
		ctx = sandbox.WithPolicy(ctx, sandbox.ForSession(opts.SessionCtx.StateDir, opts.PackDir))
	}
	var errs []error
	var hookLog LogSink
	if opts.Log != nil {
		hookLog = LogSink(opts.Log)
	}

	if len(opts.Hooks.PreStop) > 0 {
		targetExec := NewTargetExecFuncWithEnv(opts.Driver, opts.Targets, opts.SessionEnv, opts.CleanEnv)
		if _, err := RunHooksWithOptions(ctx, HookRunOptions{
			Phase:            "pre_stop",
			SessionID:        opts.SessionID,
			PackDir:          opts.PackDir,
			Hooks:            opts.Hooks.PreStop,
			SessionEnv:       opts.SessionEnv,
			CleanEnv:         opts.CleanEnv,
			SessionWorkspace: opts.SessionWorkspace,
			SessionHome:      opts.SessionHome,
			InitialEnv:       opts.HookVars,
			InitialOutputs:   opts.Outputs,
			TargetExec:       targetExec,
			LogSink:          hookLog,
		}); err != nil {
			if opts.WarnOnlyOnPreStop {
				slog.Warn("a stop hook failed", "session", opts.SessionID, "phase", "pre_stop", "error", err)
				if opts.Log != nil {
					opts.Log(fmt.Sprintf("[cleanup] pre_stop warning: %v", err))
				}
			} else {
				errs = append(errs, fmt.Errorf("pre_stop hook: %w", err))
			}
		}
	}

	if opts.Driver != nil {
		if err := opts.Driver.Teardown(ctx, opts.SessionCtx, opts.Log); err != nil {
			errs = append(errs, err)
		}
	}

	if opts.StopProcesses != nil {
		if err := opts.StopProcesses(ctx); err != nil {
			errs = append(errs, err)
		}
	}

	if len(opts.Hooks.PostStop) > 0 {
		if _, err := RunHooksWithOptions(ctx, HookRunOptions{
			Phase:            "post_stop",
			SessionID:        opts.SessionID,
			PackDir:          opts.PackDir,
			Hooks:            opts.Hooks.PostStop,
			SessionEnv:       opts.SessionEnv,
			CleanEnv:         opts.CleanEnv,
			SessionWorkspace: opts.SessionWorkspace,
			SessionHome:      opts.SessionHome,
			InitialEnv:       opts.HookVars,
			InitialOutputs:   opts.Outputs,
			LogSink:          hookLog,
		}); err != nil {
			if opts.WarnOnlyOnPostStop {
				slog.Warn("a stop hook failed", "session", opts.SessionID, "phase", "post_stop", "error", err)
				if opts.Log != nil {
					opts.Log(fmt.Sprintf("[cleanup] post_stop warning: %v", err))
				}
			} else {
				errs = append(errs, fmt.Errorf("post_stop hook: %w", err))
			}
		}
	}

	if len(errs) == 1 {
		return errs[0]
	}
	return errors.Join(errs...)
}
