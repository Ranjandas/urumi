package engine

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"text/template/parse"

	"github.com/Ranjandas/urumi/internal/sandbox"
	"github.com/Ranjandas/urumi/internal/tmpl"
	"github.com/Ranjandas/urumi/pkg/driver"
	"github.com/Ranjandas/urumi/pkg/schema"
)

// SessionWorkspaceDir returns the per-session workspace folder inside stateDir.
func SessionWorkspaceDir(stateDir string) string {
	if strings.TrimSpace(stateDir) == "" {
		return ""
	}
	return filepath.Join(stateDir, "workspace")
}

// SessionHomeDir returns the per-session HOME folder inside stateDir.
func SessionHomeDir(stateDir string) string {
	if strings.TrimSpace(stateDir) == "" {
		return ""
	}
	return filepath.Join(stateDir, "home")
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

// EnsureSessionDirs creates the session state, workspace, and home directories with 0700 permissions.
func EnsureSessionDirs(stateDir string) (workspace, home string, err error) {
	if strings.TrimSpace(stateDir) == "" {
		return "", "", nil
	}
	parentDir := filepath.Dir(stateDir)
	if err := os.MkdirAll(parentDir, 0o700); err != nil {
		return "", "", fmt.Errorf("create sessions root directory %s: %w", parentDir, err)
	}
	if !isSharedBaseDir(parentDir) {
		if err := os.Chmod(parentDir, 0o700); err != nil {
			return "", "", fmt.Errorf("chmod sessions root directory %s: %w", parentDir, err)
		}
	}

	workspace = SessionWorkspaceDir(stateDir)
	home = SessionHomeDir(stateDir)
	for _, dir := range []string{stateDir, workspace, home} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return "", "", fmt.Errorf("create session directory %s: %w", dir, err)
		}
		if err := os.Chmod(dir, 0o700); err != nil {
			return "", "", fmt.Errorf("chmod session directory %s: %w", dir, err)
		}
	}
	return workspace, home, nil
}

// RepairStateTreePermissions tightens Urumi's own folders under rootDir to 0700 and its files to 0600, or 0700 if
// their owner can run them. It never touches a session's workspace, home or tmp folder: those belong to the person,
// and setting permissions there can be the task.
func RepairStateTreePermissions(rootDir string) error {
	if strings.TrimSpace(rootDir) == "" {
		return nil
	}
	info, err := os.Lstat(rootDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return nil
	}

	rootClean := filepath.Clean(rootDir)
	return filepath.WalkDir(rootClean, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if d.IsDir() {
			if rel, err := filepath.Rel(rootClean, p); err == nil && isLabDir(rel) {
				return filepath.SkipDir
			}
			if filepath.Clean(p) == rootClean && isSharedBaseDir(p) {
				return nil
			}
			_ = os.Chmod(p, 0o700)
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		base := strings.ToLower(d.Name())
		mode := os.FileMode(0o600)
		sensitive := base == "exec-session.json" || base == "kubeconfig" || strings.Contains(base, ".tfstate") || strings.HasSuffix(base, ".log")
		if !sensitive {
			if fi, err := d.Info(); err == nil && fi.Mode()&0o100 != 0 {
				mode = 0o700
			}
		}
		_ = os.Chmod(p, mode)
		return nil
	})
}

// isLabDir reports whether rel, a path in the folder that holds every session's state, is a folder that a session's
// lab uses.
func isLabDir(rel string) bool {
	switch filepath.Base(rel) {
	case "workspace", "home", "tmp":
		return filepath.Dir(filepath.Dir(rel)) == "." && filepath.Dir(rel) != "."
	}
	return false
}

// SessionTmpDir returns the session's temporary folder. The sandbox gives
// commands this folder as TMPDIR.
func SessionTmpDir(stateDir string) string {
	if strings.TrimSpace(stateDir) == "" {
		return ""
	}
	return filepath.Join(stateDir, "tmp")
}

// RemoveSessionDirs deletes the session workspace, home and temporary directories.
func RemoveSessionDirs(stateDir string) error {
	if strings.TrimSpace(stateDir) == "" {
		return nil
	}
	for _, dir := range []string{SessionWorkspaceDir(stateDir), SessionHomeDir(stateDir), SessionTmpDir(stateDir)} {
		if dir == "" {
			continue
		}
		if err := os.RemoveAll(dir); err != nil {
			return fmt.Errorf("remove session directory %s: %w", dir, err)
		}
	}
	return nil
}

// IsAllowlistPolicy reports whether policy requests strict allowlist env inheritance.
func IsAllowlistPolicy(policy *schema.EnvPolicy) bool {
	return policy != nil && strings.EqualFold(strings.TrimSpace(policy.Inherit), "allowlist")
}

// CheckDriverEnvCapability verifies that drv supports clean_env when policy uses inherit: allowlist.
func CheckDriverEnvCapability(ctx context.Context, drv driver.Driver, policy *schema.EnvPolicy) error {
	if !IsAllowlistPolicy(policy) || drv == nil {
		return nil
	}
	meta, err := drv.Metadata(ctx)
	if err != nil {
		return fmt.Errorf("query driver metadata for clean_env capability: %w", err)
	}
	if !meta.HasCapability(driver.CapabilityCleanEnv) {
		return fmt.Errorf("driver %q does not support env.inherit: allowlist (missing %q capability)", meta.Name, driver.CapabilityCleanEnv)
	}
	return nil
}

// FormatOutputsEnv converts provisioned/hook outputs into URUMI_OUTPUT_<NAME> env variables.
func FormatOutputsEnv(outputs map[string]any) map[string]string {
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

// SessionEnvState holds resolved per-session folders, profile vars, and environment layers
// across Pass 1 (pre_start / Provision) and Pass 2 (post_start / terminals / grading / teardown).
type SessionEnvState struct {
	SessionID string
	PackID    string
	PackDir   string
	Profile   string
	Duration  string
	StateDir  string
	Workspace string
	Home      string
	Policy    *schema.EnvPolicy
	CleanEnv  bool
	Vars      map[string]string
	HostEnv   map[string]string
	HookEnv   map[string]string
	// ToolDirs are the folders of the tools Urumi downloaded for the session, first on PATH.
	ToolDirs []string
	Outputs  map[string]any
}

func sessionMap(id, profile, duration, workspace, home string) map[string]any {
	m := map[string]any{
		"id":       id,
		"profile":  profile,
		"duration": duration,
	}
	if workspace != "" {
		m["workspace"] = workspace
	}
	if home != "" {
		m["home"] = home
	}
	return m
}

func urumiSessionEnvVars(workspace, home string) map[string]string {
	out := make(map[string]string, 2)
	if workspace != "" {
		out["URUMI_SESSION_WORKSPACE"] = workspace
	}
	if home != "" {
		out["URUMI_SESSION_HOME"] = home
	}
	return out
}

// PrepareSessionEnvPass1 creates session folders and resolves Pass 1 vars and env.set entries
// (skipping entries that reference .outputs or .targets so they stay unset until Pass 2).
func PrepareSessionEnvPass1(
	stateDir, sessionID, packID, packDir, profileName, duration string,
	prof schema.ProfileSpec,
) (*SessionEnvState, error) {
	workspace, home, err := EnsureSessionDirs(stateDir)
	if err != nil {
		return nil, err
	}

	vars := make(map[string]string, len(prof.Vars))
	rc := RuntimeContext{
		Session: sessionMap(sessionID, profileName, duration, workspace, home),
		Vars:    vars,
	}

	if len(prof.Vars) > 0 {
		varKeys := sortedStringKeys(prof.Vars)
		for _, k := range varKeys {
			raw := prof.Vars[k]
			deferred, err := templateReferencesDeferred(raw)
			if err != nil {
				return nil, fmt.Errorf("parse profile var %q: %w", k, err)
			}
			if deferred {
				continue
			}
			rendered, err := RenderTemplate("vars."+k, raw, rc)
			if err != nil {
				return nil, err
			}
			vars[k] = rendered
		}
	}

	pass1Set := make(map[string]string)
	if prof.Env != nil && len(prof.Env.Set) > 0 {
		setKeys := sortedStringKeys(prof.Env.Set)
		for _, k := range setKeys {
			raw := prof.Env.Set[k]
			deferred, err := templateReferencesDeferred(raw)
			if err != nil {
				return nil, fmt.Errorf("parse profile env.set[%q]: %w", k, err)
			}
			if deferred {
				// Leave output-dependent variables unset in Pass 1 (never "").
				continue
			}
			rendered, err := RenderTemplate("env.set."+k, raw, rc)
			if err != nil {
				return nil, err
			}
			pass1Set[k] = rendered
		}
	}

	cleanEnv := IsAllowlistPolicy(prof.Env)
	sessVars := urumiSessionEnvVars(workspace, home)
	var hostEnv map[string]string
	if cleanEnv {
		hostEnv = driver.BuildEnvMap(os.Environ(), prof.Env, pass1Set, sessVars)
	} else {
		hostEnv = driver.BuildEnvMap(nil, nil, pass1Set, sessVars)
	}

	st := &SessionEnvState{
		SessionID: sessionID,
		PackID:    packID,
		PackDir:   packDir,
		Profile:   profileName,
		Duration:  duration,
		StateDir:  stateDir,
		Workspace: workspace,
		Home:      home,
		Policy:    prof.Env,
		CleanEnv:  cleanEnv,
		Vars:      vars,
		HostEnv:   hostEnv,
	}
	// A session Urumi picks up again keeps the tools it downloaded first on PATH.
	ApplyToolDirs(st, sandbox.RecordedTools(stateDir))
	return st, nil
}

// UpdateAfterPreStartHooks merges pre_start hook outputs into SessionEnvState before Provision runs.
func UpdateAfterPreStartHooks(st *SessionEnvState, prof schema.ProfileSpec, preStartHookEnv map[string]string) {
	if st == nil || len(preStartHookEnv) == 0 {
		return
	}
	if st.HookEnv == nil {
		st.HookEnv = make(map[string]string, len(preStartHookEnv))
	}
	for k, v := range preStartHookEnv {
		st.HookEnv[k] = v
		if st.Vars == nil {
			st.Vars = make(map[string]string)
		}
		st.Vars[k] = v
	}
	st.HostEnv = driver.BuildEnvMap(nil, nil, st.HostEnv, preStartHookEnv, urumiSessionEnvVars(st.Workspace, st.Home))
	applyToolPath(st)
}

// PrepareSessionEnvPass2 runs Pass 2 rendering across all profile vars, env.set entries,
// and target connection fields (workdir, shell, editor.rootPath) using provisioned outputs.
func PrepareSessionEnvPass2(
	st *SessionEnvState,
	prof schema.ProfileSpec,
	provTargets map[string]driver.TargetEndpoint,
	mergedOutputs map[string]any,
	preStartHookEnv map[string]string,
) ([]driver.TargetEndpoint, map[string]driver.TargetEndpoint, RuntimeContext, error) {
	if st == nil {
		return nil, nil, RuntimeContext{}, fmt.Errorf("nil session env state")
	}

	// Combine any pre_start hook env overrides.
	hookEnv := make(map[string]string, len(st.HookEnv)+len(preStartHookEnv))
	maps.Copy(hookEnv, st.HookEnv)
	maps.Copy(hookEnv, preStartHookEnv)
	st.HookEnv = hookEnv
	st.Outputs = maps.Clone(mergedOutputs)

	ordered, targetsMap := orderAndMapTargets(prof.Targets, provTargets)

	vars := make(map[string]string, len(prof.Vars)+len(hookEnv))
	rc := RuntimeContext{
		Session: sessionMap(st.SessionID, st.Profile, st.Duration, st.Workspace, st.Home),
		Targets: targetEndpointInfoMap(targetsMap),
		Outputs: mergedOutputs,
		Vars:    vars,
	}

	for _, k := range sortedStringKeys(prof.Vars) {
		rendered, err := RenderTemplate("vars."+k, prof.Vars[k], rc)
		if err != nil {
			return nil, nil, RuntimeContext{}, err
		}
		vars[k] = rendered
	}
	// Hook overrides win over static profile vars.
	for k, v := range hookEnv {
		vars[k] = v
	}

	var renderedSet map[string]string
	if prof.Env != nil && len(prof.Env.Set) > 0 {
		renderedSet = make(map[string]string, len(prof.Env.Set))
		for _, k := range sortedStringKeys(prof.Env.Set) {
			rendered, err := RenderTemplate("env.set."+k, prof.Env.Set[k], rc)
			if err != nil {
				return nil, nil, RuntimeContext{}, err
			}
			renderedSet[k] = rendered
		}
	}

	// Render template expressions in target workdir, shell, and editor.rootPath.
	for i, ep := range ordered {
		if ep.Transport.Workdir != "" {
			wd, err := RenderTemplate(fmt.Sprintf("targets.%s.transport.workdir", ep.ID), ep.Transport.Workdir, rc)
			if err != nil {
				return nil, nil, RuntimeContext{}, err
			}
			ep.Transport.Workdir = wd
		}
		if len(ep.Transport.Shell) > 0 {
			shell := make([]string, len(ep.Transport.Shell))
			for si, arg := range ep.Transport.Shell {
				rArg, err := RenderTemplate(fmt.Sprintf("targets.%s.transport.shell[%d]", ep.ID, si), arg, rc)
				if err != nil {
					return nil, nil, RuntimeContext{}, err
				}
				shell[si] = rArg
			}
			ep.Transport.Shell = shell
		}
		if ep.Capabilities.Editor != nil && ep.Capabilities.Editor.RootPath != "" {
			rp, err := RenderTemplate(fmt.Sprintf("targets.%s.capabilities.editor.rootPath", ep.ID), ep.Capabilities.Editor.RootPath, rc)
			if err != nil {
				return nil, nil, RuntimeContext{}, err
			}
			if containsSpoilerPath(rp) {
				return nil, nil, RuntimeContext{}, fmt.Errorf("rendered editor rootPath %q on target %q must not reference graders/ or solutions/", rp, ep.ID)
			}
			editorCopy := *ep.Capabilities.Editor
			editorCopy.RootPath = rp
			ep.Capabilities.Editor = &editorCopy
		}
		ordered[i] = ep
		targetsMap[ep.ID] = ep
	}

	rc.Targets = targetEndpointInfoMap(targetsMap)
	st.Vars = vars

	sessVars := urumiSessionEnvVars(st.Workspace, st.Home)
	if st.CleanEnv {
		st.HostEnv = driver.BuildEnvMap(os.Environ(), prof.Env, renderedSet, hookEnv, sessVars)
	} else {
		st.HostEnv = driver.BuildEnvMap(nil, nil, renderedSet, hookEnv, sessVars)
	}
	applyToolPath(st)

	return ordered, targetsMap, rc, nil
}

// ApplyPostStartHooks merges post_start hook outputs and env overrides into SessionEnvState.
func ApplyPostStartHooks(
	st *SessionEnvState,
	prof schema.ProfileSpec,
	mergedOutputs map[string]any,
	postStartHookEnv map[string]string,
	targets map[string]driver.TargetEndpoint,
) error {
	if st == nil {
		return nil
	}
	if len(postStartHookEnv) > 0 {
		if st.HookEnv == nil {
			st.HookEnv = make(map[string]string, len(postStartHookEnv))
		}
		if st.Vars == nil {
			st.Vars = make(map[string]string, len(postStartHookEnv))
		}
		for k, v := range postStartHookEnv {
			st.HookEnv[k] = v
			st.Vars[k] = v
		}
	}
	if mergedOutputs != nil {
		st.Outputs = maps.Clone(mergedOutputs)
	}

	rc := RuntimeContext{
		Session: sessionMap(st.SessionID, st.Profile, st.Duration, st.Workspace, st.Home),
		Targets: targetEndpointInfoMap(targets),
		Outputs: st.Outputs,
		Vars:    st.Vars,
	}

	var renderedSet map[string]string
	if prof.Env != nil && len(prof.Env.Set) > 0 {
		renderedSet = make(map[string]string, len(prof.Env.Set))
		for _, k := range sortedStringKeys(prof.Env.Set) {
			rendered, err := RenderTemplate("env.set."+k, prof.Env.Set[k], rc)
			if err != nil {
				return err
			}
			renderedSet[k] = rendered
		}
	}

	sessVars := urumiSessionEnvVars(st.Workspace, st.Home)
	if st.CleanEnv {
		st.HostEnv = driver.BuildEnvMap(os.Environ(), prof.Env, renderedSet, st.HookEnv, sessVars)
	} else {
		st.HostEnv = driver.BuildEnvMap(nil, nil, renderedSet, st.HookEnv, sessVars)
	}
	applyToolPath(st)
	return nil
}

func orderAndMapTargets(specs []schema.TargetSpec, provTargets map[string]driver.TargetEndpoint) ([]driver.TargetEndpoint, map[string]driver.TargetEndpoint) {
	targetsMap := make(map[string]driver.TargetEndpoint, len(provTargets))
	ordered := make([]driver.TargetEndpoint, 0, len(provTargets))
	seen := make(map[string]struct{}, len(specs))

	for _, spec := range specs {
		if ep, ok := provTargets[spec.ID]; ok {
			ep.Default = spec.Default
			targetsMap[spec.ID] = ep
			ordered = append(ordered, ep)
			seen[spec.ID] = struct{}{}
		}
	}
	var extraIDs []string
	for k := range provTargets {
		if _, ok := seen[k]; !ok {
			extraIDs = append(extraIDs, k)
		}
	}
	sort.Strings(extraIDs)
	for _, k := range extraIDs {
		ep := provTargets[k]
		targetsMap[k] = ep
		ordered = append(ordered, ep)
	}
	return ordered, targetsMap
}

func targetEndpointInfoMap(targets map[string]driver.TargetEndpoint) map[string]TargetInfo {
	out := make(map[string]TargetInfo, len(targets))
	for id, ep := range targets {
		out[id] = TargetInfo{
			ID:         ep.ID,
			Label:      ep.Label,
			Host:       ep.Host,
			PublicHost: ep.PublicHost,
			Ports:      ep.Ports,
			URLs:       ep.URLs,
			Metadata:   ep.Metadata,
		}
	}
	return out
}

func sortedStringKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func containsSpoilerPath(p string) bool {
	norm := filepath.ToSlash(strings.ToLower(p))
	return strings.Contains(norm, "/graders/") || strings.HasSuffix(norm, "/graders") || strings.HasPrefix(norm, "graders/") ||
		strings.Contains(norm, "/solutions/") || strings.HasSuffix(norm, "/solutions") || strings.HasPrefix(norm, "solutions/")
}

// templateReferencesDeferred reports whether a Go template expression references .outputs or .targets.
func templateReferencesDeferred(raw string) (bool, error) {
	if !tmpl.Has(raw) {
		return false, nil
	}
	t, err := tmpl.Parse("deferred-check", raw)
	if err != nil {
		return false, err
	}
	if t.Tree == nil || t.Tree.Root == nil {
		return false, nil
	}
	return listNodeUsesDeferred(t.Tree.Root), nil
}

func listNodeUsesDeferred(list *parse.ListNode) bool {
	if list == nil {
		return false
	}
	for _, node := range list.Nodes {
		if nodeUsesDeferred(node) {
			return true
		}
	}
	return false
}

func nodeUsesDeferred(node parse.Node) bool {
	if node == nil {
		return false
	}
	switch n := node.(type) {
	case *parse.ListNode:
		return listNodeUsesDeferred(n)
	case *parse.ActionNode:
		return pipeUsesDeferred(n.Pipe)
	case *parse.IfNode:
		return pipeUsesDeferred(n.Pipe) || listNodeUsesDeferred(n.List) || listNodeUsesDeferred(n.ElseList)
	case *parse.RangeNode:
		return pipeUsesDeferred(n.Pipe) || listNodeUsesDeferred(n.List) || listNodeUsesDeferred(n.ElseList)
	case *parse.WithNode:
		return pipeUsesDeferred(n.Pipe) || listNodeUsesDeferred(n.List) || listNodeUsesDeferred(n.ElseList)
	case *parse.TemplateNode:
		return pipeUsesDeferred(n.Pipe)
	case *parse.PipeNode:
		return pipeUsesDeferred(n)
	case *parse.CommandNode:
		for _, arg := range n.Args {
			if nodeUsesDeferred(arg) {
				return true
			}
		}
	case *parse.ChainNode:
		if nodeUsesDeferred(n.Node) {
			return true
		}
	case *parse.FieldNode:
		if len(n.Ident) > 0 && (n.Ident[0] == "outputs" || n.Ident[0] == "targets") {
			return true
		}
	case *parse.VariableNode:
		if len(n.Ident) >= 2 && n.Ident[0] == "$" && (n.Ident[1] == "outputs" || n.Ident[1] == "targets") {
			return true
		}
	}
	return false
}
func pipeUsesDeferred(pipe *parse.PipeNode) bool {
	if pipe == nil {
		return false
	}
	for _, cmd := range pipe.Cmds {
		if nodeUsesDeferred(cmd) {
			return true
		}
	}
	return false
}
