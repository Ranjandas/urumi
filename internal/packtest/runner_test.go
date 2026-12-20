package packtest

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	intdriver "github.com/Ranjandas/urumi/internal/driver"
	"github.com/Ranjandas/urumi/internal/engine"
	"github.com/Ranjandas/urumi/internal/store"
	"github.com/Ranjandas/urumi/internal/supervisor"
	pkgdriver "github.com/Ranjandas/urumi/pkg/driver"
)

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "internal-supervise" {
		if err := supervisor.RunDaemon(os.Stdin, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestRunSmokeLocal(t *testing.T) {
	smokeDir, err := filepath.Abs(filepath.Join("..", "..", "packs", "smoke-local"))
	if err != nil {
		t.Fatalf("resolve smoke-local: %v", err)
	}

	reg := pkgdriver.NewRegistry()
	if err := reg.Register(intdriver.NewExecDriver()); err != nil {
		t.Fatalf("register exec driver: %v", err)
	}

	var logs []string
	rep, err := Run(context.Background(), Options{
		PackDir:  smokeDir,
		Profile:  "exec",
		Registry: reg,
		Log:      func(line string) { logs = append(logs, line) },
	})
	if err != nil {
		t.Fatalf("Run smoke-local failed: %v\nlogs:\n%s", err, strings.Join(logs, "\n"))
	}
	if !rep.Passed {
		t.Fatalf("expected smoke-local pack test to pass, failure=%q", rep.FailureReason)
	}
	if rep.BaselineReport == nil || rep.BaselineReport.Passed {
		t.Fatalf("expected failing baseline report, got %+v", rep.BaselineReport)
	}
	if rep.SolvedReport == nil || !rep.SolvedReport.Passed || rep.SolvedReport.Score != rep.SolvedReport.MaxScore {
		t.Fatalf("expected 100%% passing solved report, got %+v", rep.SolvedReport)
	}
	if rep.StateDir != "" {
		if _, err := os.Stat(rep.StateDir); !os.IsNotExist(err) {
			t.Fatalf("expected temp state dir %s to be removed on cleanup", rep.StateDir)
		}
	}
}

func TestRunFailsOnBaselinePass(t *testing.T) {
	packDir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(packDir, "prompts"), 0o755)
	_ = os.MkdirAll(filepath.Join(packDir, "infra"), 0o755)
	_ = os.MkdirAll(filepath.Join(packDir, "solutions"), 0o755)
	_ = os.WriteFile(filepath.Join(packDir, "prompts", "q01.md"), []byte("Broken pack"), 0o644)
	_ = os.WriteFile(filepath.Join(packDir, "INFRA.md"), []byte("Host"), 0o644)
	_ = os.WriteFile(filepath.Join(packDir, "infra", "up.sh"), []byte("#!/bin/sh\necho '{\"targets\":[{\"id\":\"host\",\"label\":\"Host\",\"host\":\"127.0.0.1\"}]}'\n"), 0o755)
	_ = os.WriteFile(filepath.Join(packDir, "infra", "down.sh"), []byte("#!/bin/sh\nexit 0\n"), 0o755)
	_ = os.WriteFile(filepath.Join(packDir, "solutions", "solve-all.sh"), []byte("#!/bin/sh\nexit 0\n"), 0o755)

	scenarioYAML := `apiVersion: urumi.dev/v1beta1
kind: Scenario
metadata:
  id: broken-baseline
  title: Broken Baseline Pack
  version: 0.1.0
  difficulty: foundational
  authors:
    - name: Urumi
  license: MIT
  summary: Lab already passes before solve-all
settings:
  duration: 10m
  passingScore: 70
  modes:
    practice:
      enabled: true
domains:
  - id: core
    title: Core
infrastructure:
  defaultProfile: exec
  profiles:
    exec:
      driver: exec
      config:
        up: "./infra/up.sh"
        down: "./infra/down.sh"
      topologyFile: ./INFRA.md
      targets:
        - id: host
          label: Host
          default: true
          transport:
            type: local-pty
            shell: ["/bin/sh"]
          capabilities:
            terminal: true
questions:
  - id: q01
    type: lab
    domain: core
    title: Always passes
    weight: 100
    target: host
    promptFile: prompts/q01.md
    grading:
      checks:
        - id: chk-always-ok
          weight: 100
          probe: command
          where: host
          cmd: "true"
          assert:
            exit_code: 0
`
	if err := os.WriteFile(filepath.Join(packDir, "urumi.yaml"), []byte(scenarioYAML), 0o644); err != nil {
		t.Fatal(err)
	}

	reg := pkgdriver.NewRegistry()
	_ = reg.Register(intdriver.NewExecDriver())

	rep, err := Run(context.Background(), Options{
		PackDir:  packDir,
		Profile:  "exec",
		Registry: reg,
	})
	if err == nil || rep.Passed {
		t.Fatalf("expected pack test to fail when baseline already passes")
	}
	if !strings.Contains(rep.FailureReason, "baseline") {
		t.Fatalf("expected baseline failure reason, got %q", rep.FailureReason)
	}
}

func TestRunIsolatedLocalPack(t *testing.T) {
	t.Setenv("URUMI_HOST_SECRET", "do-not-leak-host-secret")
	fakeHostHome := t.TempDir()
	_ = os.MkdirAll(filepath.Join(fakeHostHome, ".aws"), 0o700)
	_ = os.WriteFile(filepath.Join(fakeHostHome, ".aws", "credentials"), []byte("[default]\naws_access_key_id=REAL\n"), 0o600)
	t.Setenv("HOME", fakeHostHome)

	markerDir := t.TempDir()
	downMarker := filepath.Join(markerDir, "down.marker")

	packDir := t.TempDir()
	for _, sub := range []string{"prompts", "infra", "hooks", "solutions"} {
		if err := os.MkdirAll(filepath.Join(packDir, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	_ = os.WriteFile(filepath.Join(packDir, "INFRA.md"), []byte("Workspace: `${{ .vars.WORKSPACE }}`"), 0o644)
	_ = os.WriteFile(filepath.Join(packDir, "prompts", "q01.md"), []byte("Create answer in `${{ .vars.WORKSPACE }}/answer.txt`."), 0o644)

	_ = os.WriteFile(filepath.Join(packDir, "infra", "up.sh"), []byte(`#!/bin/sh
set -eu
if [ "${URUMI_HOST_SECRET:-UNSET}" != "UNSET" ]; then
  echo "leaked secret in up.sh" >&2
  exit 1
fi
if [ -n "${AWS_ENDPOINT_URL+set}" ]; then
  echo "AWS_ENDPOINT_URL should be unset in Pass 1 (got '${AWS_ENDPOINT_URL:-}')" >&2
  exit 1
fi
mkdir -p "${URUMI_SESSION_WORKSPACE}"
touch "${URUMI_SESSION_WORKSPACE}/up.done"
`), 0o755)

	_ = os.WriteFile(filepath.Join(packDir, "infra", "targets.sh"), []byte(`#!/bin/sh
set -eu
cat <<EOF
{
  "targets": {
    "workstation": {
      "label": "Workstation",
      "host": "127.0.0.1",
      "metadata": { "workdir": "${URUMI_SESSION_WORKSPACE}" }
    }
  },
  "outputs": {
    "api_port": "4566"
  }
}
EOF
`), 0o755)

	_ = os.WriteFile(filepath.Join(packDir, "hooks", "post-start.sh"), []byte(`#!/bin/sh
set -eu
[ "${URUMI_HOST_SECRET:-UNSET}" = "UNSET" ]
[ "${AWS_ENDPOINT_URL:-}" = "http://127.0.0.1:4566" ]
[ "${HOME:-}" = "${URUMI_SESSION_HOME}" ]
[ ! -f "${HOME}/.aws/credentials" ]
printf 'HOOK_SEEDED=yes\n' >> "${URUMI_ENV_FILE}"
`), 0o755)

	downScript := `#!/bin/sh
set -eu
[ "${URUMI_HOST_SECRET:-UNSET}" = "UNSET" ]
[ "${AWS_ENDPOINT_URL:-}" = "http://127.0.0.1:4566" ]
printf 'down-ok\n' > "` + downMarker + `"
`
	_ = os.WriteFile(filepath.Join(packDir, "infra", "down.sh"), []byte(downScript), 0o755)

	solveScript := `#!/bin/sh
set -eu
[ "${URUMI_HOST_SECRET:-UNSET}" = "UNSET" ]
[ "${AWS_ENDPOINT_URL:-}" = "http://127.0.0.1:4566" ]
[ "${HOME:-}" = "${URUMI_SESSION_HOME}" ]
[ "${HOOK_SEEDED:-}" = "yes" ]
[ ! -f "${HOME}/.aws/credentials" ]
printf 'ok\n' > "${WORKSPACE}/answer.txt"
`
	_ = os.WriteFile(filepath.Join(packDir, "solutions", "solve-all.sh"), []byte(solveScript), 0o755)

	scenarioYAML := `apiVersion: urumi.dev/v1beta1
kind: Scenario
metadata:
  id: isolated-local
  title: Isolated Local Pack
  version: 1.0.0
  minAppVersion: "0.1.0"
  difficulty: foundational
  authors:
    - name: Urumi
  license: MIT
  summary: Verifies env allowlist isolation and per-session folders
settings:
  duration: 10m
  passingScore: 70
  modes:
    practice:
      enabled: true
domains:
  - id: core
    title: Core
infrastructure:
  defaultProfile: local
  profiles:
    local:
      driver: exec
      config:
        up: "./infra/up.sh"
        targets: "./infra/targets.sh"
        down: "./infra/down.sh"
      vars:
        WORKSPACE: "${{ .session.workspace }}"
      env:
        inherit: allowlist
        allow: ["PATH", "LANG", "TERM", "TMPDIR"]
        set:
          HOME: "${{ .session.home }}"
          AWS_ENDPOINT_URL: "http://127.0.0.1:${{ .outputs.api_port }}"
      outputs: ["api_port"]
      topologyFile: ./INFRA.md
      targets:
        - id: workstation
          label: Workstation
          default: true
          transport:
            type: local-pty
            shell: ["/bin/sh"]
            workdir: "${{ .vars.WORKSPACE }}"
          capabilities:
            terminal: true
            editor:
              enabled: true
              rootPath: "${{ .vars.WORKSPACE }}"
      hooks:
        post_start:
          - name: seed
            run: ./hooks/post-start.sh
            where: host
questions:
  - id: q01
    type: lab
    domain: core
    title: Isolated artifact
    weight: 100
    target: workstation
    promptFile: prompts/q01.md
    grading:
      checks:
        - id: check-isolated-env
          weight: 100
          probe: command
          where: host
          cmd: |
            [ -f "${{ .vars.WORKSPACE }}/answer.txt" ] &&
            [ "${URUMI_HOST_SECRET:-UNSET}" = "UNSET" ] &&
            [ "${AWS_ENDPOINT_URL:-}" = "http://127.0.0.1:4566" ] &&
            [ "${HOME:-}" = "${{ .session.home }}" ] &&
            [ ! -f "${HOME}/.aws/credentials" ]
          assert:
            exit_code: { eq: 0 }
`
	if err := os.WriteFile(filepath.Join(packDir, "urumi.yaml"), []byte(scenarioYAML), 0o644); err != nil {
		t.Fatal(err)
	}

	reg := pkgdriver.NewRegistry()
	if err := reg.Register(intdriver.NewExecDriver()); err != nil {
		t.Fatalf("register exec: %v", err)
	}

	var logs []string
	rep, err := Run(context.Background(), Options{
		PackDir:  packDir,
		Profile:  "local",
		Registry: reg,
		Log:      func(line string) { logs = append(logs, line) },
	})
	if err != nil || !rep.Passed {
		t.Fatalf("isolated pack test failed: err=%v rep=%+v\nlogs:\n%s", err, rep, strings.Join(logs, "\n"))
	}
	if _, err := os.Stat(downMarker); err != nil {
		t.Fatalf("expected down.sh verification marker written, stat err=%v", err)
	}
	if _, err := os.Stat(rep.StateDir); !os.IsNotExist(err) {
		t.Fatalf("expected StateDir %s removed after pass, stat err=%v", rep.StateDir, err)
	}

	// Verify KeepOnFail preserves StateDir, workspace, and home.
	_ = os.WriteFile(filepath.Join(packDir, "solutions", "solve-all.sh"), []byte("#!/bin/sh\nexit 1\n"), 0o755)
	failRep, failErr := Run(context.Background(), Options{
		PackDir:    packDir,
		Profile:    "local",
		Registry:   reg,
		KeepOnFail: true,
	})
	if failErr == nil || failRep.Passed {
		t.Fatal("expected failure when solve-all exits 1")
	}
	t.Cleanup(func() { _ = os.RemoveAll(failRep.StateDir) })
	if _, err := os.Stat(filepath.Join(failRep.StateDir, "workspace", "up.done")); err != nil {
		t.Fatalf("expected KeepOnFail to preserve session workspace/up.done: %v", err)
	}
	if _, err := os.Stat(filepath.Join(failRep.StateDir, "home")); err != nil {
		t.Fatalf("expected KeepOnFail to preserve session home: %v", err)
	}
}

func TestRunSharedVarsAcrossProfiles(t *testing.T) {
	altWorkspace := t.TempDir()
	packDir := t.TempDir()
	for _, sub := range []string{"prompts", "infra", "solutions"} {
		if err := os.MkdirAll(filepath.Join(packDir, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	_ = os.WriteFile(filepath.Join(packDir, "INFRA.md"), []byte("Workspace: ${{ .vars.WORKSPACE }}"), 0o644)
	_ = os.WriteFile(filepath.Join(packDir, "prompts", "q01.md"), []byte("Write `${{ .vars.WORKSPACE }}/result.txt`"), 0o644)
	_ = os.WriteFile(filepath.Join(packDir, "infra", "up.sh"), []byte("#!/bin/sh\nmkdir -p \"${URUMI_SESSION_WORKSPACE}\"\nrm -f \""+altWorkspace+"/result.txt\"\n"), 0o755)
	_ = os.WriteFile(filepath.Join(packDir, "infra", "down.sh"), []byte("#!/bin/sh\nrm -f \""+altWorkspace+"/result.txt\"\n"), 0o755)
	_ = os.WriteFile(filepath.Join(packDir, "solutions", "solve-all.sh"), []byte("#!/bin/sh\nset -eu\nmkdir -p \"${WORKSPACE}\"\nprintf 'done\\n' > \"${WORKSPACE}/result.txt\"\n"), 0o755)

	scenarioYAML := `apiVersion: urumi.dev/v1beta1
kind: Scenario
metadata:
  id: multi-profile-vars
  title: Multi-Profile Vars
  version: 1.0.0
  minAppVersion: "0.1.0"
  difficulty: foundational
  authors:
    - name: Urumi
  license: MIT
  summary: Verifies shared prompt and check across two profiles via vars
settings:
  duration: 10m
  passingScore: 100
  modes:
    practice:
      enabled: true
domains:
  - id: core
    title: Core
infrastructure:
  defaultProfile: local
  profiles:
    local:
      driver: exec
      config:
        up: "./infra/up.sh"
        down: "./infra/down.sh"
      vars:
        WORKSPACE: "${{ .session.workspace }}"
      topologyFile: ./INFRA.md
      targets:
        - id: ws
          label: Local WS
          default: true
          transport:
            type: local-pty
            shell: ["/bin/sh"]
            workdir: "${{ .vars.WORKSPACE }}"
          capabilities:
            terminal: true
    alt:
      driver: exec
      config:
        up: "./infra/up.sh"
        down: "./infra/down.sh"
      vars:
        WORKSPACE: "` + filepath.ToSlash(altWorkspace) + `"
      topologyFile: ./INFRA.md
      targets:
        - id: ws
          label: Alt WS
          default: true
          transport:
            type: local-pty
            shell: ["/bin/sh"]
            workdir: "${{ .vars.WORKSPACE }}"
          capabilities:
            terminal: true
questions:
  - id: q01
    type: lab
    domain: core
    title: Write shared workspace file
    weight: 100
    target: ws
    promptFile: prompts/q01.md
    grading:
      checks:
        - id: chk
          weight: 100
          probe: file
          target: ws
          path: "${{ .vars.WORKSPACE }}/result.txt"
          assert:
            exists: true
            content:
              contains: "done"
`
	if err := os.WriteFile(filepath.Join(packDir, "urumi.yaml"), []byte(scenarioYAML), 0o644); err != nil {
		t.Fatal(err)
	}

	reg := pkgdriver.NewRegistry()
	_ = reg.Register(intdriver.NewExecDriver())

	for _, prof := range []string{"local", "alt"} {
		rep, err := Run(context.Background(), Options{
			PackDir:  packDir,
			Profile:  prof,
			Registry: reg,
		})
		if err != nil || !rep.Passed {
			t.Fatalf("profile %s failed: err=%v rep=%+v", prof, err, rep)
		}
	}
}

func TestRunWithSupervisedProcessAndKeepOnFailDetach(t *testing.T) {
	helperBin := filepath.Join(t.TempDir(), "test-helper")
	buildCmd := exec.Command("go", "build", "-o", helperBin, filepath.Join("..", "supervisor", "testdata", "helper"))
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("build helper binary: %v\n%s", err, string(out))
	}

	tmp := t.TempDir()
	pidFile := filepath.Join(tmp, "proc.pid")
	childPIDFile := filepath.Join(tmp, "proc-child.pid")
	packDir := t.TempDir()
	for _, sub := range []string{"prompts", "infra", "solutions"} {
		if err := os.MkdirAll(filepath.Join(packDir, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	_ = os.WriteFile(filepath.Join(packDir, "INFRA.md"), []byte("API port: ${{ .outputs.api_http_port }}, Web URL: ${{ .targets.dash.urls.web }}"), 0o644)
	_ = os.WriteFile(filepath.Join(packDir, "prompts", "q01.md"), []byte("Fetch ${{ .targets.dash.urls.web }}"), 0o644)
	_ = os.WriteFile(filepath.Join(packDir, "infra", "up.sh"), []byte("#!/bin/sh\nset -eu\n[ -n \"${URUMI_OUTPUT_API_HTTP_PORT:-}\" ]\nmkdir -p \"${URUMI_SESSION_WORKSPACE}\"\n"), 0o755)
	_ = os.WriteFile(filepath.Join(packDir, "infra", "down.sh"), []byte("#!/bin/sh\nrm -rf \"${URUMI_SESSION_WORKSPACE}\"\n"), 0o755)
	_ = os.WriteFile(filepath.Join(packDir, "solutions", "solve-all.sh"), []byte(`#!/bin/sh
set -eu
[ -n "${API_ENDPOINT:-}" ]
printf 'solved=%s\n' "${API_ENDPOINT}" > "${URUMI_SESSION_WORKSPACE}/solved.txt"
`), 0o755)

	scenarioYAML := fmt.Sprintf(`apiVersion: urumi.dev/v1beta1
kind: Scenario
metadata:
  id: supervised-packtest
  title: Supervised Packtest
  version: 1.0.0
  minAppVersion: "0.1.0"
  difficulty: foundational
  authors:
    - name: Urumi
  license: MIT
  summary: Tests supervised process lifecycle in pack test
settings:
  duration: 10m
  passingScore: 100
  modes:
    practice:
      enabled: true
domains:
  - id: core
    title: Core
infrastructure:
  defaultProfile: local
  profiles:
    local:
      driver: exec
      config:
        up: ./infra/up.sh
        down: ./infra/down.sh
      env:
        inherit: allowlist
        allow: ["PATH", "LANG", "TERM", "TMPDIR"]
        set:
          HOME: "${{ .session.home }}"
          API_ENDPOINT: "http://127.0.0.1:${{ .outputs.api_http_port }}"
      processes:
        - name: api
          command:
            - %q
            - "--port"
            - "${{ .ports.http }}"
            - "--pid-file"
            - %q
            - "--child-pid-file"
            - %q
            - "--log-lines"
            - "noisy-process-line"
          ports: ["http"]
          target: dash
          port: http
          healthcheck:
            http: "http://127.0.0.1:${{ .ports.http }}/health"
            interval: "50ms"
            timeout: "5s"
          stop:
            signal: TERM
            timeout: 2s
      topologyFile: ./INFRA.md
      targets:
        - id: ws
          label: Workstation
          default: true
          transport:
            type: local-pty
            shell: ["/bin/sh"]
            workdir: "${{ .session.workspace }}"
          capabilities:
            terminal: true
        - id: dash
          label: API Dashboard
          transport:
            type: http-proxy
            port: 8080
            path: /health
          capabilities:
            webTab: true
questions:
  - id: q01
    type: lab
    domain: core
    title: Verify API process
    weight: 100
    target: ws
    promptFile: prompts/q01.md
    grading:
      checks:
        - id: http-ok
          weight: 50
          probe: http
          url: "http://127.0.0.1:${{ .outputs.api_http_port }}/health"
          assert:
            status: { eq: 200 }
        - id: file-ok
          weight: 50
          probe: file
          where: host
          path: "${{ .session.workspace }}/solved.txt"
          assert:
            exists: true
            content:
              contains: "solved=http://127.0.0.1:${{ .outputs.api_http_port }}"
`, helperBin, pidFile, childPIDFile)
	if err := os.WriteFile(filepath.Join(packDir, "urumi.yaml"), []byte(scenarioYAML), 0o644); err != nil {
		t.Fatal(err)
	}

	reg := pkgdriver.NewRegistry()
	_ = reg.Register(intdriver.NewExecDriver())

	// 1. Passing run starts helper, solves, grades, and stops both helper & child cleanly. The
	// process's own output stays out of the test's output.
	var passLog strings.Builder
	rep, err := Run(context.Background(), Options{
		PackDir:  packDir,
		Profile:  "local",
		Registry: reg,
		Log:      func(line string) { passLog.WriteString(line + "\n") },
	})
	if err != nil || !rep.Passed {
		t.Fatalf("supervised packtest failed: err=%v rep=%+v", err, rep)
	}
	if strings.Contains(passLog.String(), "noisy-process-line") {
		t.Fatalf("process output leaked into a passing pack test:\n%s", passLog.String())
	}
	readPID := func(p string) int {
		raw, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("read %s: %v", p, err)
		}
		v, _ := strconv.Atoi(strings.TrimSpace(string(raw)))
		return v
	}
	p1 := readPID(pidFile)
	c1 := readPID(childPIDFile)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		a1, _, _ := supervisor.CheckProcessAlive(p1, "")
		a2, _, _ := supervisor.CheckProcessAlive(c1, "")
		if !a1 && !a2 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if a1, _, _ := supervisor.CheckProcessAlive(p1, ""); a1 {
		t.Fatalf("expected helper (%d) stopped after packtest pass", p1)
	}

	// 2. Failing run with KeepOnFail + Store detaches processes so Reaper cleans them later.
	st, err := store.Open(filepath.Join(tmp, "keep.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	_ = os.WriteFile(filepath.Join(packDir, "solutions", "solve-all.sh"), []byte("#!/bin/sh\nexit 1\n"), 0o755)

	var failLog strings.Builder
	failRep, failErr := Run(context.Background(), Options{
		PackDir:    packDir,
		Profile:    "local",
		Registry:   reg,
		Store:      st,
		KeepOnFail: true,
		Log:        func(line string) { failLog.WriteString(line + "\n") },
	})
	if failErr == nil || failRep.Passed {
		t.Fatal("expected packtest failure when solve-all exits 1")
	}
	t.Cleanup(func() { _ = os.RemoveAll(failRep.StateDir) })
	// A failed test shows the process's last log lines once, and where its log file is kept.
	if got := strings.Count(failLog.String(), "[api] noisy-process-line"); got != 1 {
		t.Fatalf("want the process's last log lines once in a failed pack test, got %d:\n%s", got, failLog.String())
	}
	if !strings.Contains(failLog.String(), filepath.Join(failRep.StateDir, "logs")) {
		t.Fatalf("want the kept log folder named in a failed pack test:\n%s", failLog.String())
	}

	p2 := readPID(pidFile)
	c2 := readPID(childPIDFile)
	t.Cleanup(func() {
		killPID(p2)
		killPID(c2)
	})

	if alive, _, _ := supervisor.CheckProcessAlive(p2, ""); !alive {
		t.Fatalf("expected KeepOnFail to keep helper (%d) running after packtest exit", p2)
	}

	reaper := engine.NewReaper(st, reg, filepath.Dir(failRep.StateDir))
	labs, err := reaper.Discover(context.Background())
	if err != nil || len(labs) == 0 {
		t.Fatalf("expected KeepOnFail orphan process discovered, labs=%+v err=%v", labs, err)
	}
	if _, err := reaper.Cleanup(context.Background(), labs, false, nil); err != nil {
		t.Fatalf("Reaper Cleanup failed: %v", err)
	}
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		a1, _, _ := supervisor.CheckProcessAlive(p2, "")
		a2, _, _ := supervisor.CheckProcessAlive(c2, "")
		if !a1 && !a2 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if a1, _, _ := supervisor.CheckProcessAlive(p2, ""); a1 {
		t.Fatalf("expected KeepOnFail helper (%d) stopped by Reaper", p2)
	}
	if a2, _, _ := supervisor.CheckProcessAlive(c2, ""); a2 {
		t.Fatalf("expected KeepOnFail child (%d) stopped by Reaper", c2)
	}
}

func TestRunProvisionFailureTearsDown(t *testing.T) {
	markerDir := t.TempDir()
	upMarker := filepath.Join(markerDir, "up.marker")
	downMarker := filepath.Join(markerDir, "down.marker")

	packDir := t.TempDir()
	for _, sub := range []string{"prompts", "infra", "solutions"} {
		if err := os.MkdirAll(filepath.Join(packDir, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	_ = os.WriteFile(filepath.Join(packDir, "INFRA.md"), []byte("Host"), 0o644)
	_ = os.WriteFile(filepath.Join(packDir, "prompts", "q01.md"), []byte("Do task"), 0o644)
	_ = os.WriteFile(filepath.Join(packDir, "infra", "up.sh"), []byte("#!/bin/sh\nprintf 'up\\n' >> "+upMarker+"\nexit 1\n"), 0o755)
	_ = os.WriteFile(filepath.Join(packDir, "infra", "down.sh"), []byte("#!/bin/sh\nprintf 'down\\n' >> "+downMarker+"\n"), 0o755)
	_ = os.WriteFile(filepath.Join(packDir, "solutions", "solve-all.sh"), []byte("#!/bin/sh\nexit 0\n"), 0o755)

	scenarioYAML := `apiVersion: urumi.dev/v1beta1
kind: Scenario
metadata:
  id: prov-fail-teardown
  title: Provision Fail Teardown
  version: 1.0.0
  difficulty: foundational
  authors:
    - name: Urumi
  license: MIT
  summary: Verifies pack test runs teardown when provisioning fails
settings:
  duration: 10m
  passingScore: 100
  modes:
    practice:
      enabled: true
domains:
  - id: core
    title: Core
infrastructure:
  defaultProfile: exec
  profiles:
    exec:
      driver: exec
      config:
        up: ./infra/up.sh
        down: ./infra/down.sh
      topologyFile: ./INFRA.md
      targets:
        - id: ws
          label: Workstation
          default: true
          transport:
            type: local-pty
            shell: ["/bin/sh"]
          capabilities:
            terminal: true
questions:
  - id: q01
    type: lab
    domain: core
    title: Lab
    weight: 100
    target: ws
    promptFile: prompts/q01.md
    grading:
      checks:
        - id: chk
          weight: 100
          probe: command
          where: host
          cmd: "false"
          assert:
            exit_code: 0
`
	if err := os.WriteFile(filepath.Join(packDir, "urumi.yaml"), []byte(scenarioYAML), 0o644); err != nil {
		t.Fatal(err)
	}

	reg := pkgdriver.NewRegistry()
	if err := reg.Register(intdriver.NewExecDriver()); err != nil {
		t.Fatal(err)
	}

	// KeepOnFail=false: down.sh runs once and state dir is removed.
	rep, err := Run(context.Background(), Options{
		PackDir:  packDir,
		Profile:  "exec",
		Registry: reg,
	})
	if err == nil || rep.Passed {
		t.Fatalf("expected provision failure, got rep=%+v err=%v", rep, err)
	}
	rawDown, err := os.ReadFile(downMarker)
	if err != nil {
		t.Fatalf("expected downMarker written: %v", err)
	}
	if got := strings.Count(string(rawDown), "down\n"); got != 1 {
		t.Fatalf("expected down.sh to run once, ran %d times (%q)", got, string(rawDown))
	}
	if _, err := os.Stat(rep.StateDir); !os.IsNotExist(err) {
		t.Fatalf("expected state dir %s removed, stat err=%v", rep.StateDir, err)
	}

	// KeepOnFail=true: down.sh does NOT run and state dir is preserved.
	_ = os.Remove(downMarker)
	keepRep, keepErr := Run(context.Background(), Options{
		PackDir:    packDir,
		Profile:    "exec",
		Registry:   reg,
		KeepOnFail: true,
	})
	if keepErr == nil || keepRep.Passed {
		t.Fatalf("expected provision failure with KeepOnFail=true, got rep=%+v err=%v", keepRep, keepErr)
	}
	t.Cleanup(func() { _ = os.RemoveAll(keepRep.StateDir) })
	if _, err := os.Stat(downMarker); !os.IsNotExist(err) {
		t.Fatalf("expected down.sh skipped on KeepOnFail=true, stat err=%v", err)
	}
	if _, err := os.Stat(keepRep.StateDir); err != nil {
		t.Fatalf("expected state dir %s preserved on KeepOnFail=true: %v", keepRep.StateDir, err)
	}
}

func TestBaselinePassingChecksReported(t *testing.T) {
	tmp := t.TempDir()
	packDir := filepath.Join(tmp, "partial-baseline-pack")
	for _, sub := range []string{"infra", "prompts", "solutions"} {
		if err := os.MkdirAll(filepath.Join(packDir, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(packDir, "INFRA.md"), []byte("Local workspace"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(packDir, "infra", "up.sh"), []byte("#!/bin/sh\nset -eu\nmkdir -p \"${URUMI_SESSION_WORKSPACE}\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(packDir, "infra", "down.sh"), []byte("#!/bin/sh\nrm -rf \"${URUMI_SESSION_WORKSPACE}\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(packDir, "prompts", "q01.md"), []byte("Create marker"), 0o644); err != nil {
		t.Fatal(err)
	}
	solveSh := `#!/bin/sh
set -eu
mkdir -p "$URUMI_SESSION_WORKSPACE"
echo "done" > "$URUMI_SESSION_WORKSPACE/solved.txt"
`
	if err := os.WriteFile(filepath.Join(packDir, "solutions", "solve-all.sh"), []byte(solveSh), 0o755); err != nil {
		t.Fatal(err)
	}

	scenarioYAML := `apiVersion: urumi.dev/v1beta1
kind: Scenario
metadata:
  id: partial-baseline-pack
  title: Partial Baseline Pack
  version: 1.0.0
settings:
  duration: 15m
  passingScore: 70
domains:
  - id: core
    title: Core
infrastructure:
  defaultProfile: local
  profiles:
    local:
      driver: exec
      config:
        up: ./infra/up.sh
        down: ./infra/down.sh
      topologyFile: ./INFRA.md
      targets:
        - id: ws
          label: Workstation
          default: true
          transport:
            type: local-pty
            shell: ["/bin/sh"]
          capabilities:
            terminal: true
questions:
  - id: q01
    type: lab
    domain: core
    title: Task with one free check
    weight: 100
    target: ws
    promptFile: prompts/q01.md
    grading:
      checks:
        - id: already-passes
          description: Always true at baseline
          weight: 30
          probe: command
          where: host
          cmd: "echo ok"
          assert:
            exit_code: 0
        - id: needs-solution
          description: Requires solve-all.sh
          weight: 70
          probe: file
          where: host
          path: "${{ .session.workspace }}/solved.txt"
          assert:
            exists: true
`
	if err := os.WriteFile(filepath.Join(packDir, "urumi.yaml"), []byte(scenarioYAML), 0o644); err != nil {
		t.Fatal(err)
	}

	reg := pkgdriver.NewRegistry()
	if err := reg.Register(intdriver.NewExecDriver()); err != nil {
		t.Fatal(err)
	}

	var logs []string
	rep, err := Run(context.Background(), Options{
		PackDir:  packDir,
		Profile:  "local",
		Registry: reg,
		Log: func(line string) {
			logs = append(logs, line)
		},
	})
	if err != nil || !rep.Passed {
		t.Fatalf("expected Run to pass when baseline does not pass question/scenario, err=%v rep=%+v", err, rep)
	}
	if len(rep.BaselinePassingChecks) != 1 || rep.BaselinePassingChecks[0].CheckID != "already-passes" || rep.BaselinePassingChecks[0].QuestionID != "q01" {
		t.Fatalf("unexpected BaselinePassingChecks: %+v", rep.BaselinePassingChecks)
	}
	loggedWarning := false
	for _, l := range logs {
		if strings.Contains(l, "already-passes") && strings.Contains(l, "baseline") {
			loggedWarning = true
			break
		}
	}
	if !loggedWarning {
		t.Fatalf("expected baseline passing check ID logged, logs=%v", logs)
	}
}

// killPID stops a process the test left running, on any system.
func killPID(pid int) {
	if p, err := os.FindProcess(pid); err == nil {
		_ = p.Kill()
	}
}
