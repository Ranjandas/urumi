package engine_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	intdriver "github.com/Ranjandas/urumi/internal/driver"
	"github.com/Ranjandas/urumi/internal/engine"
	"github.com/Ranjandas/urumi/internal/pack"
	"github.com/Ranjandas/urumi/internal/store"
	pkgdriver "github.com/Ranjandas/urumi/pkg/driver"
)

func copyPackDir(t *testing.T, src, dst string) {
	t.Helper()
	if err := filepath.Walk(src, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if info.IsDir() {
			return os.MkdirAll(target, info.Mode())
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, info.Mode())
	}); err != nil {
		t.Fatalf("copyPackDir %s -> %s: %v", src, dst, err)
	}
}

func TestReaperCleanupRestartWithExecDriverAndHooks(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	smokeSrc := filepath.Join("..", "..", "packs", "smoke-local")

	// Prepare a pack copy with host pre_stop and post_stop hooks recording execution order.
	packDir := filepath.Join(tmp, "smoke-hooks")
	copyPackDir(t, smokeSrc, packDir)

	hookLog := filepath.Join(tmp, "hook-events.log")
	preStopScript := filepath.Join(packDir, "hooks", "pre-stop.sh")
	postStopScript := filepath.Join(packDir, "hooks", "post-stop.sh")
	if err := os.WriteFile(preStopScript, []byte("#!/usr/bin/env sh\nprintf 'pre_stop:%s\\n' \"$URUMI_SESSION_ID\" >> \""+hookLog+"\"\n"), 0o755); err != nil {
		t.Fatalf("write pre-stop hook: %v", err)
	}
	if err := os.WriteFile(postStopScript, []byte("#!/usr/bin/env sh\nprintf 'post_stop:%s\\n' \"$URUMI_SESSION_ID\" >> \""+hookLog+"\"\n"), 0o755); err != nil {
		t.Fatalf("write post-stop hook: %v", err)
	}

	scenarioPath := filepath.Join(packDir, "urumi.yaml")
	scenarioBytes, err := os.ReadFile(scenarioPath)
	if err != nil {
		t.Fatalf("read urumi.yaml: %v", err)
	}
	updatedScenario := strings.Replace(
		string(scenarioBytes),
		"        post_start:\n          - name: \"Seed smoke workspace and secret\"\n            run: \"./hooks/post-start.sh\"\n            where: host\n            timeout: \"15s\"\n",
		"        post_start:\n          - name: \"Seed smoke workspace and secret\"\n            run: \"./hooks/post-start.sh\"\n            where: host\n            timeout: \"15s\"\n        pre_stop:\n          - name: \"Record pre stop\"\n            run: \"./hooks/pre-stop.sh\"\n            where: host\n            timeout: \"15s\"\n        post_stop:\n          - name: \"Record post stop\"\n            run: \"./hooks/post-stop.sh\"\n            where: host\n            timeout: \"15s\"\n",
		1,
	)
	if updatedScenario == string(scenarioBytes) {
		t.Fatal("failed to patch urumi.yaml with stop hooks")
	}
	if err := os.WriteFile(scenarioPath, []byte(updatedScenario), 0o644); err != nil {
		t.Fatalf("write urumi.yaml: %v", err)
	}

	p, err := pack.Load(packDir)
	if err != nil {
		t.Fatalf("pack.Load: %v", err)
	}
	prof := p.Infrastructure.Profiles["exec"]

	st, err := store.Open(filepath.Join(tmp, "urumi.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer st.Close()

	stateRoot := filepath.Join(tmp, "sessions")
	d1 := intdriver.NewExecDriver()

	// Helper to provision one session with d1 and persist DB row.
	provision := func(sid string) string {
		sessCtx := pkgdriver.SessionContext{
			SessionID: sid,
			PackID:    p.Metadata.ID,
			PackDir:   packDir,
			Profile:   "exec",
			StateDir:  filepath.Join(stateRoot, sid),
		}
		provRes, err := d1.Provision(ctx, sessCtx, pkgdriver.DriverConfig{
			Driver:  prof.Driver,
			Config:  prof.Config,
			Targets: prof.Targets,
		}, nil)
		if err != nil {
			t.Fatalf("Provision %s: %v", sid, err)
		}
		topoBytes, _ := json.Marshal(map[string]any{
			"targets": []pkgdriver.TargetEndpoint{provRes.Targets["workstation"]},
			"outputs": provRes.Outputs,
		})
		if err := st.CreateSession(ctx, &store.SessionRecord{
			ID:           sid,
			PackID:       p.Metadata.ID,
			PackVersion:  p.Metadata.Version,
			PackDir:      packDir,
			Profile:      "exec",
			Driver:       "exec",
			Mode:         "strict",
			State:        string(engine.StateActive),
			TopologyJSON: string(topoBytes),
		}); err != nil {
			t.Fatalf("CreateSession %s: %v", sid, err)
		}
		workdir := "/tmp/urumi-smoke-" + sid
		t.Cleanup(func() { _ = os.RemoveAll(workdir) })
		return workdir
	}

	// 1. Happy path across simulated restart (brand new registry & reaper): hooks + down run.
	sid1 := "reaper-restart-ok"
	wd1 := provision(sid1)

	reg2 := pkgdriver.NewRegistry()
	if err := reg2.Register(intdriver.NewExecDriver()); err != nil {
		t.Fatalf("register exec driver: %v", err)
	}
	reaper := engine.NewReaper(st, reg2, stateRoot)
	labs, err := reaper.Discover(ctx)
	if err != nil || len(labs) != 1 || labs[0].SessionID != sid1 {
		t.Fatalf("expected 1 stranded lab %s, got labs=%+v err=%v", sid1, labs, err)
	}
	res1, err := reaper.Cleanup(ctx, labs, false, nil)
	if err != nil || len(res1) != 1 || !res1[0].Cleaned {
		t.Fatalf("expected clean success for %s, got res=%+v err=%v", sid1, res1, err)
	}
	if _, err := os.Stat(wd1); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected workdir %s removed, stat err=%v", wd1, err)
	}
	rec1, err := st.GetSession(ctx, sid1)
	if err != nil || rec1.State != string(engine.StateCompleted) {
		t.Fatalf("expected completed state for %s, got %+v err=%v", sid1, rec1, err)
	}
	traceBytes, err := os.ReadFile(hookLog)
	if err != nil || !strings.Contains(string(traceBytes), "pre_stop:"+sid1) || !strings.Contains(string(traceBytes), "post_stop:"+sid1) {
		t.Fatalf("expected pre_stop and post_stop hooks for %s, got %q err=%v", sid1, string(traceBytes), err)
	}

	// 2. Failing pre_stop hook is a warning during Reaper.Cleanup; down and post_stop still run.
	if err := os.WriteFile(preStopScript, []byte("#!/usr/bin/env sh\necho boom >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatalf("break pre-stop hook: %v", err)
	}
	sid2 := "reaper-prestop-warn"
	wd2 := provision(sid2)
	var warnLogs []string
	res2, err := reaper.Cleanup(ctx, []engine.StrandedLab{{SessionID: sid2, Driver: "exec"}}, false, func(line string) {
		warnLogs = append(warnLogs, line)
	})
	if err != nil || len(res2) != 1 || !res2[0].Cleaned {
		t.Fatalf("expected warning-only pre_stop cleanup success, got res=%+v err=%v", res2, err)
	}
	if _, err := os.Stat(wd2); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected %s removed despite pre_stop warning, err=%v", wd2, err)
	}
	if !strings.Contains(strings.Join(warnLogs, "\n"), "pre_stop warning") {
		t.Fatalf("expected pre_stop warning logged, got %v", warnLogs)
	}
	// Restore pre_stop for remaining cases.
	_ = os.WriteFile(preStopScript, []byte("#!/usr/bin/env sh\ntrue\n"), 0o755)

	// 3. Failing down.sh keeps session orphaned (not completed); fixing down.sh lets retry succeed.
	downPath := filepath.Join(packDir, "infra", "down.sh")
	origDown, err := os.ReadFile(downPath)
	if err != nil {
		t.Fatalf("read down.sh: %v", err)
	}
	sid3 := "reaper-down-retry"
	wd3 := provision(sid3)
	if err := os.WriteFile(downPath, []byte("#!/usr/bin/env sh\nexit 1\n"), 0o755); err != nil {
		t.Fatalf("break down.sh: %v", err)
	}
	res3, err3 := reaper.Cleanup(ctx, []engine.StrandedLab{{SessionID: sid3, Driver: "exec"}}, false, nil)
	if err3 == nil || len(res3) != 1 || res3[0].Cleaned {
		t.Fatalf("expected error on broken down.sh, got res=%+v err=%v", res3, err3)
	}
	rec3, _ := st.GetSession(ctx, sid3)
	if rec3.State != string(engine.StateOrphaned) {
		t.Fatalf("expected state=orphaned after down failure, got %s", rec3.State)
	}
	if err := os.WriteFile(downPath, origDown, 0o755); err != nil {
		t.Fatalf("restore down.sh: %v", err)
	}
	labsRetry, err := reaper.Discover(ctx)
	if err != nil || len(labsRetry) != 1 || labsRetry[0].SessionID != sid3 {
		t.Fatalf("expected orphaned %s rediscovered for retry, got labs=%+v err=%v", sid3, labsRetry, err)
	}
	res3Retry, err3Retry := reaper.Cleanup(ctx, labsRetry, false, nil)
	if err3Retry != nil || len(res3Retry) != 1 || !res3Retry[0].Cleaned {
		t.Fatalf("expected retry cleanup to succeed, got res=%+v err=%v", res3Retry, err3Retry)
	}
	if _, err := os.Stat(wd3); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected %s removed on retry, err=%v", wd3, err)
	}
	rec3Done, _ := st.GetSession(ctx, sid3)
	if rec3Done.State != string(engine.StateCompleted) {
		t.Fatalf("expected state=completed after retry, got %s", rec3Done.State)
	}

	// 4. Missing pack directory and missing exec-session.json returns error and leaves orphaned.
	sid4 := "reaper-missing-pack"
	missingPack := filepath.Join(tmp, "deleted-pack")
	if err := st.CreateSession(ctx, &store.SessionRecord{
		ID:          sid4,
		PackID:      "deleted",
		PackVersion: "1.0.0",
		PackDir:     missingPack,
		Profile:     "exec",
		Driver:      "exec",
		Mode:        "strict",
		State:       string(engine.StateActive),
	}); err != nil {
		t.Fatalf("CreateSession %s: %v", sid4, err)
	}
	labsMissing, err := reaper.Discover(ctx)
	if err != nil || len(labsMissing) != 1 || labsMissing[0].SessionID != sid4 {
		t.Fatalf("expected %s discovered, got labs=%+v err=%v", sid4, labsMissing, err)
	}
	res4, err4 := reaper.Cleanup(ctx, labsMissing, false, nil)
	if err4 == nil || len(res4) != 1 || res4[0].Cleaned {
		t.Fatalf("expected error with missing pack and record, got res=%+v err=%v", res4, err4)
	}
	rec4, _ := st.GetSession(ctx, sid4)
	if rec4.State != string(engine.StateOrphaned) {
		t.Fatalf("expected state=orphaned on missing pack cleanup failure, got %s", rec4.State)
	}
}
