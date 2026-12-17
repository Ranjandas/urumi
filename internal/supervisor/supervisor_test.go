package supervisor

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/Ranjandas/urumi/pkg/schema"
	"github.com/coder/websocket"
)

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "internal-supervise" {
		if err := RunDaemon(os.Stdin, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// exe adds the suffix that Windows needs to run a program.
func exe(path string) string {
	if runtime.GOOS == "windows" {
		return path + ".exe"
	}
	return path
}

// forceKill ends only pid, like kill -9 or Task Manager.
func forceKill(pid int) error {
	p, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	return p.Kill()
}

func buildTestHelper(t *testing.T) string {
	t.Helper()
	bin := exe(filepath.Join(t.TempDir(), "test-helper"))
	cmd := exec.Command("go", "build", "-o", bin, "./testdata/helper")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build helper binary: %v\n%s", err, string(out))
	}
	return bin
}

func buildRealUrumiBinary(t *testing.T) string {
	t.Helper()
	bin := exe(filepath.Join(t.TempDir(), "urumi"))
	rootDir, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve repo root: %v", err)
	}
	cmd := exec.Command("go", "build", "-o", bin, "./cmd/urumi")
	cmd.Dir = rootDir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build urumi binary: %v\n%s", err, string(out))
	}
	return bin
}

func readPIDFile(t *testing.T, path string, timeout time.Duration) int {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		raw, err := os.ReadFile(path)
		if err == nil {
			s := strings.TrimSpace(string(raw))
			if pid, pErr := strconv.Atoi(s); pErr == nil && pid > 1 {
				return pid
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("timed out reading PID file %s", path)
	return 0
}

func waitForPIDsGone(t *testing.T, timeout time.Duration, checks ...struct {
	pid       int
	startTime string
	label     string
}) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		allGone := true
		for _, chk := range checks {
			alive, mismatch, _ := CheckProcessAlive(chk.pid, chk.startTime)
			if alive && !mismatch {
				allGone = false
				break
			}
		}
		if allGone {
			return
		}
		if time.Now().After(deadline) {
			for _, chk := range checks {
				alive, mismatch, _ := CheckProcessAlive(chk.pid, chk.startTime)
				if alive && !mismatch {
					_ = forceKill(chk.pid)
					t.Errorf("%s (pid=%d) still alive after %s", chk.label, chk.pid, timeout)
				}
			}
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func writeSupervisedTestPack(t *testing.T, helperBin, pidFile, childPIDFile, stopTimeout string) string {
	t.Helper()
	packDir := t.TempDir()
	for _, sub := range []string{"prompts", "infra"} {
		if err := os.MkdirAll(filepath.Join(packDir, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	_ = os.WriteFile(filepath.Join(packDir, "INFRA.md"), []byte("Supervised lab"), 0o644)
	_ = os.WriteFile(filepath.Join(packDir, "prompts", "q1.md"), []byte("Task 1"), 0o644)
	_ = os.WriteFile(filepath.Join(packDir, "infra", "up.sh"), []byte("#!/bin/sh\necho up\n"), 0o755)
	_ = os.WriteFile(filepath.Join(packDir, "infra", "down.sh"), []byte("#!/bin/sh\necho down\n"), 0o755)
	_ = os.WriteFile(filepath.Join(packDir, "infra", "targets.sh"), []byte(`#!/bin/sh
echo '{"targets":{"ws":{"host":"127.0.0.1"}}}'
`), 0o755)

	examYAML := fmt.Sprintf(`apiVersion: urumi.dev/v1
kind: ExamPack
metadata:
  id: sup-sigkill-pack
  title: Supervised Sigkill Pack
  version: 1.0.0
  minAppVersion: "1.0.0"
  track: Smoke
  difficulty: foundational
  authors:
    - name: Urumi
  license: MIT
  summary: Verifies real urumi SIGKILL cleanup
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
        targets: ./infra/targets.sh
        down: ./infra/down.sh
      processes:
        - name: helper
          command:
            - %q
            - "--port"
            - "${{ .ports.http }}"
            - "--pid-file"
            - %q
            - "--child-pid-file"
            - %q
          ports: ["http"]
          healthcheck:
            http: "http://127.0.0.1:${{ .ports.http }}/health"
            interval: "100ms"
            timeout: "10s"
          stop:
            signal: TERM
            timeout: %q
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
questions:
  - id: q1
    type: lab
    domain: core
    title: Q1
    weight: 100
    target: ws
    promptFile: prompts/q1.md
    grading:
      checks:
        - id: chk
          weight: 100
          probe: command
          where: host
          cmd: "true"
          assert:
            exit_code: { eq: 0 }
`, helperBin, pidFile, childPIDFile, stopTimeout)
	if err := os.WriteFile(filepath.Join(packDir, "exam.yaml"), []byte(examYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	return packDir
}

func startRealUrumiServer(t *testing.T, urumiBin, packDir string, attrs ...func(*syscall.SysProcAttr)) (cmd *exec.Cmd, baseURL, token string) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "state", "urumi.db")
	cmd = exec.Command(urumiBin, "ui", "--port", "0", "--no-open", "--db", dbPath, "--pack-dir", packDir)
	for _, set := range attrs {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
		set(cmd.SysProcAttr)
	}
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("stdout pipe: %v", err)
	}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		t.Fatalf("start urumi ui: %v", err)
	}
	t.Cleanup(func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
	})

	readyCh := make(chan [2]string, 1)
	go func() {
		sc := bufio.NewScanner(stdoutPipe)
		for sc.Scan() {
			line := sc.Text()
			if idx := strings.Index(line, "Open browser: "); idx >= 0 {
				rawURL := strings.TrimSpace(line[idx+len("Open browser: "):])
				if u, uErr := url.Parse(rawURL); uErr == nil {
					frag, _ := url.ParseQuery(u.Fragment)
					tok := frag.Get("token")
					base := fmt.Sprintf("%s://%s", u.Scheme, u.Host)
					select {
					case readyCh <- [2]string{base, tok}:
					default:
					}
				}
			}
		}
	}()

	select {
	case info := <-readyCh:
		return cmd, info[0], info[1]
	case <-time.After(15 * time.Second):
		t.Fatal("timed out waiting for urumi ui to start listening")
		return nil, "", ""
	}
}

func createAndWaitSessionActive(t *testing.T, baseURL, token string) string {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, baseURL+"/api/sessions", strings.NewReader(`{"packId":"sup-sigkill-pack","profile":"local","mode":"practice","trustSource":true}`))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("create session status=%d body=%s", resp.StatusCode, string(body))
	}
	var created struct {
		Session struct {
			ID string `json:"id"`
		} `json:"session"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&created); err != nil {
		t.Fatalf("decode session create: %v", err)
	}

	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		gReq, _ := http.NewRequest(http.MethodGet, baseURL+"/api/sessions/"+created.Session.ID, nil)
		gReq.Header.Set("Authorization", "Bearer "+token)
		gResp, gErr := http.DefaultClient.Do(gReq)
		if gErr == nil {
			var detail struct {
				Session struct {
					State        string `json:"state"`
					ErrorMessage string `json:"errorMessage"`
				} `json:"session"`
			}
			_ = json.NewDecoder(gResp.Body).Decode(&detail)
			_ = gResp.Body.Close()
			if detail.Session.State == "active" {
				return created.Session.ID
			}
			if detail.Session.State == "failed" {
				t.Fatalf("session provisioning failed: %s", detail.Session.ErrorMessage)
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for session %s to become active", created.Session.ID)
	return ""
}

func TestForceKilledUrumiStopsHelperAndChild(t *testing.T) {
	urumiBin := buildRealUrumiBinary(t)
	helperBin := buildTestHelper(t)

	tmp := t.TempDir()
	pidFile := filepath.Join(tmp, "helper.pid")
	childPIDFile := filepath.Join(tmp, "child.pid")
	packDir := writeSupervisedTestPack(t, helperBin, pidFile, childPIDFile, "2s")

	cmd, baseURL, token := startRealUrumiServer(t, urumiBin, packDir)
	_ = createAndWaitSessionActive(t, baseURL, token)

	hPID := readPIDFile(t, pidFile, 5*time.Second)
	cPID := readPIDFile(t, childPIDFile, 5*time.Second)
	hStart, hAlive, _ := ReadProcessStartTime(hPID)
	cStart, cAlive, _ := ReadProcessStartTime(cPID)
	if !hAlive || !cAlive {
		t.Fatalf("expected helper (%d alive=%v) and child (%d alive=%v) running", hPID, hAlive, cPID, cAlive)
	}

	// Kill real Urumi server with SIGKILL (cannot be trapped).
	if err := cmd.Process.Kill(); err != nil {
		t.Fatalf("send SIGKILL to urumi: %v", err)
	}
	_ = cmd.Wait()

	// Both helper and child must exit within stop.timeout + 2s (4s).
	waitForPIDsGone(t, 4*time.Second,
		struct {
			pid       int
			startTime string
			label     string
		}{hPID, hStart, "helper"},
		struct {
			pid       int
			startTime string
			label     string
		}{cPID, cStart, "child"},
	)
}

func TestRealUrumiSIGKILLWithOpenPTY(t *testing.T) {
	urumiBin := buildRealUrumiBinary(t)
	helperBin := buildTestHelper(t)

	tmp := t.TempDir()
	pidFile := filepath.Join(tmp, "helper.pid")
	childPIDFile := filepath.Join(tmp, "child.pid")
	packDir := writeSupervisedTestPack(t, helperBin, pidFile, childPIDFile, "2s")

	cmd, baseURL, token := startRealUrumiServer(t, urumiBin, packDir)
	sid := createAndWaitSessionActive(t, baseURL, token)

	// Open an interactive lab terminal (PTY WebSocket) to ensure pipe FDs do not leak to it.
	tReq, _ := http.NewRequest(http.MethodPost, baseURL+"/api/sessions/"+sid+"/targets/ws/terminals", strings.NewReader(`{"termId":"main","rows":24,"cols":80}`))
	tReq.Header.Set("Authorization", "Bearer "+token)
	tReq.Header.Set("Content-Type", "application/json")
	tResp, err := http.DefaultClient.Do(tReq)
	if err != nil {
		t.Fatalf("create terminal: %v", err)
	}
	var termOut struct {
		WSPath string `json:"wsPath"`
	}
	_ = json.NewDecoder(tResp.Body).Decode(&termOut)
	tResp.Body.Close()

	wsURL := "ws" + strings.TrimPrefix(baseURL, "http") + termOut.WSPath
	dialCtx, dialCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer dialCancel()
	wsConn, _, err := websocket.Dial(dialCtx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer " + token}},
	})
	if err != nil {
		t.Fatalf("dial pty ws: %v", err)
	}
	defer wsConn.CloseNow()

	if err := wsConn.Write(dialCtx, websocket.MessageBinary, []byte("echo PTY_PIPE_TEST\n")); err != nil {
		t.Fatalf("write pty: %v", err)
	}

	hPID := readPIDFile(t, pidFile, 5*time.Second)
	cPID := readPIDFile(t, childPIDFile, 5*time.Second)
	hStart, _, _ := ReadProcessStartTime(hPID)
	cStart, _, _ := ReadProcessStartTime(cPID)

	if err := cmd.Process.Kill(); err != nil {
		t.Fatalf("SIGKILL urumi with open PTY: %v", err)
	}
	_ = cmd.Wait()

	waitForPIDsGone(t, 4*time.Second,
		struct {
			pid       int
			startTime string
			label     string
		}{hPID, hStart, "helper-with-pty"},
		struct {
			pid       int
			startTime string
			label     string
		}{cPID, cStart, "child-with-pty"},
	)
}

func TestForceKillAfterStopTimeout(t *testing.T) {
	helperBin := buildTestHelper(t)
	tmp := t.TempDir()
	pidFile := filepath.Join(tmp, "stubborn.pid")
	childPIDFile := filepath.Join(tmp, "stubborn-child.pid")

	mgr, res, err := StartProcesses(context.Background(), StartOptions{
		SessionID: "sess-ignore-term",
		StateDir:  tmp,
		Processes: []schema.ProcessSpec{
			{
				Name: "stubborn",
				Command: []string{
					helperBin,
					"--port", "${{ .ports.http }}",
					"--pid-file", pidFile,
					"--child-pid-file", childPIDFile,
					"--ignore-term",
				},
				Ports: []string{"http"},
				Healthcheck: &schema.ProcessHealthcheck{
					HTTP:     "http://127.0.0.1:${{ .ports.http }}/health",
					Interval: "50ms",
					Timeout:  "5s",
				},
				Stop: &schema.ProcessStopSpec{
					Signal:  "TERM",
					Timeout: "400ms",
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("StartProcesses: %v", err)
	}
	if res.Outputs["stubborn_http_port"] == nil {
		t.Fatalf("expected stubborn_http_port output, got %+v", res.Outputs)
	}

	hPID := readPIDFile(t, pidFile, 5*time.Second)
	cPID := readPIDFile(t, childPIDFile, 5*time.Second)
	hStart, _, _ := ReadProcessStartTime(hPID)
	cStart, _, _ := ReadProcessStartTime(cPID)

	startStop := time.Now()
	if err := mgr.Stop(context.Background()); err != nil {
		t.Fatalf("mgr.Stop: %v", err)
	}
	elapsed := time.Since(startStop)
	if elapsed < 300*time.Millisecond {
		t.Fatalf("expected Stop to wait for stop.timeout before SIGKILL, elapsed=%s", elapsed)
	}

	waitForPIDsGone(t, 2*time.Second,
		struct {
			pid       int
			startTime string
			label     string
		}{hPID, hStart, "stubborn-helper"},
		struct {
			pid       int
			startTime string
			label     string
		}{cPID, cStart, "stubborn-child"},
	)
}

func TestStopVerifiedProcessRejectsStartTimeMismatch(t *testing.T) {
	helperBin := buildTestHelper(t)
	tmp := t.TempDir()
	pidFile := filepath.Join(tmp, "live.pid")

	cmd := exec.Command(helperBin, "--sleep", "--pid-file", pidFile)
	if err := cmd.Start(); err != nil {
		t.Fatalf("start live process: %v", err)
	}
	t.Cleanup(func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})

	pid := readPIDFile(t, pidFile, 5*time.Second)
	status, err := StopVerifiedProcess(pid, 0, "bogus:99999.000", "KILL", time.Second)
	if err != nil {
		t.Fatalf("expected nil err on mismatch, got %v", err)
	}
	if status != "mismatch" {
		t.Fatalf("expected mismatch status, got %q", status)
	}

	// Process must still be running cleanly (never signaled).
	actual, alive, rErr := ReadProcessStartTime(pid)
	if rErr != nil || !alive || actual == "" {
		t.Fatalf("expected live process untouched after start-time mismatch, alive=%v actual=%q err=%v", alive, actual, rErr)
	}

	// Matching start time stops it cleanly.
	status2, err2 := StopVerifiedProcess(pid, 0, actual, "KILL", time.Second)
	if err2 != nil || (status2 != "killed" && status2 != "stopped") {
		t.Fatalf("expected matched PID stopped/killed, got status=%q err=%v", status2, err2)
	}
}

func TestHealthcheckFailuresEarlyExitAndPortRetry(t *testing.T) {
	helperBin := buildTestHelper(t)

	t.Run("early exit includes tail log lines and stops earlier process", func(t *testing.T) {
		tmp := t.TempDir()
		p1PIDFile := filepath.Join(tmp, "p1.pid")

		_, _, err := StartProcesses(context.Background(), StartOptions{
			SessionID: "sess-hc-fail",
			StateDir:  tmp,
			Processes: []schema.ProcessSpec{
				{
					Name:    "first",
					Command: []string{helperBin, "--port", "${{ .ports.http }}", "--pid-file", p1PIDFile},
					Ports:   []string{"http"},
					Healthcheck: &schema.ProcessHealthcheck{
						TCP:      "http",
						Interval: "50ms",
						Timeout:  "5s",
					},
				},
				{
					Name:    "second",
					Command: []string{helperBin, "--log-lines", "fatal config error line 1,fatal detail line 2", "--exit-code", "2"},
				},
			},
		})
		if err == nil {
			t.Fatal("expected StartProcesses to fail on second process exit")
		}
		if !strings.Contains(err.Error(), "fatal detail line 2") {
			t.Fatalf("expected tail log line in error, got: %v", err)
		}

		// Ensure first process was rolled back cleanly.
		if raw, rErr := os.ReadFile(p1PIDFile); rErr == nil {
			if p1PID, _ := strconv.Atoi(strings.TrimSpace(string(raw))); p1PID > 1 {
				deadline := time.Now().Add(3 * time.Second)
				for time.Now().Before(deadline) {
					alive, _, _ := CheckProcessAlive(p1PID, "")
					if !alive {
						break
					}
					time.Sleep(25 * time.Millisecond)
				}
				if alive, _, _ := CheckProcessAlive(p1PID, ""); alive {
					t.Fatalf("expected first process (pid=%d) stopped when second failed", p1PID)
				}
			}
		}
	})

	t.Run("healthcheck timeout includes tail log lines and stops process", func(t *testing.T) {
		tmp := t.TempDir()
		slowPIDFile := filepath.Join(tmp, "slow.pid")

		_, _, err := StartProcesses(context.Background(), StartOptions{
			SessionID: "sess-hc-timeout",
			StateDir:  tmp,
			Processes: []schema.ProcessSpec{
				{
					Name:    "slow",
					Command: []string{helperBin, "--sleep", "--pid-file", slowPIDFile, "--log-lines", "booting slow service"},
					Healthcheck: &schema.ProcessHealthcheck{
						Command:  []string{helperBin, "--exit-code", "1"},
						Interval: "50ms",
						Timeout:  "300ms",
					},
				},
			},
		})
		if err == nil {
			t.Fatal("expected StartProcesses to fail on healthcheck timeout")
		}
		if !strings.Contains(err.Error(), "booting slow service") {
			t.Fatalf("expected tail log line in timeout error, got: %v", err)
		}
		if raw, rErr := os.ReadFile(slowPIDFile); rErr == nil {
			if slowPID, _ := strconv.Atoi(strings.TrimSpace(string(raw))); slowPID > 1 {
				deadline := time.Now().Add(3 * time.Second)
				for time.Now().Before(deadline) {
					alive, _, _ := CheckProcessAlive(slowPID, "")
					if !alive {
						break
					}
					time.Sleep(25 * time.Millisecond)
				}
				if alive, _, _ := CheckProcessAlive(slowPID, ""); alive {
					t.Fatalf("expected slow process (pid=%d) stopped on healthcheck timeout", slowPID)
				}
			}
		}
	})

	t.Run("early exit triggers single retry with new allocated port", func(t *testing.T) {
		tmp := t.TempDir()
		failMarker := filepath.Join(tmp, "failed-once")
		portFile := filepath.Join(tmp, "ports.txt")

		mgr, res, err := StartProcesses(context.Background(), StartOptions{
			SessionID: "sess-port-retry",
			StateDir:  tmp,
			Processes: []schema.ProcessSpec{
				{
					Name: "retried",
					Command: []string{
						helperBin,
						"--port", "${{ .ports.http }}",
						"--port-file", portFile,
						"--fail-once-file", failMarker,
					},
					Ports: []string{"http"},
					Healthcheck: &schema.ProcessHealthcheck{
						HTTP:     "http://127.0.0.1:${{ .ports.http }}/health",
						Interval: "50ms",
						Timeout:  "5s",
					},
				},
			},
		})
		if err != nil {
			t.Fatalf("expected retry to succeed, got: %v", err)
		}
		defer mgr.Stop(context.Background())

		rawPorts, _ := os.ReadFile(portFile)
		lines := strings.Fields(strings.TrimSpace(string(rawPorts)))
		if len(lines) != 2 {
			t.Fatalf("expected 2 port allocations across retry, got %v", lines)
		}
		finalPort, _ := res.Outputs["retried_http_port"].(int)
		if finalPort <= 0 || strconv.Itoa(finalPort) != lines[1] {
			t.Fatalf("expected final output port %d == second attempt port %q", finalPort, lines[1])
		}
	})
}

func TestConcurrentSessionsAllocateDistinctPorts(t *testing.T) {
	helperBin := buildTestHelper(t)

	type outcome struct {
		mgr  *Manager
		port int
		err  error
	}
	ch := make(chan outcome, 2)
	var wg sync.WaitGroup

	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			tmp := t.TempDir()
			mgr, res, err := StartProcesses(context.Background(), StartOptions{
				SessionID: fmt.Sprintf("concurrent-%d", idx),
				StateDir:  tmp,
				Processes: []schema.ProcessSpec{
					{
						Name:    "svc",
						Command: []string{helperBin, "--port", "${{ .ports.http }}"},
						Ports:   []string{"http"},
						Healthcheck: &schema.ProcessHealthcheck{
							HTTP:     "http://127.0.0.1:${{ .ports.http }}/health",
							Interval: "50ms",
							Timeout:  "5s",
						},
					},
				},
			})
			portVal := 0
			if res != nil {
				portVal, _ = res.Outputs["svc_http_port"].(int)
			}
			ch <- outcome{mgr: mgr, port: portVal, err: err}
		}(i)
	}
	wg.Wait()
	close(ch)

	var outs []outcome
	for o := range ch {
		if o.mgr != nil {
			defer o.mgr.Stop(context.Background())
		}
		if o.err != nil {
			t.Fatalf("concurrent StartProcesses failed: %v", o.err)
		}
		outs = append(outs, o)
	}
	if len(outs) != 2 || outs[0].port == 0 || outs[1].port == 0 || outs[0].port == outs[1].port {
		t.Fatalf("expected two distinct active ports, got %+v", outs)
	}

	// Verify both endpoints are serving HTTP concurrently.
	for _, o := range outs {
		c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", o.port), time.Second)
		if err != nil {
			t.Fatalf("expected port %d reachable: %v", o.port, err)
		}
		_ = c.Close()
	}
}

func TestLogCapTruncatesAt10MB(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "capped.log")
	w, err := newCappedLogWriter(logPath, 5, nil)
	if err != nil {
		t.Fatalf("newCappedLogWriter: %v", err)
	}

	chunk := strings.Repeat("a", 1024*1024) + "\n"
	for i := 0; i < 12; i++ {
		if _, err := w.Write([]byte(chunk)); err != nil {
			t.Fatalf("Write %d: %v", i, err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	info, err := os.Stat(logPath)
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if info.Size() > MaxProcessLogBytes+int64(len(truncatedNotice))+16 {
		t.Fatalf("log file grew unexpectedly large: %d", info.Size())
	}
	rawTail := ReadLastLogLines(logPath, 5)
	joined := strings.Join(rawTail, "\n")
	if !strings.Contains(joined, "truncated at 10 MB") {
		t.Fatalf("expected truncation notice in tail, got %q", joined)
	}
}
