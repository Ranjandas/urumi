package engine

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/Ranjandas/urumi/pkg/driver"
	"github.com/Ranjandas/urumi/pkg/schema"
)

func TestSessionDirsPermissionsAndRemoval(t *testing.T) {
	stateDir := filepath.Join(t.TempDir(), "sess-01")
	ws, home, err := EnsureSessionDirs(stateDir)
	if err != nil {
		t.Fatalf("EnsureSessionDirs: %v", err)
	}
	if ws != filepath.Join(stateDir, "workspace") || home != filepath.Join(stateDir, "home") {
		t.Fatalf("unexpected session dirs: ws=%q home=%q", ws, home)
	}
	for _, dir := range []string{ws, home} {
		info, err := os.Stat(dir)
		if err != nil {
			t.Fatalf("stat %s: %v", dir, err)
		}
		if !info.IsDir() {
			t.Fatalf("expected %s to be a directory", dir)
		}
		if perm := info.Mode().Perm(); perm != 0o700 {
			t.Fatalf("expected 0700 perms on %s, got %04o", dir, perm)
		}
	}

	// Write a file inside each to ensure RemoveSessionDirs cleans non-empty directories.
	_ = os.WriteFile(filepath.Join(ws, "main.tf"), []byte("ok"), 0o600)
	_ = os.WriteFile(filepath.Join(home, ".terraformrc"), []byte("ok"), 0o600)
	tmp := SessionTmpDir(stateDir)
	_ = os.MkdirAll(tmp, 0o700)
	_ = os.WriteFile(filepath.Join(tmp, "scratch"), []byte("ok"), 0o600)

	if err := RemoveSessionDirs(stateDir); err != nil {
		t.Fatalf("RemoveSessionDirs: %v", err)
	}
	for _, dir := range []string{ws, home, tmp} {
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Fatalf("expected %s removed, stat err=%v", dir, err)
		}
	}
}

func TestTwoPassSessionEnvAndTargetRendering(t *testing.T) {
	t.Setenv("URUMI_HOST_SECRET", "must-not-leak")
	t.Setenv("URUMI_ALLOWED_VAR", "allowed-value")

	stateDir := filepath.Join(t.TempDir(), "sess-twopass")
	prof := schema.ProfileSpec{
		Driver: "exec",
		Vars: map[string]string{
			"WORKSPACE":    "${{ .session.workspace }}",
			"DYNAMIC_ADDR": "http://127.0.0.1:${{ .outputs.api_port }}",
		},
		Env: &schema.EnvPolicy{
			Inherit: "allowlist",
			Allow:   []string{"PATH", "URUMI_ALLOWED_VAR"},
			Set: map[string]string{
				"HOME":             "${{ .session.home }}",
				"STATIC_WS":        "${{ .vars.WORKSPACE }}/sub",
				"AWS_ENDPOINT_URL": "http://127.0.0.1:${{ .outputs.api_port }}",
				"TARGET_HINT":      "${{ .targets.workstation.host }}",
				"COND_ENDPOINT":    "${{ if .outputs.api_port }}enabled${{ end }}",
			},
		},
		Targets: []schema.TargetSpec{
			{
				ID:      "workstation",
				Label:   "Workstation",
				Default: true,
				Transport: schema.TransportSpec{
					Type:    "local-pty",
					Workdir: "${{ .vars.WORKSPACE }}",
					Shell:   []string{"/bin/sh", "-c", "cd ${{ .vars.WORKSPACE }} && exec /bin/sh"},
				},
				Capabilities: schema.TargetCapabilities{
					Terminal: true,
					Editor: &schema.EditorSpec{
						Enabled:  true,
						RootPath: "${{ .vars.WORKSPACE }}",
					},
				},
			},
		},
	}

	st, err := PrepareSessionEnvPass1(stateDir, "sess-1", "demo", "/pack", "local", "30m", prof)
	if err != nil {
		t.Fatalf("PrepareSessionEnvPass1: %v", err)
	}

	// Pass 1 must exclude leaked host env and leave .outputs/.targets-dependent env.set entries unset.
	if _, leaked := st.HostEnv["URUMI_HOST_SECRET"]; leaked {
		t.Fatal("URUMI_HOST_SECRET leaked into Pass 1 HostEnv")
	}
	if st.HostEnv["URUMI_ALLOWED_VAR"] != "allowed-value" {
		t.Fatalf("expected URUMI_ALLOWED_VAR in Pass 1 HostEnv, got %q", st.HostEnv["URUMI_ALLOWED_VAR"])
	}
	for _, deferredKey := range []string{"AWS_ENDPOINT_URL", "TARGET_HINT", "COND_ENDPOINT"} {
		if v, exists := st.HostEnv[deferredKey]; exists {
			t.Fatalf("expected deferred key %s absent in Pass 1 HostEnv, got %q", deferredKey, v)
		}
	}
	if _, exists := st.Vars["DYNAMIC_ADDR"]; exists {
		t.Fatal("expected deferred profile var DYNAMIC_ADDR absent in Pass 1")
	}
	if st.HostEnv["HOME"] != st.Home {
		t.Fatalf("expected Pass 1 HOME=%q, got %q", st.Home, st.HostEnv["HOME"])
	}
	if st.HostEnv["STATIC_WS"] != st.Workspace+"/sub" {
		t.Fatalf("expected STATIC_WS=%q, got %q", st.Workspace+"/sub", st.HostEnv["STATIC_WS"])
	}

	// Hook override via pre_start applies cleanly.
	UpdateAfterPreStartHooks(st, prof, map[string]string{"PRE_HOOK": "seeded"})
	if st.HostEnv["PRE_HOOK"] != "seeded" {
		t.Fatalf("expected PRE_HOOK in HostEnv after pre_start update, got %q", st.HostEnv["PRE_HOOK"])
	}

	provTargets := map[string]driver.TargetEndpoint{
		"workstation": {
			ID:           "workstation",
			Label:        "Workstation",
			Host:         "127.0.0.1",
			Transport:    prof.Targets[0].Transport,
			Capabilities: prof.Targets[0].Capabilities,
		},
	}
	outputs := map[string]any{"api_port": 4566}

	ordered, targetsMap, rc, err := PrepareSessionEnvPass2(st, prof, provTargets, outputs, map[string]string{"PRE_HOOK": "seeded"})
	if err != nil {
		t.Fatalf("PrepareSessionEnvPass2: %v", err)
	}
	if st.HostEnv["AWS_ENDPOINT_URL"] != "http://127.0.0.1:4566" {
		t.Fatalf("expected Pass 2 AWS_ENDPOINT_URL=http://127.0.0.1:4566, got %q", st.HostEnv["AWS_ENDPOINT_URL"])
	}
	if st.HostEnv["TARGET_HINT"] != "127.0.0.1" {
		t.Fatalf("expected Pass 2 TARGET_HINT=127.0.0.1, got %q", st.HostEnv["TARGET_HINT"])
	}
	if st.HostEnv["COND_ENDPOINT"] != "enabled" {
		t.Fatalf("expected Pass 2 COND_ENDPOINT=enabled, got %q", st.HostEnv["COND_ENDPOINT"])
	}
	if rc.Vars["DYNAMIC_ADDR"] != "http://127.0.0.1:4566" {
		t.Fatalf("expected Pass 2 rc.Vars DYNAMIC_ADDR, got %q", rc.Vars["DYNAMIC_ADDR"])
	}

	ep := targetsMap["workstation"]
	if ep.Transport.Workdir != st.Workspace {
		t.Fatalf("expected rendered workdir %q, got %q", st.Workspace, ep.Transport.Workdir)
	}
	wantShell := []string{"/bin/sh", "-c", "cd " + st.Workspace + " && exec /bin/sh"}
	if !slices.Equal(ep.Transport.Shell, wantShell) {
		t.Fatalf("expected rendered shell %v, got %v", wantShell, ep.Transport.Shell)
	}
	if ep.Capabilities.Editor == nil || ep.Capabilities.Editor.RootPath != st.Workspace {
		t.Fatalf("expected rendered editor rootPath %q, got %+v", st.Workspace, ep.Capabilities.Editor)
	}
	if len(ordered) != 1 || ordered[0].Transport.Workdir != st.Workspace {
		t.Fatalf("expected ordered targets to match rendered target")
	}

	// Post-start hook output can refine env.set and win over static values.
	if err := ApplyPostStartHooks(st, prof, map[string]any{"api_port": 5555}, map[string]string{"POST_VAR": "ready"}, targetsMap); err != nil {
		t.Fatalf("ApplyPostStartHooks: %v", err)
	}
	if st.HostEnv["AWS_ENDPOINT_URL"] != "http://127.0.0.1:5555" || st.HostEnv["POST_VAR"] != "ready" {
		t.Fatalf("unexpected post_start HostEnv: %+v", st.HostEnv)
	}
}

func TestPass2ErrorsOnMissingKeyAndSpoilerPath(t *testing.T) {
	profBadKey := schema.ProfileSpec{
		Driver: "exec",
		Env: &schema.EnvPolicy{
			Inherit: "allowlist",
			Set:     map[string]string{"BAD": "http://127.0.0.1:${{ .outputs.missing_port }}"},
		},
	}
	st, err := PrepareSessionEnvPass1(t.TempDir(), "s1", "p1", "/pack", "local", "10m", profBadKey)
	if err != nil {
		t.Fatalf("Pass1 unexpectedly failed: %v", err)
	}
	if _, _, _, err := PrepareSessionEnvPass2(st, profBadKey, nil, map[string]any{}, nil); err == nil {
		t.Fatal("expected Pass2 error on missing output key")
	}

	profSpoiler := schema.ProfileSpec{
		Driver: "exec",
		Vars:   map[string]string{"ROOT": "/lab/solutions"},
		Targets: []schema.TargetSpec{
			{
				ID: "ws",
				Capabilities: schema.TargetCapabilities{
					Terminal: true,
					Editor:   &schema.EditorSpec{Enabled: true, RootPath: "${{ .vars.ROOT }}"},
				},
			},
		},
	}
	stSpoiler, err := PrepareSessionEnvPass1(t.TempDir(), "s2", "p1", "/pack", "local", "10m", profSpoiler)
	if err != nil {
		t.Fatalf("Pass1 spoiler setup: %v", err)
	}
	provTargets := map[string]driver.TargetEndpoint{
		"ws": {ID: "ws", Capabilities: profSpoiler.Targets[0].Capabilities},
	}
	if _, _, _, err := PrepareSessionEnvPass2(stSpoiler, profSpoiler, provTargets, nil, nil); err == nil || !strings.Contains(err.Error(), "graders/ or solutions/") {
		t.Fatalf("expected spoiler path rejection in Pass2, got %v", err)
	}
}

type fakeCapabilityDriver struct {
	caps []string
}

func (f *fakeCapabilityDriver) Metadata(context.Context) (driver.DriverMetadata, error) {
	return driver.DriverMetadata{Name: "plugin-x", Version: "1.0.0", Capabilities: f.caps}, nil
}
func (f *fakeCapabilityDriver) Preflight(context.Context, driver.DriverConfig) ([]driver.PreflightResult, error) {
	return nil, nil
}
func (f *fakeCapabilityDriver) Provision(context.Context, driver.SessionContext, driver.DriverConfig, driver.LogSink) (*driver.ProvisionResult, error) {
	return nil, nil
}
func (f *fakeCapabilityDriver) Status(context.Context, driver.SessionContext) (*driver.EnvironmentStatus, error) {
	return nil, nil
}
func (f *fakeCapabilityDriver) Targets(context.Context, driver.SessionContext) ([]driver.TargetEndpoint, error) {
	return nil, nil
}
func (f *fakeCapabilityDriver) Exec(context.Context, driver.TargetEndpoint, driver.ExecRequest) (*driver.ExecResult, error) {
	return nil, nil
}
func (f *fakeCapabilityDriver) OpenPTY(context.Context, driver.TargetEndpoint, driver.PTYOptions) (driver.PTYSession, error) {
	return nil, nil
}
func (f *fakeCapabilityDriver) FileSystem(context.Context, driver.TargetEndpoint) (driver.TargetFS, error) {
	return nil, nil
}
func (f *fakeCapabilityDriver) Teardown(context.Context, driver.SessionContext, driver.LogSink) error {
	return nil
}
func (f *fakeCapabilityDriver) DiscoverOrphans(context.Context) ([]driver.OrphanResource, error) {
	return nil, nil
}

func TestCheckDriverEnvCapability(t *testing.T) {
	ctx := context.Background()
	allowlist := &schema.EnvPolicy{Inherit: "allowlist", Allow: []string{"PATH"}}
	inheritAll := &schema.EnvPolicy{Inherit: "all"}

	legacyDrv := &fakeCapabilityDriver{caps: nil}
	cleanDrv := &fakeCapabilityDriver{caps: []string{driver.CapabilityCleanEnv}}

	if err := CheckDriverEnvCapability(ctx, legacyDrv, inheritAll); err != nil {
		t.Fatalf("expected legacy driver allowed for inherit=all, got %v", err)
	}
	if err := CheckDriverEnvCapability(ctx, legacyDrv, allowlist); err == nil || !strings.Contains(err.Error(), driver.CapabilityCleanEnv) {
		t.Fatalf("expected error rejecting legacy plugin for allowlist, got %v", err)
	}
	if err := CheckDriverEnvCapability(ctx, cleanDrv, allowlist); err != nil {
		t.Fatalf("expected clean_env driver accepted for allowlist, got %v", err)
	}
}

func TestEnsureSessionDirsAndRepairStateTreePermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix permission bits not enforced on Windows")
	}

	root := filepath.Join(t.TempDir(), "sessions")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(root, 0o755); err != nil {
		t.Fatal(err)
	}

	sessDir := filepath.Join(root, "sess-perm")
	ws, home, err := EnsureSessionDirs(sessDir)
	if err != nil {
		t.Fatalf("EnsureSessionDirs: %v", err)
	}
	for _, d := range []string{root, sessDir, ws, home} {
		if info, err := os.Stat(d); err != nil || info.Mode().Perm() != 0o700 {
			t.Fatalf("EnsureSessionDirs mode on %s = %04o err=%v, want 0700", d, info.Mode().Perm(), err)
		}
	}

	// Create loose files, an executable workspace script, logs, and an external symlink target.
	outside := filepath.Join(t.TempDir(), "outside.txt")
	if err := os.WriteFile(outside, []byte("keep-perms"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(outside, 0o644); err != nil {
		t.Fatal(err)
	}
	logsDir := filepath.Join(sessDir, "logs")
	if err := os.MkdirAll(logsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.Chmod(logsDir, 0o755)
	_ = os.Chmod(sessDir, 0o755)
	execRec := filepath.Join(sessDir, "exec-session.json")
	logFile := filepath.Join(logsDir, "api.log")
	script := filepath.Join(ws, "run.sh")
	plain := filepath.Join(ws, "notes.txt")
	_ = os.WriteFile(execRec, []byte("{}"), 0o644)
	_ = os.Chmod(execRec, 0o644)
	_ = os.WriteFile(logFile, []byte("log\n"), 0o644)
	_ = os.Chmod(logFile, 0o644)
	_ = os.WriteFile(script, []byte("#!/bin/sh\n"), 0o755)
	_ = os.Chmod(script, 0o755)
	_ = os.WriteFile(plain, []byte("hi\n"), 0o644)
	_ = os.Chmod(plain, 0o644)
	_ = os.Symlink(outside, filepath.Join(ws, "link.txt"))
	tfState := filepath.Join(sessDir, "tf", "terraform.tfstate")
	_ = os.MkdirAll(filepath.Dir(tfState), 0o755)
	_ = os.WriteFile(tfState, []byte("{}"), 0o755)
	lab := map[string]os.FileMode{
		script: 0o755, plain: 0o640, ws: 0o750, filepath.Join(home, ".netrc"): 0o444,
		filepath.Join(ws, "shared"): 0o777, filepath.Join(SessionTmpDir(sessDir), "socket.log"): 0o666,
	}
	for p, mode := range lab {
		if _, err := os.Stat(p); err != nil && filepath.Base(p) == "shared" {
			_ = os.MkdirAll(p, 0o755)
		} else if err != nil {
			_ = os.MkdirAll(filepath.Dir(p), 0o755)
			_ = os.WriteFile(p, nil, 0o600)
		}
		if err := os.Chmod(p, mode); err != nil {
			t.Fatal(err)
		}
	}

	if err := RepairStateTreePermissions(root); err != nil {
		t.Fatalf("RepairStateTreePermissions: %v", err)
	}

	for _, d := range []string{root, sessDir, logsDir, filepath.Join(sessDir, "tf")} {
		if info, err := os.Stat(d); err != nil || info.Mode().Perm() != 0o700 {
			t.Fatalf("repaired dir %s mode = %04o err=%v, want 0700", d, info.Mode().Perm(), err)
		}
	}
	for _, f := range []string{execRec, logFile, tfState} {
		if info, err := os.Stat(f); err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("repaired file %s mode = %04o err=%v, want 0600", f, info.Mode().Perm(), err)
		}
	}
	// What the person did in the lab stays as it is.
	for p, want := range lab {
		if info, err := os.Stat(p); err != nil || info.Mode().Perm() != want {
			t.Errorf("%s in the lab is now %04o, %v; want %04o", p, info.Mode().Perm(), err, want)
		}
	}
	if info, err := os.Stat(outside); err != nil || info.Mode().Perm() != 0o644 {
		t.Fatalf("symlink target %s mode changed to %04o, expected untouched 0644", outside, info.Mode().Perm())
	}
}

func TestAllowlistNormalizesHostTERM(t *testing.T) {
	t.Setenv("TERM", "xterm-ghostty")
	stateDir := t.TempDir()

	prof := schema.ProfileSpec{
		Env: &schema.EnvPolicy{
			Inherit: "allowlist",
			Allow:   []string{"PATH", "TERM"},
		},
	}
	st, err := PrepareSessionEnvPass1("sess-term", "pack", t.TempDir(), "local", "30m", stateDir, prof)
	if err != nil {
		t.Fatalf("PrepareSessionEnvPass1: %v", err)
	}
	if got := st.HostEnv["TERM"]; got != "xterm-256color" {
		t.Fatalf("pass1 allowlist TERM = %q, want xterm-256color", got)
	}
	if _, _, _, err := PrepareSessionEnvPass2(st, prof, nil, nil, nil); err != nil {
		t.Fatalf("PrepareSessionEnvPass2: %v", err)
	}
	if got := st.HostEnv["TERM"]; got != "xterm-256color" {
		t.Fatalf("pass2 allowlist TERM = %q, want xterm-256color", got)
	}
	if err := ApplyPostStartHooks(st, prof, nil, nil, nil); err != nil {
		t.Fatalf("ApplyPostStartHooks: %v", err)
	}
	if got := st.HostEnv["TERM"]; got != "xterm-256color" {
		t.Fatalf("post_start allowlist TERM = %q, want xterm-256color", got)
	}

	profOverride := schema.ProfileSpec{
		Env: &schema.EnvPolicy{
			Inherit: "allowlist",
			Allow:   []string{"PATH", "TERM"},
			Set:     map[string]string{"TERM": "vt100"},
		},
	}
	stOverride, err := PrepareSessionEnvPass1("sess-term-override", "pack", t.TempDir(), "local", "30m", t.TempDir(), profOverride)
	if err != nil {
		t.Fatalf("PrepareSessionEnvPass1 override: %v", err)
	}
	if got := stOverride.HostEnv["TERM"]; got != "vt100" {
		t.Fatalf("explicit env.set.TERM = %q, want vt100", got)
	}
}
