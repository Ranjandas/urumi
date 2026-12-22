package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Ranjandas/urumi/internal/engine"
	"github.com/Ranjandas/urumi/internal/store"
)

const keptLabScenarioYAML = `apiVersion: urumi.dev/v1beta1
kind: Scenario
metadata:
  id: kept-lab
  title: Kept lab
  version: "1.0.0"
settings:
  duration: "5m"
  passingScore: 70
infrastructure:
  defaultProfile: local
  profiles:
    local:
      driver: exec
      config:
        up: "./up.sh"
        down: "./down.sh"
      targets:
        - id: host
          label: Host
          default: true
          transport:
            type: local-pty
      hooks:
        post_stop:
          - name: Record stop
            run: "./stop.sh"
            where: host
domains:
  - id: d1
    title: Domain
questions:
  - id: q1
    title: Q1
    type: single_choice
    domain: d1
    weight: 1
    promptFile: ./q1.md
    options:
      - id: a
        text: A
      - id: b
        text: B
    correct: [a]
`

func TestCleanupLeavesKeptLabsUnlessIncluded(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	// cleanup searches the whole machine for Docker labs. Hide Docker so that this test can never
	// find, let alone remove, a real one.
	t.Setenv("PATH", filepath.Join(tmp, "no-programs"))
	t.Setenv("DOCKER_HOST", "unix://"+filepath.Join(tmp, "no-docker.sock"))
	dbPath := filepath.Join(tmp, "urumi.db")
	marks := filepath.Join(tmp, "marks")
	if err := os.MkdirAll(marks, 0o755); err != nil {
		t.Fatal(err)
	}

	// A minimal exec pack whose down script and stop hook each record that they ran.
	packDir := filepath.Join(tmp, "pack")
	writeFile := func(rel, content string) {
		t.Helper()
		p := filepath.Join(packDir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeFile("down.sh", "#!/bin/sh\n: > \""+marks+"/down-$URUMI_SESSION_ID\"\n")
	writeFile("stop.sh", "#!/bin/sh\n: > \""+marks+"/hook-$URUMI_SESSION_ID\"\n")
	writeFile("up.sh", "#!/bin/sh\n:\n")
	writeFile("q1.md", "Pick A.\n")
	writeFile("urumi.yaml", keptLabScenarioYAML)

	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for id, state := range map[string]engine.SessionState{"crashed": engine.StateActive, "kept": engine.StateKept} {
		if err := st.CreateSession(ctx, &store.SessionRecord{
			ID: id, PackID: "kept-lab", PackVersion: "1.0.0", PackDir: packDir,
			Profile: "local", Driver: "exec", Mode: "practice", State: string(state),
		}); err != nil {
			t.Fatal(err)
		}
	}

	run := func(args ...string) string {
		t.Helper()
		cmd := newCleanupCmd()
		var out, errOut bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&errOut)
		cmd.SetArgs(append(args, "--db", dbPath))
		if err := cmd.Execute(); err != nil {
			t.Fatalf("cleanup %v: %v\n%s%s", args, err, out.String(), errOut.String())
		}
		return out.String()
	}
	wantState := func(id string, want engine.SessionState) {
		t.Helper()
		rec, err := st.GetSession(ctx, id)
		if err != nil || rec.State != string(want) {
			t.Fatalf("session %s: want state %s, got %+v err=%v", id, want, rec, err)
		}
	}
	ran := func(name string) bool {
		_, err := os.Stat(filepath.Join(marks, name))
		return err == nil
	}

	// The kept lab's files, with permissions that a task asked for, and one of Urumi's own files.
	stateDir := filepath.Join(tmp, "sessions", "kept")
	modes := func() (lab, own os.FileMode) {
		t.Helper()
		for name, mode := range map[string]*os.FileMode{"workspace/report.txt": &lab, "exec-session.json": &own} {
			info, err := os.Stat(filepath.Join(stateDir, name))
			if err != nil {
				t.Fatal(err)
			}
			*mode = info.Mode().Perm()
		}
		return lab, own
	}
	for _, name := range []string{"workspace/report.txt", "exec-session.json"} {
		p := filepath.Join(stateDir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, 0o640); err != nil {
			t.Fatal(err)
		}
	}
	labMode, ownMode := modes()

	out := run("--dry-run")
	if lab, own := modes(); lab != labMode || own != ownMode {
		t.Errorf("--dry-run changed permissions: the lab's file is %04o and Urumi's is %04o", lab, own)
	}
	strandedPart, keptPart, ok := strings.Cut(out, "Leaving 1 lab(s) you chose to keep")
	if !ok || !strings.Contains(strandedPart, "- crashed ") || strings.Contains(strandedPart, "- kept ") || !strings.Contains(keptPart, "- kept ") {
		t.Fatalf("expected kept lab in its own section, got:\n%s", out)
	}

	run("--yes")
	if lab, own := modes(); lab != labMode || runtime.GOOS != "windows" && own != 0o600 {
		t.Errorf("after cleanup the lab's file is %04o, want %04o, and Urumi's is %04o, want 0600", lab, labMode, own)
	}
	wantState("crashed", engine.StateCompleted)
	wantState("kept", engine.StateKept)
	if ran("down-kept") || ran("hook-kept") {
		t.Fatal("cleanup --yes tore down a kept lab")
	}

	var got struct {
		Labs     []engine.StrandedLab `json:"labs"`
		KeptLabs []engine.StrandedLab `json:"keptLabs"`
	}
	if err := json.Unmarshal([]byte(run("--dry-run", "--json")), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Labs) != 0 || len(got.KeptLabs) != 1 || got.KeptLabs[0].SessionID != "kept" {
		t.Fatalf("unexpected JSON: %+v", got)
	}

	run("--yes", "--include-kept")
	wantState("kept", engine.StateCompleted)
	if !ran("down-kept") || !ran("hook-kept") {
		t.Fatal("expected the down script and stop hook to run for the kept lab")
	}
}

func TestCleanupLeavesRunningScenarios(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("PATH", filepath.Join(tmp, "no-programs"))
	t.Setenv("DOCKER_HOST", "unix://"+filepath.Join(tmp, "no-docker.sock"))
	dbPath := filepath.Join(tmp, "urumi.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	packDir := filepath.Join(tmp, "pack")
	for rel, content := range map[string]string{
		"down.sh":    "#!/bin/sh\nexit 0\n",
		"stop.sh":    "#!/bin/sh\nexit 0\n",
		"up.sh":      "#!/bin/sh\nexit 0\n",
		"q1.md":      "Pick A.\n",
		"urumi.yaml": keptLabScenarioYAML,
	} {
		p := filepath.Join(packDir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	pid, start := engine.CurrentOwner()
	if pid == 0 {
		t.Fatal("no owner identity for this process")
	}
	for id, owner := range map[string]struct {
		pid   int
		start string
	}{
		"live":   {pid, start},
		"reused": {pid, "another start time"},
		"dead":   {1 << 30, start},
		"old":    {},
	} {
		if err := st.CreateSession(ctx, &store.SessionRecord{
			ID: id, PackID: "kept-lab", PackVersion: "1.0.0", PackDir: packDir, Profile: "local", Driver: "exec", Mode: "strict",
			State: string(engine.StateActive), OwnerPID: owner.pid, OwnerStartTime: owner.start,
		}); err != nil {
			t.Fatal(err)
		}
	}
	run := func(args ...string) string {
		t.Helper()
		cmd := newCleanupCmd()
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		cmd.SetArgs(append(args, "--db", dbPath))
		if err := cmd.Execute(); err != nil {
			t.Fatalf("cleanup %v: %v\n%s", args, err, out.String())
		}
		return out.String()
	}
	state := func(id string) string {
		t.Helper()
		rec, err := st.GetSession(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return rec.State
	}

	out := run("--yes")
	if state("live") != string(engine.StateActive) || !strings.Contains(out, fmt.Sprintf("live (driver=exec, state=active, used by process %d)", pid)) {
		t.Errorf("live scenario is %q, output:\n%s", state("live"), out)
	}
	for _, id := range []string{"reused", "dead", "old"} {
		if got := state(id); got != string(engine.StateCompleted) {
			t.Errorf("session %s is %q, want it cleaned", id, got)
		}
	}
	run("--yes", "--force")
	if got := state("live"); got != string(engine.StateCompleted) {
		t.Errorf("after --force the scenario is %q", got)
	}
}

func TestCleanupSaysWhatItCouldNotCheck(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script as docker")
	}
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	bin := filepath.Join(tmp, "bin")
	if err := os.Mkdir(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	run := func(args ...string) (string, error) {
		cmd := newCleanupCmd()
		cmd.SilenceUsage, cmd.SilenceErrors = true, true
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		cmd.SetArgs(append(args, "--db", filepath.Join(tmp, "urumi.db")))
		err := cmd.Execute()
		return out.String(), err
	}

	if out, err := run(); err != nil || !strings.Contains(out, "No stranded labs") {
		t.Errorf("without Docker installed: %v\n%s", err, out)
	}

	docker := "#!/bin/sh\necho 'Cannot connect to the Docker daemon' >&2\nexit 1\n"
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(docker), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{}, {"--dry-run"}, {"--yes"}} {
		out, err := run(args...)
		if err == nil || !strings.Contains(err.Error(), "Docker Compose") {
			t.Errorf("%v: error = %v", args, err)
		}
		if !strings.Contains(out, "Couldn't check for Docker Compose labs: Cannot connect to the Docker daemon") || strings.Contains(out, "No stranded labs") {
			t.Errorf("%v printed:\n%s", args, out)
		}
	}
	out, err := run("--json")
	var report struct {
		Unchecked []engine.UncheckedDriver `json:"unchecked"`
	}
	if jsonErr := json.Unmarshal([]byte(out), &report); jsonErr != nil || err == nil || len(report.Unchecked) != 1 || report.Unchecked[0].Driver != "docker-compose" {
		t.Errorf("--json gave %v, %v:\n%s", jsonErr, err, out)
	}
}

func TestCleanupWritesALogNextToTheDatabase(t *testing.T) {
	dir := t.TempDir()
	cmd := NewRootCmd()
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	cmd.SetArgs([]string{"cleanup", "--dry-run", "--db", filepath.Join(dir, "urumi.db")})
	_ = cmd.Execute() // fails without Docker
	files, err := filepath.Glob(filepath.Join(dir, "logs", "urumi-*.log"))
	if err != nil || len(files) != 1 {
		t.Fatalf("log files = %v, %v, want one", files, err)
	}
	got, err := os.ReadFile(files[0])
	if err != nil || !strings.Contains(string(got), "msg=started command=cleanup") || !strings.Contains(string(got), "msg=stopped") {
		t.Errorf("log = %s, %v", got, err)
	}
}
