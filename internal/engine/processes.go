package engine

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Ranjandas/urumi/internal/sandbox"
	"github.com/Ranjandas/urumi/internal/store"
	"github.com/Ranjandas/urumi/internal/supervisor"
	"github.com/Ranjandas/urumi/internal/tmpl"
	"github.com/Ranjandas/urumi/pkg/driver"
	"github.com/Ranjandas/urumi/pkg/schema"
)

// PreflightProcesses verifies executable availability for declared profile processes,
// honoring profile env.inherit / env.allow / env.set PATH settings.
func PreflightProcesses(packDir string, prof schema.ProfileSpec) []driver.PreflightResult {
	if len(prof.Processes) == 0 {
		return nil
	}

	envMap := driver.BuildEnvMap(os.Environ(), prof.Env)
	if prof.Env != nil {
		if pathSet, ok := prof.Env.Set["PATH"]; ok && !tmpl.Has(pathSet) {
			envMap["PATH"] = pathSet
		}
	}
	basePath := envMap["PATH"]

	// Supervised processes always run on the computer, in the sandbox unless it is off.
	perms, permsErr := sandbox.PermissionsOf(prof.Sandbox)
	hostSandboxed := permsErr == nil && sandbox.Applies(perms)

	results := make([]driver.PreflightResult, 0, len(prof.Processes))
	for _, proc := range prof.Processes {
		if len(proc.Command) == 0 {
			continue
		}
		rawBin := proc.Command[0]
		if tmpl.Has(rawBin) {
			continue
		}
		procPath := basePath
		if proc.Env != nil {
			if p, ok := proc.Env["PATH"]; ok && !tmpl.Has(p) {
				procPath = p
			}
		}
		// A program named without a folder is found on PATH. In the sandbox, folders it hides, such as
		// the home folder, don't count, so check them out here instead of failing at Start.
		sandboxed := hostSandboxed && !strings.ContainsAny(rawBin, `/\`)
		lookPath := procPath
		if sandboxed {
			lookPath = sandbox.VisiblePathList(procPath)
		}
		resolved, err := supervisor.ResolveExecutable(rawBin, lookPath, packDir, "")
		if err != nil && sandboxed {
			if other, otherErr := supervisor.ResolveExecutable(rawBin, procPath, packDir, ""); otherErr == nil {
				results = append(results, driver.PreflightResult{
					Name:    "process." + proc.Name,
					OK:      false,
					Message: fmt.Sprintf("%q for process %q is installed in %s, but Urumi's sandbox can't run programs from there", rawBin, proc.Name, filepath.Dir(other)),
					FixHint: hiddenProgramHint(filepath.Base(rawBin)),
				})
				continue
			}
		}
		if err != nil {
			results = append(results, driver.PreflightResult{
				Name:    "process." + proc.Name,
				OK:      false,
				Message: fmt.Sprintf("command %q for process %q could not be found: %v", rawBin, proc.Name, err),
				FixHint: fmt.Sprintf("Install %q or ensure it is on PATH allowed by profile env", filepath.Base(rawBin)),
			})
			continue
		}
		results = append(results, driver.PreflightResult{
			Name:    "process." + proc.Name,
			OK:      true,
			Message: fmt.Sprintf("Found %q at %s", rawBin, resolved),
		})
	}
	return results
}

// ApplyProcessTargetBindings updates provisioned TargetEndpoints with URLs/ports from
// supervised processes declaring `target` (and optional `port`), creating the endpoint from
// profile specs if the driver did not emit it dynamically.
func ApplyProcessTargetBindings(
	prof schema.ProfileSpec,
	targets map[string]driver.TargetEndpoint,
	bindings []supervisor.TargetPortBinding,
) map[string]driver.TargetEndpoint {
	out := make(map[string]driver.TargetEndpoint, len(targets)+len(bindings))
	for k, v := range targets {
		out[k] = v
	}
	if len(bindings) == 0 {
		return out
	}

	specByID := make(map[string]schema.TargetSpec, len(prof.Targets))
	for _, ts := range prof.Targets {
		specByID[ts.ID] = ts
	}

	for _, b := range bindings {
		ep, exists := out[b.Target]
		if !exists {
			spec, ok := specByID[b.Target]
			if !ok {
				continue
			}
			ep = driver.TargetEndpoint{
				ID:           spec.ID,
				Label:        spec.Label,
				Default:      spec.Default,
				Host:         "127.0.0.1",
				Transport:    spec.Transport,
				Capabilities: spec.Capabilities,
			}
		}
		if ep.Host == "" {
			ep.Host = "127.0.0.1"
		}
		ep.Ports = maps.Clone(ep.Ports)
		if ep.Ports == nil {
			ep.Ports = make(map[string]int, 1)
		}
		ep.Ports[b.PortName] = b.PortNumber

		reqPath := strings.TrimSpace(ep.Transport.Path)
		if reqPath == "" {
			reqPath = "/"
		} else if !strings.HasPrefix(reqPath, "/") {
			reqPath = "/" + reqPath
		}
		boundURL := fmt.Sprintf("http://127.0.0.1:%d%s", b.PortNumber, reqPath)

		ep.URLs = maps.Clone(ep.URLs)
		if ep.URLs == nil {
			ep.URLs = make(map[string]string, 2)
		}
		if ep.URLs[b.PortName] == "" {
			ep.URLs[b.PortName] = boundURL
		}
		if ep.URLs["web"] == "" {
			ep.URLs["web"] = boundURL
		}
		out[b.Target] = ep
	}
	return out
}

// CleanupSessionProcesses stops any still-running supervised processes (and supervisor daemon)
// recorded in SQLite for sessionID, verifying process start times before signaling.
func CleanupSessionProcesses(ctx context.Context, st *store.Store, sessionID string, log driver.LogSink) error {
	if st == nil || sessionID == "" {
		return nil
	}
	recs, err := st.ListSessionProcesses(ctx, sessionID)
	if err != nil {
		return fmt.Errorf("list session processes for cleanup: %w", err)
	}

	var procs []store.SessionProcessRecord
	var supervisors []store.SessionProcessRecord
	for _, rec := range recs {
		if rec.State != "running" {
			continue
		}
		if rec.Role == "supervisor" {
			supervisors = append(supervisors, rec)
		} else {
			procs = append(procs, rec)
		}
	}
	if len(procs) == 0 && len(supervisors) == 0 {
		return nil
	}

	var errs []error
	stopOne := func(rec store.SessionProcessRecord) {
		status, sErr := supervisor.StopVerifiedProcess(rec.PID, rec.PGID, rec.StartTime, "TERM", 10*time.Second)
		switch status {
		case "mismatch":
			msg := fmt.Sprintf("start time mismatch for pid=%d (expected %q); skipped signal", rec.PID, rec.StartTime)
			if log != nil {
				log(fmt.Sprintf("[cleanup] process %s: %s", rec.Name, msg))
			}
			_ = st.UpdateSessionProcessState(context.Background(), sessionID, rec.Name, "gone", nil, msg)
		case "gone":
			if log != nil && rec.Role != "supervisor" {
				log(fmt.Sprintf("[cleanup] process %s (pid=%d) already exited", rec.Name, rec.PID))
			}
			_ = st.UpdateSessionProcessState(context.Background(), sessionID, rec.Name, "gone", nil, "")
		case "stopped", "killed":
			if log != nil && rec.Role != "supervisor" {
				log(fmt.Sprintf("[cleanup] %s process %s (pid=%d pgid=%d)", status, rec.Name, rec.PID, rec.PGID))
			}
			_ = st.UpdateSessionProcessState(context.Background(), sessionID, rec.Name, "stopped", nil, "")
		default:
			if sErr != nil {
				errs = append(errs, fmt.Errorf("stop process %q (pid=%d): %w", rec.Name, rec.PID, sErr))
			}
		}
	}

	for i := len(procs) - 1; i >= 0; i-- {
		stopOne(procs[i])
	}
	for i := len(supervisors) - 1; i >= 0; i-- {
		stopOne(supervisors[i])
	}

	if len(errs) > 0 {
		return errs[0]
	}
	return nil
}
