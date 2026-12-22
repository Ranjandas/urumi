package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/Ranjandas/urumi/internal/applog"
	"github.com/Ranjandas/urumi/internal/pack"
	"github.com/Ranjandas/urumi/internal/store"
	"github.com/Ranjandas/urumi/internal/supervisor"
	"github.com/Ranjandas/urumi/pkg/driver"
	"github.com/Ranjandas/urumi/pkg/schema"
)

// StrandedLab represents a session or driver-level orphan resource needing cleanup.
type StrandedLab struct {
	SessionID string `json:"sessionId"`
	PackID    string `json:"packId,omitempty"`
	PackDir   string `json:"packDir,omitempty"`
	Profile   string `json:"profile,omitempty"`
	Driver    string `json:"driver"`
	State     string `json:"state,omitempty"`
	StateDir  string `json:"stateDir,omitempty"`
	// OwnerPID is the running Urumi process that uses this lab, or 0 if there is none.
	OwnerPID int `json:"ownerPid,omitempty"`
	// Manual marks resources that look like an Urumi lab but that this installation has no record
	// of. They may belong to something else, so they are only listed and never removed.
	Manual    bool                    `json:"manual,omitempty"`
	Resources []driver.OrphanResource `json:"resources,omitempty"`
}

// Kept reports whether the candidate deliberately left this lab running.
func (l StrandedLab) Kept() bool {
	return l.State == string(StateKept)
}

// InUse reports whether a running Urumi process is using this lab.
func (l StrandedLab) InUse() bool {
	return l.OwnerPID != 0
}

// SplitInUse separates labs that a running Urumi process is using from all others.
func SplitInUse(labs []StrandedLab) (free, inUse []StrandedLab) {
	free, inUse = []StrandedLab{}, []StrandedLab{}
	for _, lab := range labs {
		if lab.InUse() {
			inUse = append(inUse, lab)
		} else {
			free = append(free, lab)
		}
	}
	return free, inUse
}

// SplitKept separates labs the candidate chose to keep from labs that were left behind.
func SplitKept(labs []StrandedLab) (stranded, kept []StrandedLab) {
	stranded, kept = []StrandedLab{}, []StrandedLab{}
	for _, lab := range labs {
		if lab.Kept() {
			kept = append(kept, lab)
		} else {
			stranded = append(stranded, lab)
		}
	}
	return stranded, kept
}

// SplitManual separates labs that Urumi can remove from those only the user can judge.
func SplitManual(labs []StrandedLab) (ours, manual []StrandedLab) {
	ours, manual = []StrandedLab{}, []StrandedLab{}
	for _, lab := range labs {
		if lab.Manual {
			manual = append(manual, lab)
		} else {
			ours = append(ours, lab)
		}
	}
	return ours, manual
}

// CleanupResult summarizes cleanup of one StrandedLab.
type CleanupResult struct {
	SessionID string `json:"sessionId"`
	Driver    string `json:"driver"`
	Cleaned   bool   `json:"cleaned"`
	DryRun    bool   `json:"dryRun,omitempty"`
	Error     string `json:"error,omitempty"`
}

// Reaper discovers and cleans up stranded lab sessions and orphan driver resources.
type Reaper struct {
	store    *store.Store
	drivers  *driver.Registry
	stateDir string

	unchecked []UncheckedDriver
}

// UncheckedDriver is a driver that couldn't look for labs, so there may be some that Discover didn't return.
type UncheckedDriver struct {
	Driver string `json:"driver"`
	Error  string `json:"error"`
}

// Unchecked returns the drivers that the last Discover couldn't check.
func (r *Reaper) Unchecked() []UncheckedDriver { return r.unchecked }

// NewReaper constructs a Reaper backed by st, driver registry, and session state directory.
func NewReaper(st *store.Store, drivers *driver.Registry, stateDir string) *Reaper {
	return &Reaper{
		store:    st,
		drivers:  drivers,
		stateDir: stateDir,
	}
}

// Discover collects active, orphaned and kept SQLite sessions and merges driver-level orphans.
// Use SplitManual to leave out resources that may not be ours, SplitInUse to leave out running scenarios and SplitKept to leave out labs the candidate chose to keep.
func (r *Reaper) Discover(ctx context.Context) ([]StrandedLab, error) {
	bySession := make(map[string]*StrandedLab)
	r.unchecked = []UncheckedDriver{}

	if r.store != nil {
		rows, err := r.store.ListActiveOrOrphanedSessions(ctx)
		if err != nil {
			return nil, fmt.Errorf("list active or orphaned sessions: %w", err)
		}
		for _, rec := range rows {
			stateDir := ""
			if r.stateDir != "" {
				stateDir = filepath.Join(r.stateDir, rec.ID)
			}
			ownerPID := 0
			if OwnerAlive(&rec) {
				ownerPID = rec.OwnerPID
			}
			bySession[rec.ID] = &StrandedLab{
				OwnerPID:  ownerPID,
				SessionID: rec.ID,
				PackID:    rec.PackID,
				PackDir:   rec.PackDir,
				Profile:   rec.Profile,
				Driver:    rec.Driver,
				State:     rec.State,
				StateDir:  stateDir,
			}
		}
	}

	if r.drivers != nil {
		for name, err := range r.drivers.Failed() {
			r.unchecked = append(r.unchecked, UncheckedDriver{Driver: name, Error: err.Error()})
		}
		for _, meta := range r.drivers.List() {
			drv, ok := r.drivers.Get(meta.Name)
			if !ok {
				continue
			}
			orphans, err := drv.DiscoverOrphans(ctx)
			if err != nil {
				// One driver, such as Docker when it is stopped, must not block the cleanup of the others.
				r.unchecked = append(r.unchecked, UncheckedDriver{Driver: meta.Name, Error: err.Error()})
				continue
			}
			for _, res := range orphans {
				sid := res.SessionID
				if sid == "" {
					sid = res.ID
				}
				lab, exists := bySession[sid]
				if !exists {
					stateDir := ""
					if r.stateDir != "" {
						stateDir = filepath.Join(r.stateDir, sid)
					}
					lab = &StrandedLab{
						SessionID: sid,
						Driver:    meta.Name,
						State:     string(StateOrphaned),
						StateDir:  stateDir,
						Manual:    res.Unverified && !r.knows(ctx, sid),
					}
					bySession[sid] = lab
				} else if !res.Unverified {
					lab.Manual = false
				}
				if lab.Driver == "" {
					lab.Driver = meta.Name
				}
				lab.Resources = append(lab.Resources, res)
			}
		}
	}

	slices.SortFunc(r.unchecked, func(a, b UncheckedDriver) int { return strings.Compare(a.Driver, b.Driver) })

	if r.store != nil {
		if procRows, err := r.store.ListActiveSessionProcesses(ctx); err == nil {
			for _, pr := range procRows {
				if pr.Role == "supervisor" {
					continue
				}
				lab, exists := bySession[pr.SessionID]
				if !exists {
					stateDir := ""
					if r.stateDir != "" {
						stateDir = filepath.Join(r.stateDir, pr.SessionID)
					}
					if rec, rErr := r.store.GetSession(ctx, pr.SessionID); rErr == nil {
						ownerPID := 0
						if OwnerAlive(rec) {
							ownerPID = rec.OwnerPID
						}
						lab = &StrandedLab{
							OwnerPID:  ownerPID,
							SessionID: rec.ID,
							PackID:    rec.PackID,
							PackDir:   rec.PackDir,
							Profile:   rec.Profile,
							Driver:    rec.Driver,
							State:     rec.State,
							StateDir:  stateDir,
						}
					} else {
						lab = &StrandedLab{
							SessionID: pr.SessionID,
							State:     string(StateOrphaned),
							StateDir:  stateDir,
						}
					}
					bySession[pr.SessionID] = lab
				}
				alive, mismatch, _ := supervisor.CheckProcessAlive(pr.PID, pr.StartTime)
				summary := fmt.Sprintf("pid=%d command=%s", pr.PID, pr.Command)
				if mismatch {
					summary += " (start time mismatch)"
				} else if !alive {
					summary += " (exited)"
				}
				lab.Resources = append(lab.Resources, driver.OrphanResource{
					Driver:    "supervisor",
					SessionID: pr.SessionID,
					Kind:      "process",
					ID:        pr.Name,
					Name:      fmt.Sprintf("%s (%s)", pr.Name, summary),
				})
			}
		}
	}

	out := make([]StrandedLab, 0, len(bySession))
	for _, lab := range bySession {
		out = append(out, *lab)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].SessionID < out[j].SessionID
	})
	return out, nil
}

// knows reports whether this installation's database has a session with this ID.
func (r *Reaper) knows(ctx context.Context, sessionID string) bool {
	if r.store == nil {
		return false
	}
	_, err := r.store.GetSession(ctx, sessionID)
	return err == nil
}

// Cleanup tears down the provided stranded labs (or simulates cleanup when dryRun is true)
// and updates any matching SQLite session states to completed or orphaned.
func (r *Reaper) Cleanup(ctx context.Context, targets []StrandedLab, dryRun bool, log driver.LogSink) ([]CleanupResult, error) {
	results := make([]CleanupResult, 0, len(targets))
	var firstErr error

	for _, lab := range targets {
		if lab.Manual {
			continue
		}
		if dryRun {
			if log != nil {
				log(fmt.Sprintf("[dry-run] would clean session %s (driver=%s)", lab.SessionID, lab.Driver))
			}
			results = append(results, CleanupResult{
				SessionID: lab.SessionID,
				Driver:    lab.Driver,
				Cleaned:   false,
				DryRun:    true,
			})
			continue
		}

		if r.drivers == nil && lab.Driver != "" {
			err := errors.New("driver registry unavailable")
			results = append(results, CleanupResult{
				SessionID: lab.SessionID,
				Driver:    lab.Driver,
				Error:     err.Error(),
			})
			if firstErr == nil {
				firstErr = err
			}
			continue
		}

		var drv driver.Driver
		if lab.Driver != "" {
			var ok bool
			drv, ok = r.drivers.Get(lab.Driver)
			if !ok {
				err := fmt.Errorf("driver %q not registered", lab.Driver)
				r.markOrphanedIfPresent(ctx, lab.SessionID, err.Error())
				results = append(results, CleanupResult{
					SessionID: lab.SessionID,
					Driver:    lab.Driver,
					Error:     err.Error(),
				})
				if firstErr == nil {
					firstErr = err
				}
				continue
			}
		}

		stateDir := lab.StateDir
		if stateDir == "" && r.stateDir != "" {
			stateDir = filepath.Join(r.stateDir, lab.SessionID)
		}

		packDir := lab.PackDir
		profile := lab.Profile
		packID := lab.PackID
		scenarioID := ""
		var topo storedTopology
		if r.store != nil && lab.SessionID != "" {
			if rec, err := r.store.GetSession(ctx, lab.SessionID); err == nil {
				if packDir == "" {
					packDir = rec.PackDir
				}
				if profile == "" {
					profile = rec.Profile
				}
				if packID == "" {
					packID = rec.PackID
				}
				scenarioID = rec.ScenarioID
				if rec.TopologyJSON != "" && rec.TopologyJSON != "{}" {
					_ = json.Unmarshal([]byte(rec.TopologyJSON), &topo)
				}
			}
		}

		var hooks schema.HookGroups
		if packDir != "" {
			if p, err := pack.Load(packDir); err == nil {
				profName := profile
				if profName == "" {
					profName = p.Infrastructure.DefaultProfile
				}
				if prof, ok := p.Infrastructure.Profiles[profName]; ok {
					hooks = prof.Hooks
				}
			} else if log != nil {
				log(fmt.Sprintf("[cleanup] warning: load pack %q for stop hooks: %v", packDir, err))
			}
		}

		r.markCleaningIfPresent(ctx, lab.SessionID)

		workspace := topo.Workspace
		if workspace == "" && stateDir != "" {
			workspace = SessionWorkspaceDir(stateDir)
		}
		home := topo.Home
		if home == "" && stateDir != "" {
			home = SessionHomeDir(stateDir)
		}

		sessCtx := driver.SessionContext{
			SessionID:  lab.SessionID,
			PackID:     packID,
			ScenarioID: scenarioID,
			PackDir:    packDir,
			Profile:    profile,
			StateDir:   stateDir,
			Env:        topo.SessionEnv,
			CleanEnv:   topo.CleanEnv,
		}
		err := TeardownLab(ctx, TeardownOptions{
			SessionID:        lab.SessionID,
			PackDir:          packDir,
			Driver:           drv,
			SessionCtx:       sessCtx,
			Hooks:            hooks,
			HookVars:         topo.HookVars,
			Outputs:          topo.Outputs,
			Targets:          topo.TargetMap(),
			SessionEnv:       topo.SessionEnv,
			CleanEnv:         topo.CleanEnv,
			SessionWorkspace: workspace,
			SessionHome:      home,
			StopProcesses: func(tdCtx context.Context) error {
				return CleanupSessionProcesses(tdCtx, r.store, lab.SessionID, log)
			},
			Log:               log,
			WarnOnlyOnPreStop: true,
		})
		if err != nil {
			r.markOrphanedIfPresent(ctx, lab.SessionID, err.Error())
			results = append(results, CleanupResult{
				SessionID: lab.SessionID,
				Driver:    lab.Driver,
				Error:     err.Error(),
			})
			if firstErr == nil {
				firstErr = err
			}
			continue
		}

		if stateDir != "" {
			_ = RemoveSessionDirs(stateDir)
		}
		if r.store != nil {
			_ = r.store.SaveTopology(ctx, lab.SessionID, "{}")
		}
		r.markCompletedIfPresent(ctx, lab.SessionID)
		results = append(results, CleanupResult{
			SessionID: lab.SessionID,
			Driver:    lab.Driver,
			Cleaned:   true,
		})
	}

	return results, firstErr
}

type topologyTargetsList []driver.TargetEndpoint

func (o *topologyTargetsList) UnmarshalJSON(data []byte) error {
	var arr []driver.TargetEndpoint
	if err := json.Unmarshal(data, &arr); err == nil {
		*o = arr
		return nil
	}
	var m map[string]driver.TargetEndpoint
	if err := json.Unmarshal(data, &m); err != nil {
		return err
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	list := make([]driver.TargetEndpoint, 0, len(keys))
	for _, k := range keys {
		ep := m[k]
		if ep.ID == "" {
			ep.ID = k
		}
		list = append(list, ep)
	}
	*o = list
	return nil
}

type storedTopology struct {
	Targets          topologyTargetsList `json:"targets"`
	Outputs          map[string]any      `json:"outputs"`
	SensitiveOutputs []string            `json:"sensitiveOutputs,omitempty"`
	HookVars         map[string]string   `json:"hookVars"`
	SessionEnv       map[string]string   `json:"sessionEnv"`
	CleanEnv         bool                `json:"cleanEnv"`
	Workspace        string              `json:"workspace"`
	Home             string              `json:"home"`
}

func (t storedTopology) TargetMap() map[string]driver.TargetEndpoint {
	out := make(map[string]driver.TargetEndpoint, len(t.Targets))
	for _, ep := range t.Targets {
		out[ep.ID] = ep
	}
	return out
}

func (r *Reaper) markCleaningIfPresent(ctx context.Context, sessionID string) {
	if r.store == nil || sessionID == "" {
		return
	}
	rec, err := r.store.GetSession(ctx, sessionID)
	if err != nil {
		return
	}
	if CanTransition(SessionState(rec.State), StateCleaningUp) {
		_, _ = TransitionSession(ctx, r.store, sessionID, StateCleaningUp, "")
	}
}

func (r *Reaper) markCompletedIfPresent(ctx context.Context, sessionID string) {
	if r.store == nil || sessionID == "" {
		return
	}
	rec, err := r.store.GetSession(ctx, sessionID)
	if err != nil {
		return
	}
	if CanTransition(SessionState(rec.State), StateCompleted) {
		_, _ = TransitionSession(ctx, r.store, sessionID, StateCompleted, "")
	}
}

func (r *Reaper) markOrphanedIfPresent(ctx context.Context, sessionID, errMsg string) {
	if r.store == nil || sessionID == "" {
		return
	}
	rec, err := r.store.GetSession(ctx, sessionID)
	if err != nil {
		return
	}
	if CanTransition(SessionState(rec.State), StateOrphaned) {
		_, err := TransitionSession(ctx, r.store, sessionID, StateOrphaned, errMsg)
		applog.Failed("mark the lab that is left", err, "session", sessionID)
		return
	}
	slog.Error("a lab could not be removed", "session", sessionID, "error", errMsg)
	applog.Failed("mark the lab that is left", r.store.UpdateSessionState(ctx, sessionID, string(StateOrphaned), errMsg, nil, nil), "session", sessionID)
}
