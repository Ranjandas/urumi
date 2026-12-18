package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	intdriver "github.com/Ranjandas/urumi/internal/driver"
	"github.com/Ranjandas/urumi/internal/engine"
	"github.com/Ranjandas/urumi/internal/store"
	"github.com/Ranjandas/urumi/pkg/driver"
	"github.com/coder/websocket"
)

func newTestServer(t *testing.T, packDirs []string) (*Server, string, context.CancelFunc) {
	t.Helper()
	return newTestServerWith(t, packDirs, nil)
}

// newTestServerWith is newTestServer with changes to the server's Config.
func newTestServerWith(t *testing.T, packDirs []string, configure func(*Config)) (*Server, string, context.CancelFunc) {
	t.Helper()

	tmp := t.TempDir()
	st, err := store.Open(filepath.Join(tmp, "urumi.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	// Most tests are not about the question whether to trust a pack.
	for _, dir := range packDirs {
		dirs, _ := filepath.Glob(filepath.Join(dir, "*"))
		for _, source := range append(dirs, dir) {
			abs, _ := filepath.Abs(source)
			if err := st.TrustSource(context.Background(), abs); err != nil {
				t.Fatal(err)
			}
		}
	}

	reg := driver.NewRegistry()
	if err := reg.Register(intdriver.NewExecDriver()); err != nil {
		t.Fatalf("register exec driver: %v", err)
	}

	uiFS := fstest.MapFS{
		"index.html":    {Data: []byte("<!doctype html><html><body>SPA SHELL</body></html>")},
		"assets/app.js": {Data: []byte("console.log('urumi');")},
	}

	cfg := Config{
		Addr:     "127.0.0.1:0",
		Store:    st,
		Drivers:  reg,
		PackDirs: packDirs,
		StateDir: filepath.Join(tmp, "sessions"),
		UIFS:     uiFS,
	}
	if configure != nil {
		configure(&cfg)
	}
	srv, err := New(cfg)
	if err != nil {
		t.Fatalf("new server: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	baseURL, err := srv.Start(ctx)
	if err != nil {
		cancel()
		t.Fatalf("start server: %v", err)
	}
	t.Cleanup(func() {
		cancel()
		_ = srv.Wait()
	})
	return srv, baseURL, cancel
}

func TestLoopbackValidation(t *testing.T) {
	tmp := t.TempDir()
	st, err := store.Open(filepath.Join(tmp, "urumi.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	for _, bad := range []string{"0.0.0.0:8080", ":8080", "192.168.1.50:8080", "[::]:8080"} {
		if _, err := New(Config{Addr: bad, Store: st}); err == nil {
			t.Fatalf("expected non-loopback address %q to be rejected", bad)
		}
	}
}

func TestServerAuthOriginSPAAndVersion(t *testing.T) {
	repoPacks, err := filepath.Abs(filepath.Join("..", "..", "packs"))
	if err != nil {
		t.Fatalf("resolve packs dir: %v", err)
	}
	srv, baseURL, _ := newTestServer(t, []string{repoPacks})

	// 1. Health check works without auth.
	resp, err := http.Get(baseURL + "/api/health")
	if err != nil {
		t.Fatalf("health request: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on health, got %d", resp.StatusCode)
	}

	// 2. Missing auth returns 401.
	resp, err = http.Get(baseURL + "/api/version")
	if err != nil {
		t.Fatalf("unauth version request: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 on missing auth, got %d", resp.StatusCode)
	}

	// 3. Evil Origin rejected with 403 even with valid Bearer token.
	req, _ := http.NewRequest(http.MethodGet, baseURL+"/api/version", nil)
	req.Header.Set("Authorization", "Bearer "+srv.Token())
	req.Header.Set("Origin", "https://evil.example")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("evil origin request: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for evil Origin, got %d", resp.StatusCode)
	}

	// 4. SPA serves without cookies or auth, while unknown /api/ paths return 401 unauthenticated (404 authenticated).
	resp, err = http.Get(baseURL + "/")
	if err != nil {
		t.Fatalf("spa root request: %v", err)
	}
	bodyBytes := new(bytes.Buffer)
	_, _ = bodyBytes.ReadFrom(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(bodyBytes.String(), "SPA SHELL") {
		t.Fatalf("expected SPA shell 200, got %d (%q)", resp.StatusCode, bodyBytes.String())
	}
	if len(resp.Cookies()) != 0 {
		t.Fatalf("expected zero Set-Cookie headers on /, got %+v", resp.Cookies())
	}

	// SPA deep route fallback returns index.html.
	resp, err = http.Get(baseURL + "/workbench/sess-123")
	if err != nil {
		t.Fatalf("spa fallback request: %v", err)
	}
	bodyBytes.Reset()
	_, _ = bodyBytes.ReadFrom(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(bodyBytes.String(), "SPA SHELL") {
		t.Fatalf("expected SPA fallback index.html, got %d (%q)", resp.StatusCode, bodyBytes.String())
	}

	// Unknown /api/ path returns 401 unauthenticated, 404 authenticated.
	resp, err = http.Get(baseURL + "/api/does-not-exist")
	if err != nil {
		t.Fatalf("unauth unknown api request: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauth unknown /api/ path, got %d", resp.StatusCode)
	}
	req, _ = http.NewRequest(http.MethodGet, baseURL+"/api/does-not-exist", nil)
	req.Header.Set("Authorization", "Bearer "+srv.Token())
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("auth unknown api request: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for auth unknown /api/ path, got %d", resp.StatusCode)
	}

	// AuthURL uses URL fragment (#token=...), never /auth?token=...
	authURLParsed, err := url.Parse(srv.AuthURL())
	if err != nil {
		t.Fatalf("parse AuthURL: %v", err)
	}
	authFrag, _ := url.ParseQuery(authURLParsed.Fragment)
	if authURLParsed.Path != "/" || authFrag.Get("token") != srv.Token() {
		t.Fatalf("unexpected AuthURL %q", srv.AuthURL())
	}

	// Cookie auth is rejected everywhere (no cookie fallback).
	req, _ = http.NewRequest(http.MethodGet, baseURL+"/api/version", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: srv.Token()})
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("cookie-only version request: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 on cookie-only GET /api/version, got %d", resp.StatusCode)
	}

	req, _ = http.NewRequest(http.MethodPost, baseURL+"/api/sessions", strings.NewReader(`{}`))
	req.Header.Set("Origin", baseURL)
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: srv.Token()})
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("cookie post request: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 on cookie-only POST /api/sessions, got %d", resp.StatusCode)
	}

	// Single-use boot code exchange works once and fails on replay or invalid input.
	bootURL, err := srv.MintAutoOpenURL()
	if err != nil {
		t.Fatalf("MintAutoOpenURL: %v", err)
	}
	bootParsed, err := url.Parse(bootURL)
	if err != nil {
		t.Fatalf("parse bootURL: %v", err)
	}
	bootFrag, _ := url.ParseQuery(bootParsed.Fragment)
	bootCode := bootFrag.Get("boot")
	if bootCode == "" {
		t.Fatalf("expected #boot= code in %q", bootURL)
	}
	exchangeReq, _ := http.NewRequest(http.MethodPost, baseURL+"/api/auth/exchange", strings.NewReader(`{"code":"`+bootCode+`"}`))
	exchangeReq.Header.Set("Content-Type", "application/json")
	exchangeReq.Header.Set("Origin", baseURL)
	resp, err = http.DefaultClient.Do(exchangeReq)
	if err != nil {
		t.Fatalf("auth exchange: %v", err)
	}
	var exchOut struct {
		Token string `json:"token"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&exchOut)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || exchOut.Token != srv.Token() || len(resp.Cookies()) != 0 {
		t.Fatalf("unexpected exchange response: status=%d out=%+v cookies=%+v", resp.StatusCode, exchOut, resp.Cookies())
	}

	replayReq, _ := http.NewRequest(http.MethodPost, baseURL+"/api/auth/exchange", strings.NewReader(`{"code":"`+bootCode+`"}`))
	replayReq.Header.Set("Content-Type", "application/json")
	replayReq.Header.Set("Origin", baseURL)
	resp, err = http.DefaultClient.Do(replayReq)
	if err != nil {
		t.Fatalf("auth exchange replay: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 replaying boot code, got %d", resp.StatusCode)
	}

	badReq, _ := http.NewRequest(http.MethodPost, baseURL+"/api/auth/exchange", strings.NewReader(`{"code":"wrong"}`))
	badReq.Header.Set("Content-Type", "application/json")
	resp, err = http.DefaultClient.Do(badReq)
	if err != nil {
		t.Fatalf("bad boot exchange: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 on wrong boot code, got %d", resp.StatusCode)
	}

	// /api/version with Bearer returns build metadata and exec driver.
	req, _ = http.NewRequest(http.MethodGet, baseURL+"/api/version", nil)
	req.Header.Set("Authorization", "Bearer "+srv.Token())
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("version request: %v", err)
	}
	var verPayload struct {
		PluginProtocol string                  `json:"pluginProtocol"`
		Drivers        []driver.DriverMetadata `json:"drivers"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&verPayload)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || verPayload.PluginProtocol != "driver.v0" || len(verPayload.Drivers) == 0 {
		t.Fatalf("unexpected version payload: status=%d %+v", resp.StatusCode, verPayload)
	}

	// /api/packs discovers smoke-local.
	req, _ = http.NewRequest(http.MethodGet, baseURL+"/api/packs", nil)
	req.Header.Set("Authorization", "Bearer "+srv.Token())
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("packs request: %v", err)
	}
	var packsPayload struct {
		Packs []packSummary `json:"packs"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&packsPayload)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || len(packsPayload.Packs) == 0 {
		t.Fatalf("expected smoke-local pack in /api/packs, got status=%d packs=%+v", resp.StatusCode, packsPayload)
	}
}

func TestSessionLifecycleAnswersAndSSE(t *testing.T) {
	smokeDir, err := filepath.Abs(filepath.Join("..", "..", "packs", "smoke-local"))
	if err != nil {
		t.Fatalf("resolve smoke-local: %v", err)
	}
	if _, err := os.Stat(filepath.Join(smokeDir, "urumi.yaml")); err != nil {
		t.Fatalf("smoke-local not found: %v", err)
	}

	srv, baseURL, _ := newTestServer(t, []string{filepath.Dir(smokeDir)})

	doAuthJSON := func(method, url string, body any) (int, []byte) {
		var rdr *bytes.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rdr = bytes.NewReader(b)
		} else {
			rdr = bytes.NewReader(nil)
		}
		req, _ := http.NewRequest(method, url, rdr)
		req.Header.Set("Authorization", "Bearer "+srv.Token())
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, url, err)
		}
		defer resp.Body.Close()
		var buf bytes.Buffer
		_, _ = buf.ReadFrom(resp.Body)
		return resp.StatusCode, buf.Bytes()
	}

	// Create session with exec profile in strict mode.
	status, raw := doAuthJSON(http.MethodPost, baseURL+"/api/sessions", map[string]any{
		"packId":  "smoke-local",
		"profile": "exec",
		"mode":    "strict",
	})
	if status != http.StatusCreated {
		t.Fatalf("expected 201 create session, got %d: %s", status, string(raw))
	}

	var detail struct {
		Session store.SessionRecord `json:"session"`
	}
	if err := json.Unmarshal(raw, &detail); err != nil {
		t.Fatalf("decode session detail: %v", err)
	}
	sid := detail.Session.ID
	if detail.Session.State != "active" {
		t.Fatalf("expected active state, got %q", detail.Session.State)
	}

	// Connect SSE stream and confirm initial state + timer events arrive.
	sseCtx, cancelSSE := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelSSE()
	sseReq, _ := http.NewRequestWithContext(sseCtx, http.MethodGet, baseURL+"/api/sessions/"+sid+"/events", nil)
	sseReq.Header.Set("Authorization", "Bearer "+srv.Token())
	sseResp, err := http.DefaultClient.Do(sseReq)
	if err != nil {
		t.Fatalf("connect sse: %v", err)
	}
	defer sseResp.Body.Close()
	if sseResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on sse, got %d", sseResp.StatusCode)
	}

	eventsCh := make(chan string, 16)
	go func() {
		scanner := bufio.NewScanner(sseResp.Body)
		for scanner.Scan() {
			line := scanner.Text()
			if strings.HasPrefix(line, "event: ") {
				eventsCh <- strings.TrimPrefix(line, "event: ")
			}
		}
	}()

	gotInitialState := false
	gotTimer := false
	deadline := time.After(3 * time.Second)
	for !gotInitialState || !gotTimer {
		select {
		case ev := <-eventsCh:
			if ev == "state" {
				gotInitialState = true
			}
			if ev == "timer" {
				gotTimer = true
			}
		case <-deadline:
			t.Fatalf("timed out waiting for initial SSE state/timer events (state=%v timer=%v)", gotInitialState, gotTimer)
		}
	}

	// Save an answer.
	status, raw = doAuthJSON(http.MethodPut, baseURL+"/api/sessions/"+sid+"/answers/q01-create-artifact", map[string]any{
		"flagged": true,
		"notes":   "created answer file",
		"steps":   []bool{true, false},
	})
	if status != http.StatusOK {
		t.Fatalf("expected 200 upsert answer, got %d: %s", status, string(raw))
	}

	// Verify GET /api/sessions/{id} includes saved answer.
	status, raw = doAuthJSON(http.MethodGet, baseURL+"/api/sessions/"+sid, nil)
	if status != http.StatusOK || !strings.Contains(string(raw), "created answer file") {
		t.Fatalf("expected session detail with saved answer, got %d: %s", status, string(raw))
	}

	// Pause and resume.
	status, raw = doAuthJSON(http.MethodPost, baseURL+"/api/sessions/"+sid+"/pause", nil)
	if status != http.StatusOK || !strings.Contains(string(raw), `"state":"paused"`) {
		t.Fatalf("expected 200 paused, got %d: %s", status, string(raw))
	}

	status, raw = doAuthJSON(http.MethodPost, baseURL+"/api/sessions/"+sid+"/resume", nil)
	if status != http.StatusOK || !strings.Contains(string(raw), `"state":"active"`) {
		t.Fatalf("expected 200 active after resume, got %d: %s", status, string(raw))
	}

	// Submit session -> runs teardown hooks and marks completed.
	status, raw = doAuthJSON(http.MethodPost, baseURL+"/api/sessions/"+sid+"/submit", nil)
	if status != http.StatusOK || !strings.Contains(string(raw), `"state":"completed"`) {
		t.Fatalf("expected 200 completed after submit, got %d: %s", status, string(raw))
	}
}

func TestPackPreflightAndInstall(t *testing.T) {
	smokeDir, err := filepath.Abs(filepath.Join("..", "..", "packs", "smoke-local"))
	if err != nil {
		t.Fatalf("resolve smoke-local: %v", err)
	}
	srv, baseURL, _ := newTestServer(t, nil)

	doJSON := func(method, path string, body any) (int, []byte) {
		var rdr *bytes.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rdr = bytes.NewReader(b)
		} else {
			rdr = bytes.NewReader(nil)
		}
		req, _ := http.NewRequest(method, baseURL+path, rdr)
		req.Header.Set("Authorization", "Bearer "+srv.Token())
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		defer resp.Body.Close()
		var buf bytes.Buffer
		_, _ = buf.ReadFrom(resp.Body)
		return resp.StatusCode, buf.Bytes()
	}

	// Install smoke-local via local directory source.
	status, raw := doJSON(http.MethodPost, "/api/packs/install", map[string]string{"source": smokeDir})
	if status != http.StatusCreated {
		t.Fatalf("expected 201 installing local pack, got %d: %s", status, string(raw))
	}
	var installed packSummary
	if err := json.Unmarshal(raw, &installed); err != nil {
		t.Fatalf("decode installed pack: %v", err)
	}
	if installed.ID != "smoke-local" || installed.DomainWeights["fundamentals"] != 100 {
		t.Fatalf("unexpected installed pack summary: %+v", installed)
	}

	// Preflight exec profile succeeds cleanly.
	status, raw = doJSON(http.MethodGet, "/api/packs/smoke-local/scenarios/smoke-local/preflight?profile=exec", nil)
	if status != http.StatusOK {
		t.Fatalf("expected 200 on exec preflight, got %d: %s", status, string(raw))
	}
	var pf struct {
		Ready   bool                     `json:"ready"`
		Profile string                   `json:"profile"`
		Checks  []driver.PreflightResult `json:"checks"`
	}
	_ = json.Unmarshal(raw, &pf)
	if !pf.Ready || pf.Profile != "exec" || len(pf.Checks) == 0 {
		t.Fatalf("expected ready preflight for exec, got %+v", pf)
	}

	// Preflight docker profile reports blocked cleanly when docker driver is not registered on test server.
	status, raw = doJSON(http.MethodGet, "/api/packs/smoke-local/scenarios/smoke-local/preflight?profile=docker", nil)
	if status != http.StatusOK {
		t.Fatalf("expected 200 on unregistered driver preflight, got %d: %s", status, string(raw))
	}
	var blocked struct {
		Ready  bool                     `json:"ready"`
		Checks []driver.PreflightResult `json:"checks"`
	}
	_ = json.Unmarshal(raw, &blocked)
	if blocked.Ready || len(blocked.Checks) == 0 || blocked.Checks[len(blocked.Checks)-1].FixHint == "" {
		t.Fatalf("expected blocked preflight with fixHint, got %+v", blocked)
	}
}

func TestAsyncProvisionStepsAndCancel(t *testing.T) {
	smokeDir, err := filepath.Abs(filepath.Join("..", "..", "packs", "smoke-local"))
	if err != nil {
		t.Fatalf("resolve smoke-local: %v", err)
	}
	srv, baseURL, _ := newTestServer(t, []string{filepath.Dir(smokeDir)})

	doJSON := func(method, endpoint string, body any) (int, []byte) {
		var rdr *bytes.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rdr = bytes.NewReader(b)
		} else {
			rdr = bytes.NewReader(nil)
		}
		req, _ := http.NewRequest(method, baseURL+endpoint, rdr)
		req.Header.Set("Authorization", "Bearer "+srv.Token())
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, endpoint, err)
		}
		defer resp.Body.Close()
		var buf bytes.Buffer
		_, _ = buf.ReadFrom(resp.Body)
		return resp.StatusCode, buf.Bytes()
	}

	status, raw := doJSON(http.MethodPost, "/api/sessions", map[string]any{
		"packId":  "smoke-local",
		"profile": "exec",
		"mode":    "practice",
		"async":   true,
	})
	if status != http.StatusAccepted {
		t.Fatalf("expected 202 accepted on async session create, got %d: %s", status, string(raw))
	}
	var detail struct {
		Session store.SessionRecord `json:"session"`
	}
	_ = json.Unmarshal(raw, &detail)
	sid := detail.Session.ID

	sseCtx, cancelSSE := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancelSSE()
	sseReq, _ := http.NewRequestWithContext(sseCtx, http.MethodGet, baseURL+"/api/sessions/"+sid+"/events", nil)
	sseReq.Header.Set("Authorization", "Bearer "+srv.Token())
	sseResp, err := http.DefaultClient.Do(sseReq)
	if err != nil {
		t.Fatalf("connect sse: %v", err)
	}
	defer sseResp.Body.Close()

	type sseMsg struct {
		ev   string
		data string
	}
	ch := make(chan sseMsg, 64)
	go func() {
		scanner := bufio.NewScanner(sseResp.Body)
		var curEv string
		for scanner.Scan() {
			line := scanner.Text()
			if strings.HasPrefix(line, "event: ") {
				curEv = strings.TrimPrefix(line, "event: ")
			} else if strings.HasPrefix(line, "data: ") {
				ch <- sseMsg{ev: curEv, data: strings.TrimPrefix(line, "data: ")}
			}
		}
	}()

	gotStep := false
	gotLog := false
	gotActive := false
	deadline := time.After(5 * time.Second)
	for !(gotStep && gotLog && gotActive) {
		select {
		case m := <-ch:
			if m.ev == "step" && strings.Contains(m.data, `"provision"`) {
				gotStep = true
			}
			if m.ev == "log" {
				gotLog = true
			}
			if m.ev == "state" && strings.Contains(m.data, `"active"`) {
				gotActive = true
			}
		case <-deadline:
			t.Fatalf("timed out waiting for async SSE build events (step=%v log=%v active=%v)", gotStep, gotLog, gotActive)
		}
	}

	// Cancel cleans up the active/provisioned session cleanly.
	status, raw = doJSON(http.MethodPost, "/api/sessions/"+sid+"/cancel", nil)
	if status != http.StatusOK || !strings.Contains(string(raw), `"state":"completed"`) {
		t.Fatalf("expected 200 completed after cancel, got %d: %s", status, string(raw))
	}
}

func TestSubmitSessionPersistsScrubbedReport(t *testing.T) {
	packRoot := t.TempDir()
	packDir := filepath.Join(packRoot, "scrub-pack")
	if err := os.MkdirAll(filepath.Join(packDir, "prompts"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(packDir, "infra"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(packDir, "prompts", "q01.md"), []byte("Secret test"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(packDir, "INFRA.md"), []byte("Local workstation"), 0o644); err != nil {
		t.Fatal(err)
	}
	upScript := "#!/bin/sh\necho '{\"outputs\":{\"workdir\":\"/tmp\"},\"targets\":[{\"id\":\"host\",\"label\":\"Host\",\"host\":\"127.0.0.1\"}]}'\n"
	downScript := "#!/bin/sh\nexit 0\n"
	if err := os.WriteFile(filepath.Join(packDir, "infra", "up.sh"), []byte(upScript), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(packDir, "infra", "down.sh"), []byte(downScript), 0o755); err != nil {
		t.Fatal(err)
	}
	secretVal := "vault-root-top-secret-42"
	t.Setenv("URUMI_SUBMIT_TEST_SECRET", secretVal)

	scenarioYAML := `apiVersion: urumi.dev/v1beta1
kind: Scenario
metadata:
  id: scrub-pack
  title: Scrub Test Pack
  version: 0.1.0
  difficulty: beginner
  authors:
    - name: Urumi
  license: MIT
  summary: Submit report persistence and scrubbing test
settings:
  duration: 10m
  passingScore: 70
  modes:
    strict:
      enabled: true
    practice:
      enabled: true
      allowHints: true
      allowLiveCheck: true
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
grading:
  envFrom:
    - type: host_env
      names: ["URUMI_SUBMIT_TEST_SECRET"]
      as: "LAB_SECRET"
      secret: true
questions:
  - id: q01
    type: lab
    domain: core
    title: Check secret scrubbing on submit
    weight: 100
    target: host
    promptFile: prompts/q01.md
    grading:
      checks:
        - id: chk-secret
          description: Echo secret in diagnostic output
          weight: 100
          probe: command
          where: host
          cmd: 'printf "token=%s" "$LAB_SECRET"'
          assert:
            exit_code: 0
            stdout:
              eq: "token=vault-root-top-secret-42"
`
	if err := os.WriteFile(filepath.Join(packDir, "urumi.yaml"), []byte(scenarioYAML), 0o644); err != nil {
		t.Fatal(err)
	}

	srv, baseURL, _ := newTestServer(t, []string{packRoot})

	post := func(path string, body any) (int, []byte) {
		var rdr *bytes.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rdr = bytes.NewReader(b)
		} else {
			rdr = bytes.NewReader(nil)
		}
		req, _ := http.NewRequest(http.MethodPost, baseURL+path, rdr)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+srv.Token())
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("POST %s: %v", path, err)
		}
		defer res.Body.Close()
		var buf bytes.Buffer
		_, _ = buf.ReadFrom(res.Body)
		return res.StatusCode, buf.Bytes()
	}

	status, raw := post("/api/sessions", map[string]any{
		"packId":  "scrub-pack",
		"profile": "exec",
		"mode":    "strict",
	})
	if status != http.StatusCreated {
		t.Fatalf("create session status=%d body=%s", status, string(raw))
	}
	var created struct {
		Session store.SessionRecord `json:"session"`
	}
	_ = json.Unmarshal(raw, &created)
	sid := created.Session.ID

	status, raw = post("/api/sessions/"+sid+"/submit", map[string]any{})
	if status != http.StatusOK {
		t.Fatalf("submit session status=%d body=%s", status, string(raw))
	}

	repRec, err := srv.store.GetReport(context.Background(), sid)
	if err != nil {
		t.Fatalf("expected persisted report after submit, got err=%v", err)
	}
	if !repRec.Passed || repRec.Score != 100 {
		t.Fatalf("expected passed=true score=100, got passed=%v score=%.1f", repRec.Passed, repRec.Score)
	}
	if strings.Contains(repRec.ReportJSON, secretVal) {
		t.Fatalf("persisted ReportJSON leaked unredacted secret %q: %s", secretVal, repRec.ReportJSON)
	}
	if !strings.Contains(repRec.ReportJSON, "[REDACTED]") {
		t.Fatalf("expected [REDACTED] in persisted ReportJSON: %s", repRec.ReportJSON)
	}
}

func TestPracticeLiveCheckEndpoint(t *testing.T) {
	packRoot := t.TempDir()
	packDir := filepath.Join(packRoot, "practice-check-pack")
	workDir := filepath.Join(packRoot, "work")
	if err := os.MkdirAll(filepath.Join(packDir, "prompts"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(packDir, "infra"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(packDir, "prompts", "q01.md"), []byte("Create marker"), 0o644)
	_ = os.WriteFile(filepath.Join(packDir, "INFRA.md"), []byte("Host"), 0o644)

	upScript := "#!/bin/sh\necho '{\"outputs\":{\"workdir\":\"" + workDir + "\"},\"targets\":[{\"id\":\"host\",\"label\":\"Host\",\"host\":\"127.0.0.1\"}]}'\n"
	_ = os.WriteFile(filepath.Join(packDir, "infra", "up.sh"), []byte(upScript), 0o755)
	_ = os.WriteFile(filepath.Join(packDir, "infra", "down.sh"), []byte("#!/bin/sh\nexit 0\n"), 0o755)

	secretVal := "practice-live-secret-9876"
	t.Setenv("URUMI_PRACTICE_CHECK_SECRET", secretVal)

	scenarioYAML := `apiVersion: urumi.dev/v1beta1
kind: Scenario
metadata:
  id: practice-check-pack
  title: Practice Check Pack
  version: 0.1.0
  difficulty: beginner
  authors:
    - name: Urumi
  license: MIT
  summary: Live practice check endpoint test
settings:
  duration: 10m
  passingScore: 70
  modes:
    strict:
      enabled: true
    practice:
      enabled: true
      allowHints: true
      allowLiveCheck: true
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
      outputs: ["workdir"]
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
grading:
  envFrom:
    - type: host_env
      names: ["URUMI_PRACTICE_CHECK_SECRET"]
      as: "CHECK_SECRET"
      secret: true
questions:
  - id: q01
    type: lab
    domain: core
    title: Marker task
    weight: 100
    target: host
    promptFile: prompts/q01.md
    grading:
      checks:
        - id: chk-marker
          description: Verify marker file with secret
          weight: 100
          probe: command
          where: host
          cmd: 'cat "` + workDir + `/marker.txt" 2>/dev/null || echo "missing:$CHECK_SECRET"'
          assert:
            exit_code: 0
            stdout:
              eq: "solved-ok"
`
	if err := os.WriteFile(filepath.Join(packDir, "urumi.yaml"), []byte(scenarioYAML), 0o644); err != nil {
		t.Fatal(err)
	}

	srv, baseURL, _ := newTestServer(t, []string{packRoot})
	post := func(path string, body any) (int, []byte) {
		var rdr *bytes.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rdr = bytes.NewReader(b)
		} else {
			rdr = bytes.NewReader(nil)
		}
		req, _ := http.NewRequest(http.MethodPost, baseURL+path, rdr)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+srv.Token())
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("POST %s: %v", path, err)
		}
		defer res.Body.Close()
		var buf bytes.Buffer
		_, _ = buf.ReadFrom(res.Body)
		return res.StatusCode, buf.Bytes()
	}

	// 1. Strict mode forbids live checks (403).
	status, raw := post("/api/sessions", map[string]any{
		"packId":  "practice-check-pack",
		"profile": "exec",
		"mode":    "strict",
	})
	if status != http.StatusCreated {
		t.Fatalf("create scenario session: %d %s", status, string(raw))
	}
	var strictSess struct {
		Session store.SessionRecord `json:"session"`
	}
	_ = json.Unmarshal(raw, &strictSess)

	status, _ = post("/api/sessions/"+strictSess.Session.ID+"/questions/q01/check", nil)
	if status != http.StatusForbidden {
		t.Fatalf("expected 403 in strict mode, got %d", status)
	}
	_, _ = post("/api/sessions/"+strictSess.Session.ID+"/cancel", nil)

	// 2. Practice mode fails before solve and scrubs secrets, then passes after solve.
	status, raw = post("/api/sessions", map[string]any{
		"packId":  "practice-check-pack",
		"profile": "exec",
		"mode":    "practice",
	})
	if status != http.StatusCreated {
		t.Fatalf("create practice session: %d %s", status, string(raw))
	}
	var pracSess struct {
		Session store.SessionRecord `json:"session"`
	}
	_ = json.Unmarshal(raw, &pracSess)
	sid := pracSess.Session.ID
	defer func() { _, _ = post("/api/sessions/"+sid+"/cancel", nil) }()

	status, raw = post("/api/sessions/"+sid+"/questions/q01/check", nil)
	if status != http.StatusOK {
		t.Fatalf("expected 200 on practice check, got %d: %s", status, string(raw))
	}
	if strings.Contains(string(raw), secretVal) {
		t.Fatalf("live check response leaked secret: %s", string(raw))
	}
	if !strings.Contains(string(raw), "[REDACTED]") || !strings.Contains(string(raw), `"passed":false`) {
		t.Fatalf("expected scrubbed failed result before solve, got %s", string(raw))
	}

	// Solve the marker file and re-run live check.
	if err := os.WriteFile(filepath.Join(workDir, "marker.txt"), []byte("solved-ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	status, raw = post("/api/sessions/"+sid+"/questions/q01/check", nil)
	if status != http.StatusOK || !strings.Contains(string(raw), `"passed":true`) {
		t.Fatalf("expected passing practice check after solve, got %d: %s", status, string(raw))
	}
}

func TestGetSessionReportEndpoint(t *testing.T) {
	smokeDir, err := filepath.Abs(filepath.Join("..", "..", "packs"))
	if err != nil {
		t.Fatalf("resolve packs dir: %v", err)
	}
	srv, baseURL, _ := newTestServer(t, []string{smokeDir})

	doReq := func(method, path string, body any) (int, []byte) {
		var rdr *bytes.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rdr = bytes.NewReader(b)
		} else {
			rdr = bytes.NewReader(nil)
		}
		req, _ := http.NewRequest(method, baseURL+path, rdr)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+srv.Token())
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		defer res.Body.Close()
		var buf bytes.Buffer
		_, _ = buf.ReadFrom(res.Body)
		return res.StatusCode, buf.Bytes()
	}

	status, raw := doReq(http.MethodPost, "/api/sessions", map[string]any{
		"packId":  "smoke-local",
		"profile": "exec",
		"mode":    "strict",
	})
	if status != http.StatusCreated {
		t.Fatalf("create session failed: %d %s", status, string(raw))
	}
	var created struct {
		Session store.SessionRecord `json:"session"`
	}
	_ = json.Unmarshal(raw, &created)
	sid := created.Session.ID

	// Report does not exist before submit.
	status, _ = doReq(http.MethodGet, "/api/sessions/"+sid+"/report", nil)
	if status != http.StatusNotFound {
		t.Fatalf("expected 404 before submit, got %d", status)
	}

	// Answer MCQ q02 correctly before submitting.
	status, raw = doReq(http.MethodPut, "/api/sessions/"+sid+"/answers/q02-concept-mcq", map[string]any{
		"selected":         []string{"b"},
		"timeSpentSeconds": 42,
	})
	if status != http.StatusOK {
		t.Fatalf("upsert answer failed: %d %s", status, string(raw))
	}

	status, raw = doReq(http.MethodPost, "/api/sessions/"+sid+"/submit", map[string]any{})
	if status != http.StatusOK {
		t.Fatalf("submit failed: %d %s", status, string(raw))
	}

	// Report endpoint returns report.v1 JSON.
	status, raw = doReq(http.MethodGet, "/api/sessions/"+sid+"/report", nil)
	if status != http.StatusOK {
		t.Fatalf("expected 200 on report endpoint, got %d: %s", status, string(raw))
	}
	if !strings.Contains(string(raw), `"schemaVersion":"report.v1"`) || !strings.Contains(string(raw), `"domains"`) {
		t.Fatalf("unexpected report payload: %s", string(raw))
	}

	// Sessions list attaches summary report.
	status, raw = doReq(http.MethodGet, "/api/sessions", nil)
	if status != http.StatusOK {
		t.Fatalf("list sessions failed: %d %s", status, string(raw))
	}
	if !strings.Contains(string(raw), `"schemaVersion":"report.v1"`) || !strings.Contains(string(raw), `"percentage":`) {
		t.Fatalf("expected summary report in sessions list: %s", string(raw))
	}

	// Report exports (.pdf, .json, .md) return proper headers and payloads.
	for _, tc := range []struct {
		suffix      string
		contentType string
		contains    string
	}{
		{"report.pdf", "application/pdf", "%PDF-"},
		{"report.json", "application/json", `"schemaVersion": "report.v1"`},
		{"report.md", "text/markdown", "# Urumi Score Report"},
	} {
		req, _ := http.NewRequest(http.MethodGet, baseURL+"/api/sessions/"+sid+"/"+tc.suffix, nil)
		req.Header.Set("Authorization", "Bearer "+srv.Token())
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("GET %s: %v", tc.suffix, err)
		}
		var buf bytes.Buffer
		_, _ = buf.ReadFrom(res.Body)
		res.Body.Close()
		if res.StatusCode != http.StatusOK {
			t.Fatalf("%s status=%d body=%s", tc.suffix, res.StatusCode, buf.String())
		}
		if !strings.Contains(res.Header.Get("Content-Type"), tc.contentType) {
			t.Fatalf("%s content-type=%q want contains %q", tc.suffix, res.Header.Get("Content-Type"), tc.contentType)
		}
		if !strings.Contains(buf.String(), tc.contains) {
			t.Fatalf("%s body missing %q", tc.suffix, tc.contains)
		}
	}
}

func TestServerCatalogSyncInstallAndMinAppVersion(t *testing.T) {
	tmp := t.TempDir()
	st, err := store.Open(filepath.Join(tmp, "urumi.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	reg := driver.NewRegistry()
	_ = reg.Register(intdriver.NewExecDriver())

	compatPack := filepath.Join(tmp, "compat-pack")
	incompatPack := filepath.Join(tmp, "incompat-pack")

	srv, err := New(Config{
		Addr:       "127.0.0.1:0",
		Store:      st,
		Drivers:    reg,
		PackDirs:   []string{incompatPack},
		StateDir:   filepath.Join(tmp, "sessions"),
		AppVersion: "0.4.0",
		UIFS: fstest.MapFS{
			"index.html": {Data: []byte("<!doctype html><html></html>")},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	baseURL, err := srv.Start(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range []struct {
		dir, id, minVer string
	}{
		{compatPack, "compat-pack", "0.4.0"},
		{incompatPack, "incompat-pack", "99.0.0"},
	} {
		_ = os.MkdirAll(filepath.Join(item.dir, "prompts"), 0o755)
		_ = os.WriteFile(filepath.Join(item.dir, "prompts", "q01.md"), []byte("Hi"), 0o644)
		_ = os.WriteFile(filepath.Join(item.dir, "INFRA.md"), []byte("Host"), 0o644)
		yml := `apiVersion: urumi.dev/v1beta1
kind: Scenario
metadata:
  id: ` + item.id + `
  title: "` + item.id + `"
  version: "1.0.0"
  minAppVersion: "` + item.minVer + `"
  difficulty: foundational
  authors: [{ name: Urumi }]
  license: MIT
settings:
  duration: 10m
  passingScore: 70
  modes: { practice: { enabled: true } }
domains: [{ id: core, title: Core }]
infrastructure:
  defaultProfile: exec
  profiles:
    exec:
      driver: exec
      topologyFile: ./INFRA.md
      targets:
        - id: host
          label: Host
          default: true
          transport: { type: local-pty, shell: ["/bin/sh"] }
          capabilities: { terminal: true }
questions:
  - id: q01
    type: single_choice
    domain: core
    title: Q1
    weight: 100
    promptFile: prompts/q01.md
    options: [{ id: a, text: A }, { id: b, text: B }]
    answer: { correct: ["a"] }
`
		_ = os.WriteFile(filepath.Join(item.dir, "urumi.yaml"), []byte(yml), 0o644)
	}

	catFile := filepath.Join(tmp, "catalog.json")
	_ = os.WriteFile(catFile, []byte(`{
  "apiVersion": "urumi.dev/v1beta1",
  "kind": "Catalog",
  "metadata": { "name": "Test Catalog" },
  "packs": [
    { "id": "compat-pack", "title": "compat-pack", "version": "1.0.0", "minAppVersion": "0.4.0", "source": "`+compatPack+`" },
    { "id": "incompat-pack", "title": "incompat-pack", "version": "1.0.0", "minAppVersion": "99.0.0", "source": "`+incompatPack+`" }
  ]
}`), 0o644)

	doReq := func(method, path string, body any) (int, []byte) {
		var rdr *bytes.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rdr = bytes.NewReader(b)
		} else {
			rdr = bytes.NewReader(nil)
		}
		req, _ := http.NewRequest(method, baseURL+path, rdr)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+srv.Token())
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var buf bytes.Buffer
		_, _ = buf.ReadFrom(res.Body)
		return res.StatusCode, buf.Bytes()
	}

	// Subscribe catalog
	status, raw := doReq(http.MethodPost, "/api/catalogs", map[string]string{"url": catFile})
	if status != http.StatusCreated {
		t.Fatalf("subscribe catalog status=%d body=%s", status, string(raw))
	}

	// Install compatible pack by catalog ID
	status, raw = doReq(http.MethodPost, "/api/packs/install", map[string]string{"source": "compat-pack"})
	if status != http.StatusCreated || !strings.Contains(string(raw), `"id":"compat-pack"`) {
		t.Fatalf("install compat-pack status=%d body=%s", status, string(raw))
	}

	// Installing incompatible pack returns 422
	status, raw = doReq(http.MethodPost, "/api/packs/install", map[string]string{"source": "incompat-pack"})
	if status != http.StatusUnprocessableEntity || !strings.Contains(string(raw), "99.0.0") {
		t.Fatalf("expected 422 on incompat install, got status=%d body=%s", status, string(raw))
	}

	// Launching incompatible pack via registered packId returns 422
	status, _ = doReq(http.MethodPost, "/api/sessions", map[string]any{"packId": "incompat-pack", "mode": "practice"})
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 on incompat launch, got status=%d", status)
	}

	// Remove installed pack
	status, _ = doReq(http.MethodDelete, "/api/packs/compat-pack", nil)
	if status != http.StatusOK {
		t.Fatalf("expected 200 deleting pack, got %d", status)
	}
}

func TestSessionTopologyPreservesTargetOrderDefaultAndTerminalFlag(t *testing.T) {
	tmp := t.TempDir()
	packDir := filepath.Join(tmp, "ordered-targets-pack")
	_ = os.MkdirAll(filepath.Join(packDir, "prompts"), 0o755)
	_ = os.MkdirAll(filepath.Join(packDir, "infra"), 0o755)
	_ = os.WriteFile(filepath.Join(packDir, "prompts", "q01.md"), []byte("Check target."), 0o644)
	_ = os.WriteFile(filepath.Join(packDir, "INFRA.md"), []byte("Brief"), 0o644)
	_ = os.WriteFile(filepath.Join(packDir, "infra", "up.sh"), []byte("#!/bin/sh\nexit 0\n"), 0o755)
	_ = os.WriteFile(filepath.Join(packDir, "infra", "down.sh"), []byte("#!/bin/sh\nexit 0\n"), 0o755)

	yml := `apiVersion: urumi.dev/v1beta1
kind: Scenario
metadata:
  id: ordered-targets-pack
  title: "Ordered Targets Pack"
  version: "1.0.0"
settings:
  duration: 10m
  passingScore: 70
  modes: { practice: { enabled: true } }
domains: [{ id: core, title: Core }]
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
        - id: a-gopherstack
          label: "Gopherstack Dashboard"
          transport:
            type: http-proxy
            port: 8000
          capabilities:
            webTab: true
        - id: z-workstation
          label: "Workstation"
          default: true
          transport:
            type: local-pty
            shell: ["/bin/sh"]
          capabilities:
            terminal: true
            editor:
              enabled: true
              rootPath: /tmp
questions:
  - id: q01
    type: single_choice
    domain: core
    title: Q1
    weight: 100
    promptFile: prompts/q01.md
    options: [{ id: a, text: A }, { id: b, text: B }]
    answer: { correct: ["a"] }
`
	_ = os.WriteFile(filepath.Join(packDir, "urumi.yaml"), []byte(yml), 0o644)

	srv, baseURL, _ := newTestServer(t, []string{tmp})
	body, _ := json.Marshal(map[string]any{
		"packId":  "ordered-targets-pack",
		"profile": "exec",
		"mode":    "practice",
	})
	req, _ := http.NewRequest(http.MethodPost, baseURL+"/api/sessions", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+srv.Token())
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201, got %d", resp.StatusCode)
	}

	var parsed struct {
		Session struct {
			ID string `json:"id"`
		} `json:"session"`
		Topology struct {
			Targets []struct {
				ID           string `json:"id"`
				Default      bool   `json:"default"`
				Capabilities struct {
					Terminal *bool `json:"terminal"`
					WebTab   bool  `json:"webTab"`
				} `json:"capabilities"`
			} `json:"targets"`
		} `json:"topology"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	t.Cleanup(func() {
		subReq, _ := http.NewRequest(http.MethodPost, baseURL+"/api/sessions/"+parsed.Session.ID+"/submit", nil)
		subReq.Header.Set("Authorization", "Bearer "+srv.Token())
		if r, err := http.DefaultClient.Do(subReq); err == nil {
			r.Body.Close()
		}
	})

	if len(parsed.Topology.Targets) != 2 {
		t.Fatalf("expected 2 targets, got %d", len(parsed.Topology.Targets))
	}
	// Declaration order preserved: a-gopherstack first, z-workstation second.
	if parsed.Topology.Targets[0].ID != "a-gopherstack" || parsed.Topology.Targets[1].ID != "z-workstation" {
		t.Fatalf("unexpected target order: %+v", parsed.Topology.Targets)
	}
	if parsed.Topology.Targets[0].Capabilities.Terminal == nil || *parsed.Topology.Targets[0].Capabilities.Terminal {
		t.Fatalf("expected explicit terminal=false on proxy target, got %v", parsed.Topology.Targets[0].Capabilities.Terminal)
	}
	if !parsed.Topology.Targets[1].Default || parsed.Topology.Targets[1].Capabilities.Terminal == nil || !*parsed.Topology.Targets[1].Capabilities.Terminal {
		t.Fatalf("expected z-workstation default=true and terminal=true, got %+v", parsed.Topology.Targets[1])
	}

	// Legacy map-based topology_json unmarshaling compatibility.
	var legacy sessionTopology
	if err := json.Unmarshal([]byte(`{"targets":{"b":{"id":"b","label":"B"},"a":{"id":"a","label":"A"}}}`), &legacy); err != nil {
		t.Fatalf("unmarshal legacy topology: %v", err)
	}
	if len(legacy.Targets) != 2 || legacy.Targets[0].ID != "a" || legacy.Targets[1].ID != "b" {
		t.Fatalf("unexpected legacy unmarshal result: %+v", legacy.Targets)
	}
}

func TestHandleSPAReturns404ForMissingAssets(t *testing.T) {
	srv, baseURL, _ := newTestServer(t, nil)

	tests := []struct {
		path       string
		wantStatus int
		wantSubstr string
	}{
		{path: "/assets/app.js", wantStatus: http.StatusOK, wantSubstr: "console.log('urumi')"},
		{path: "/dashboard/_app/immutable/entry/start.js", wantStatus: http.StatusNotFound},
		{path: "/assets/missing.css", wantStatus: http.StatusNotFound},
		{path: "/missing.wasm", wantStatus: http.StatusNotFound},
		{path: "/sessions/some-route", wantStatus: http.StatusOK, wantSubstr: "SPA SHELL"},
	}

	for _, tc := range tests {
		req, _ := http.NewRequest(http.MethodGet, baseURL+tc.path, nil)
		req.Header.Set("Authorization", "Bearer "+srv.Token())
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("GET %s: %v", tc.path, err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != tc.wantStatus {
			t.Fatalf("GET %s: expected status %d, got %d (%q)", tc.path, tc.wantStatus, resp.StatusCode, string(body))
		}
		if tc.wantSubstr != "" && !strings.Contains(string(body), tc.wantSubstr) {
			t.Fatalf("GET %s: expected body containing %q, got %q", tc.path, tc.wantSubstr, string(body))
		}
	}
}

func copyPackDirForServerTest(t *testing.T, src, dst string) {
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

func TestFinalizeAndCancelAfterRestartWithoutLiveSession(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	packRoot := filepath.Join(tmp, "packs")
	packDir := filepath.Join(packRoot, "smoke-local")
	copyPackDirForServerTest(t, filepath.Join("..", "..", "packs", "smoke-local"), packDir)

	hookMarker := filepath.Join(tmp, "server-stop-hooks.log")
	if err := os.WriteFile(filepath.Join(packDir, "hooks", "pre-stop.sh"), []byte("#!/usr/bin/env sh\nprintf 'pre:%s\\n' \"$URUMI_SESSION_ID\" >> \""+hookMarker+"\"\n"), 0o755); err != nil {
		t.Fatalf("write pre-stop hook: %v", err)
	}
	if err := os.WriteFile(filepath.Join(packDir, "hooks", "post-stop.sh"), []byte("#!/usr/bin/env sh\nprintf 'post:%s\\n' \"$URUMI_SESSION_ID\" >> \""+hookMarker+"\"\n"), 0o755); err != nil {
		t.Fatalf("write post-stop hook: %v", err)
	}
	scenarioPath := filepath.Join(packDir, "urumi.yaml")
	rawScenario, err := os.ReadFile(scenarioPath)
	if err != nil {
		t.Fatalf("read urumi.yaml: %v", err)
	}
	patchedScenario := strings.Replace(
		string(rawScenario),
		"        post_start:\n          - name: \"Seed smoke workspace and secret\"\n            run: \"./hooks/post-start.sh\"\n            where: host\n            timeout: \"15s\"\n",
		"        post_start:\n          - name: \"Seed smoke workspace and secret\"\n            run: \"./hooks/post-start.sh\"\n            where: host\n            timeout: \"15s\"\n        pre_stop:\n          - name: \"Pre stop marker\"\n            run: \"./hooks/pre-stop.sh\"\n            where: host\n            timeout: \"15s\"\n        post_stop:\n          - name: \"Post stop marker\"\n            run: \"./hooks/post-stop.sh\"\n            where: host\n            timeout: \"15s\"\n",
		1,
	)
	patchedScenario = strings.Replace(
		patchedScenario,
		"            timeout: \"30s\"\n",
		"            timeout: \"30s\"\n        pre_stop:\n          - name: \"Pre stop marker\"\n            run: \"./hooks/pre-stop.sh\"\n            where: host\n            timeout: \"15s\"\n        post_stop:\n          - name: \"Post stop marker\"\n            run: \"./hooks/post-stop.sh\"\n            where: host\n            timeout: \"15s\"\n",
		1,
	)
	if n := strings.Count(patchedScenario, "Pre stop marker"); n != 2 {
		t.Fatalf("patched %d of smoke-local's 2 profiles; update this test's patches to match urumi.yaml", n)
	}
	if err := os.WriteFile(scenarioPath, []byte(patchedScenario), 0o644); err != nil {
		t.Fatalf("patch urumi.yaml: %v", err)
	}

	st, err := store.Open(filepath.Join(tmp, "urumi.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	stateDir := filepath.Join(tmp, "sessions")
	startSrv := func(extra ...driver.Driver) (*Server, string, context.CancelFunc) {
		reg := driver.NewRegistry()
		_ = reg.Register(intdriver.NewExecDriver())
		for _, d := range extra {
			_ = reg.Register(d)
		}
		srv, err := New(Config{
			Addr:     "127.0.0.1:0",
			Store:    st,
			Drivers:  reg,
			PackDirs: []string{packRoot},
			StateDir: stateDir,
			UIFS:     fstest.MapFS{"index.html": {Data: []byte("<html></html>")}},
		})
		if err != nil {
			t.Fatalf("New server: %v", err)
		}
		sctx, scancel := context.WithCancel(context.Background())
		baseURL, err := srv.Start(sctx)
		if err != nil {
			scancel()
			t.Fatalf("srv.Start: %v", err)
		}
		return srv, baseURL, scancel
	}

	// Provision two sessions via srv1 (before restart).
	srv1, baseURL1, cancel1 := startSrv()
	createSession := func() string {
		req, _ := http.NewRequest(http.MethodPost, baseURL1+"/api/sessions", strings.NewReader(`{"packId":"smoke-local","profile":"exec","mode":"strict","trustSource":true}`))
		req.Header.Set("Authorization", "Bearer "+srv1.Token())
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("create session: %v", err)
		}
		defer resp.Body.Close()
		var out struct {
			Session struct {
				ID string `json:"id"`
			} `json:"session"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatalf("decode session create: %v", err)
		}
		return out.Session.ID
	}

	sidSubmit := createSession()
	sidCancel := createSession()
	sidFail := createSession()
	cancel1()
	_ = srv1.Wait()

	// Verify session workspaces still exist after server 1 stops via cancel1/Wait.
	wdSubmit := engine.SessionWorkspaceDir(filepath.Join(stateDir, sidSubmit))
	wdCancel := engine.SessionWorkspaceDir(filepath.Join(stateDir, sidCancel))
	wdFail := engine.SessionWorkspaceDir(filepath.Join(stateDir, sidFail))
	if _, err := os.Stat(wdSubmit); err != nil {
		t.Fatalf("expected workdir %s still present after srv1 exit: %v", wdSubmit, err)
	}

	// Insert a stored docker-compose session (no liveSession) to verify compose restart teardown too.
	composeStub := &stubComposeRestartDriver{}
	sidCompose := "sid-compose-restart"
	if err := st.CreateSession(ctx, &store.SessionRecord{
		ID:           sidCompose,
		PackID:       "smoke-local",
		PackVersion:  "1.0.0",
		PackDir:      packDir,
		Profile:      "docker",
		Driver:       "docker-compose",
		Mode:         "strict",
		State:        string(engine.StateActive),
		TopologyJSON: `{"targets":[{"id":"workstation","host":"workstation"}],"outputs":{"workdir":"` + filepath.ToSlash(filepath.Join(tmp, "compose-ws")) + `"}}`,
	}); err != nil {
		t.Fatalf("CreateSession compose: %v", err)
	}

	// Start srv2 (fresh in-memory s.sessions map + fresh ExecDriver & docker-compose stub instances).
	srv2, _, cancel2 := startSrv(composeStub)
	t.Cleanup(func() {
		cancel2()
		_ = srv2.Wait()
	})

	// Submit sidSubmit without ls in srv2 -> must grade, run stop hooks, tear down, and mark completed.
	rec, err := srv2.finalizeSession(ctx, sidSubmit, false)
	if err != nil {
		t.Fatalf("finalizeSession after restart: %v", err)
	}
	if rec.State != string(engine.StateCompleted) {
		t.Fatalf("expected completed after restart submit, got %s (err=%q)", rec.State, rec.ErrorMessage)
	}
	if _, err := st.GetReport(ctx, sidSubmit); err != nil {
		t.Fatalf("expected report persisted after restart submit: %v", err)
	}
	if _, err := os.Stat(wdSubmit); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected %s torn down on restart submit, stat err=%v", wdSubmit, err)
	}
	hookBytes, _ := os.ReadFile(hookMarker)
	if !strings.Contains(string(hookBytes), "pre:"+sidSubmit) || !strings.Contains(string(hookBytes), "post:"+sidSubmit) {
		t.Fatalf("expected pre_stop and post_stop hooks on restart submit, got %q", string(hookBytes))
	}

	// Cancel sidCancel without ls in srv2 -> must also tear down via stop hooks + down.sh.
	recCancel, err := srv2.cancelSession(ctx, sidCancel)
	if err != nil {
		t.Fatalf("cancelSession after restart: %v", err)
	}
	if recCancel.State != string(engine.StateCompleted) {
		t.Fatalf("expected completed after restart cancel, got %s", recCancel.State)
	}
	if _, err := os.Stat(wdCancel); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected %s torn down on restart cancel, stat err=%v", wdCancel, err)
	}

	// Broken down.sh during post-restart submit leaves session orphaned (never completed).
	if err := os.WriteFile(filepath.Join(packDir, "infra", "down.sh"), []byte("#!/usr/bin/env sh\nexit 1\n"), 0o755); err != nil {
		t.Fatalf("break down.sh: %v", err)
	}
	recFail, err := srv2.finalizeSession(ctx, sidFail, false)
	if err != nil {
		t.Fatalf("finalizeSession on failing down should return updated orphaned record: %v", err)
	}
	if recFail.State != string(engine.StateOrphaned) {
		t.Fatalf("expected orphaned after post-restart teardown failure, got %s", recFail.State)
	}
	if _, err := os.Stat(wdFail); err != nil {
		t.Fatalf("expected %s left intact after down failure: %v", wdFail, err)
	}
	if _, err := os.Stat(engine.SessionHomeDir(filepath.Join(stateDir, sidFail))); err != nil {
		t.Fatalf("expected session home left intact after down failure: %v", err)
	}

	// Submit docker-compose session without ls in srv2 -> grades, runs stop hooks, tears down, completes.
	recCompose, err := srv2.finalizeSession(ctx, sidCompose, false)
	if err != nil {
		t.Fatalf("finalizeSession docker-compose after restart: %v", err)
	}
	if recCompose.State != string(engine.StateCompleted) {
		t.Fatalf("expected completed for docker-compose after restart submit, got %s (err=%q)", recCompose.State, recCompose.ErrorMessage)
	}
	if composeStub.teardownID != sidCompose {
		t.Fatalf("expected docker-compose Teardown called for %s, got %q", sidCompose, composeStub.teardownID)
	}
	hookBytes2, _ := os.ReadFile(hookMarker)
	if !strings.Contains(string(hookBytes2), "pre:"+sidCompose) || !strings.Contains(string(hookBytes2), "post:"+sidCompose) {
		t.Fatalf("expected pre_stop and post_stop hooks for %s, got %q", sidCompose, string(hookBytes2))
	}
}

type stubComposeRestartDriver struct {
	teardownID string
}

func (d *stubComposeRestartDriver) Metadata(context.Context) (driver.DriverMetadata, error) {
	return driver.DriverMetadata{Name: "docker-compose", Version: "1.0.0", Builtin: true}, nil
}

func (d *stubComposeRestartDriver) Preflight(context.Context, driver.DriverConfig) ([]driver.PreflightResult, error) {
	return nil, nil
}

func (d *stubComposeRestartDriver) Provision(context.Context, driver.SessionContext, driver.DriverConfig, driver.LogSink) (*driver.ProvisionResult, error) {
	return &driver.ProvisionResult{}, nil
}

func (d *stubComposeRestartDriver) Status(context.Context, driver.SessionContext) (*driver.EnvironmentStatus, error) {
	return &driver.EnvironmentStatus{Ready: true, Phase: "ready"}, nil
}

func (d *stubComposeRestartDriver) Targets(context.Context, driver.SessionContext) ([]driver.TargetEndpoint, error) {
	return nil, nil
}

func (d *stubComposeRestartDriver) Exec(context.Context, driver.TargetEndpoint, driver.ExecRequest) (*driver.ExecResult, error) {
	return &driver.ExecResult{}, nil
}

func (d *stubComposeRestartDriver) OpenPTY(context.Context, driver.TargetEndpoint, driver.PTYOptions) (driver.PTYSession, error) {
	return nil, errors.New("not implemented")
}

func (d *stubComposeRestartDriver) FileSystem(context.Context, driver.TargetEndpoint) (driver.TargetFS, error) {
	return nil, errors.New("not implemented")
}

func (d *stubComposeRestartDriver) Teardown(_ context.Context, session driver.SessionContext, _ driver.LogSink) error {
	d.teardownID = session.SessionID
	return nil
}

func (d *stubComposeRestartDriver) DiscoverOrphans(context.Context) ([]driver.OrphanResource, error) {
	return nil, nil
}

func TestAbandonActiveSessionsPreservesKeptAlive(t *testing.T) {
	ctx := context.Background()
	smokeDir := filepath.Join("..", "..", "packs")
	srv, baseURL, _ := newTestServer(t, []string{smokeDir})

	createPractice := func() string {
		req, _ := http.NewRequest(http.MethodPost, baseURL+"/api/sessions", strings.NewReader(`{"packId":"smoke-local","profile":"exec","mode":"practice"}`))
		req.Header.Set("Authorization", "Bearer "+srv.Token())
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("create practice session: %v", err)
		}
		defer resp.Body.Close()
		var out struct {
			Session struct {
				ID string `json:"id"`
			} `json:"session"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatalf("decode session create: %v", err)
		}
		return out.Session.ID
	}

	sidActive := createPractice()
	sidKept := createPractice()

	// Submit sidKept with keepAlive=true -> becomes kept and lab remains alive.
	if _, err := srv.finalizeSession(ctx, sidKept, true); err != nil {
		t.Fatalf("finalize keepAlive: %v", err)
	}

	if got := srv.ActiveSessionCount(ctx); got != 1 {
		t.Fatalf("expected ActiveSessionCount=1 (excluding keepAlive), got %d", got)
	}

	results := srv.AbandonActiveSessions(ctx, nil)
	if len(results) != 1 || results[0].SessionID != sidActive || results[0].State != engine.StateAbandoned {
		t.Fatalf("unexpected AbandonActiveSessions results: %+v", results)
	}

	recActive, err := srv.store.GetSession(ctx, sidActive)
	if err != nil || recActive.State != string(engine.StateAbandoned) || recActive.FinishedAt == nil {
		t.Fatalf("expected %s abandoned with FinishedAt, got %+v err=%v", sidActive, recActive, err)
	}
	wdActive := engine.SessionWorkspaceDir(filepath.Join(srv.stateDir, sidActive))
	if _, err := os.Stat(wdActive); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected active lab torn down on abandon, stat err=%v", err)
	}
	if _, err := os.Stat(engine.SessionHomeDir(filepath.Join(srv.stateDir, sidActive))); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected active session home removed on abandon, stat err=%v", err)
	}

	// Kept-alive practice lab must still exist on disk and stay kept.
	wdKept := engine.SessionWorkspaceDir(filepath.Join(srv.stateDir, sidKept))
	if _, err := os.Stat(wdKept); err != nil {
		t.Fatalf("expected kept-alive lab preserved, stat err=%v", err)
	}
	if _, err := os.Stat(engine.SessionHomeDir(filepath.Join(srv.stateDir, sidKept))); err != nil {
		t.Fatalf("expected kept-alive session home preserved, stat err=%v", err)
	}
	recKept, err := srv.store.GetSession(ctx, sidKept)
	if err != nil || recKept.State != string(engine.StateKept) || recKept.FinishedAt == nil {
		t.Fatalf("expected %s to stay kept with FinishedAt, got %+v err=%v", sidKept, recKept, err)
	}

	// After a restart the server has no live session, but Stop lab must still tear the lab down.
	srv.mu.Lock()
	delete(srv.sessions, sidKept)
	srv.mu.Unlock()
	status, body := apiCall(t, srv.Token(), http.MethodPost, baseURL+"/api/sessions/"+sidKept+"/cancel", "{}")
	if status != http.StatusOK {
		t.Fatalf("stop kept lab: status %d body %s", status, body)
	}
	recStopped, err := srv.store.GetSession(ctx, sidKept)
	if err != nil || recStopped.State != string(engine.StateCompleted) {
		t.Fatalf("expected stopped lab to be completed, got %+v err=%v", recStopped, err)
	}
	if !recStopped.FinishedAt.Equal(*recKept.FinishedAt) {
		t.Fatalf("stopping the lab changed FinishedAt from %v to %v", recKept.FinishedAt, recStopped.FinishedAt)
	}
	if _, err := os.Stat(wdKept); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected stopped lab removed, stat err=%v", err)
	}
}

func TestMainServerHostValidationAndSecurityHeaders(t *testing.T) {
	srv, baseURL, _ := newTestServer(t, nil)

	assertHeaders := func(what, host string, h http.Header) {
		t.Helper()
		if got := h.Get("X-Content-Type-Options"); got != "nosniff" {
			t.Errorf("%s X-Content-Type-Options = %q, want nosniff", what, got)
		}
		if got := h.Get("Referrer-Policy"); got != "no-referrer" {
			t.Errorf("%s Referrer-Policy = %q, want no-referrer", what, got)
		}
		csp := h.Get("Content-Security-Policy")
		want := []string{"default-src 'none'", "frame-ancestors 'none'"}
		if host != "" {
			// The page may run only its own scripts, and talk only to its own server and web tabs.
			want = append(want, "script-src 'self' 'wasm-unsafe-eval';", "connect-src 'self' data: ws://"+host+";",
				"frame-src http://127.0.0.1:*;", "base-uri 'none'", "form-action 'none'")
		}
		for _, w := range want {
			if !strings.Contains(csp, w) {
				t.Errorf("%s Content-Security-Policy = %q, want it to include %q", what, csp, w)
			}
		}
		if strings.Contains(csp, "'unsafe-eval'") || strings.Contains(csp, "script-src 'self' 'unsafe-inline'") {
			t.Errorf("%s Content-Security-Policy = %q lets scripts run that aren't the page's own", what, csp)
		}
	}
	mainHost := strings.TrimPrefix(baseURL, "http://")

	for _, path := range []string{"/api/health", "/", "/api/version"} {
		resp, err := http.Get(baseURL + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		resp.Body.Close()
		assertHeaders("GET "+path, mainHost, resp.Header)
	}

	// localhost:<port> is permitted.
	req, _ := http.NewRequest(http.MethodGet, baseURL+"/api/health", nil)
	req.Host = fmt.Sprintf("localhost:%d", srv.Port())
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("localhost Host request: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for localhost Host, got %d", resp.StatusCode)
	}
	assertHeaders("localhost health", req.Host, resp.Header)

	// Disallowed Host headers must be rejected with 403 even on /api/health, and still include headers.
	for _, badHost := range []string{
		fmt.Sprintf("evil.example:%d", srv.Port()),
		fmt.Sprintf("host.docker.internal:%d", srv.Port()),
		fmt.Sprintf("127.0.0.1.evil.com:%d", srv.Port()),
		fmt.Sprintf("localhost.:%d", srv.Port()),
		fmt.Sprintf("127.0.0.1:%d", srv.Port()+1),
		"127.0.0.1",
	} {
		badReq, _ := http.NewRequest(http.MethodGet, baseURL+"/api/health", nil)
		badReq.Host = badHost
		badResp, err := http.DefaultClient.Do(badReq)
		if err != nil {
			t.Fatalf("bad Host %q request: %v", badHost, err)
		}
		badResp.Body.Close()
		if badResp.StatusCode != http.StatusForbidden {
			t.Fatalf("expected 403 for Host %q, got %d", badHost, badResp.StatusCode)
		}
		assertHeaders("bad Host "+badHost, "", badResp.Header)
		if strings.Contains(badResp.Header.Get("Content-Security-Policy"), badHost) {
			t.Errorf("bad Host %q is echoed in the policy", badHost)
		}
	}
}

type fakeSanitizeDriver struct {
	teardownErr error
}

func (f *fakeSanitizeDriver) Metadata(context.Context) (driver.DriverMetadata, error) {
	return driver.DriverMetadata{Name: "fake-tf", Version: "1.0.0", Builtin: true}, nil
}

func (f *fakeSanitizeDriver) Preflight(context.Context, driver.DriverConfig) ([]driver.PreflightResult, error) {
	return nil, nil
}

func (f *fakeSanitizeDriver) Provision(_ context.Context, _ driver.SessionContext, cfg driver.DriverConfig, _ driver.LogSink) (*driver.ProvisionResult, error) {
	t := cfg.Targets[0]
	return &driver.ProvisionResult{
		Targets: map[string]driver.TargetEndpoint{
			t.ID: {
				ID:        t.ID,
				Label:     t.Label,
				Default:   true,
				Host:      "10.0.0.5",
				Transport: t.Transport,
				Metadata: map[string]any{
					"sshPrivateKey": "-----BEGIN RSA PRIVATE KEY-----\nSECRET_KEY_BODY\n-----END RSA PRIVATE KEY-----",
					"sshPassword":   "super-secret-pass",
					"sshKeyPath":    "/tmp/secret-key.pem",
					"kubeconfig":    "/tmp/secret-kubeconfig",
					"instanceId":    "i-abc123",
				},
			},
		},
		Outputs: map[string]any{
			"public_ip":          "10.0.0.5",
			"db_pass":            "db-secret-value",
			"custom_secret_flag": "hidden-by-sensitive-list",
			"urumi_targets":      map[string]any{"vm": map[string]any{"host": "10.0.0.5"}},
			"pem_blob":           "-----BEGIN PRIVATE KEY-----\nINLINE_PEM_SECRET\n-----END PRIVATE KEY-----",
		},
		SensitiveOutputs: []string{"custom_secret_flag"},
	}, nil
}

func (f *fakeSanitizeDriver) Status(context.Context, driver.SessionContext) (*driver.EnvironmentStatus, error) {
	return &driver.EnvironmentStatus{Ready: true, Phase: "ready"}, nil
}

func (f *fakeSanitizeDriver) Targets(context.Context, driver.SessionContext) ([]driver.TargetEndpoint, error) {
	return nil, nil
}

func (f *fakeSanitizeDriver) Exec(context.Context, driver.TargetEndpoint, driver.ExecRequest) (*driver.ExecResult, error) {
	return &driver.ExecResult{}, nil
}

func (f *fakeSanitizeDriver) OpenPTY(context.Context, driver.TargetEndpoint, driver.PTYOptions) (driver.PTYSession, error) {
	return nil, errors.New("unsupported")
}

func (f *fakeSanitizeDriver) FileSystem(context.Context, driver.TargetEndpoint) (driver.TargetFS, error) {
	return nil, errors.New("unsupported")
}

func (f *fakeSanitizeDriver) Teardown(context.Context, driver.SessionContext, driver.LogSink) error {
	return f.teardownErr
}

func (f *fakeSanitizeDriver) DiscoverOrphans(context.Context) ([]driver.OrphanResource, error) {
	return nil, nil
}

func TestSessionTopologySanitizationAndTeardownCleanup(t *testing.T) {
	tmp := t.TempDir()
	st, err := store.Open(filepath.Join(tmp, "urumi.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	fakeDrv := &fakeSanitizeDriver{}
	reg := driver.NewRegistry()
	if err := reg.Register(fakeDrv); err != nil {
		t.Fatal(err)
	}

	packDir := filepath.Join(tmp, "tf-pack")
	_ = os.MkdirAll(filepath.Join(packDir, "prompts"), 0o755)
	_ = os.WriteFile(filepath.Join(packDir, "prompts", "q1.md"), []byte("Host: ${{ .outputs.public_ip }}"), 0o644)
	_ = os.WriteFile(filepath.Join(packDir, "INFRA.md"), []byte("IP: ${{ .outputs.public_ip }}"), 0o644)
	_ = os.WriteFile(filepath.Join(packDir, "urumi.yaml"), []byte(`apiVersion: urumi.dev/v1beta1
kind: Scenario
metadata:
  id: sanitize-pack
  title: Sanitize Pack
  version: "1.0.0"
settings:
  duration: 10m
  passingScore: 100
  modes: { practice: { enabled: true } }
domains: [{ id: d, title: D }]
infrastructure:
  defaultProfile: fake
  profiles:
    fake:
      driver: fake-tf
      outputs: ["public_ip"]
      topologyFile: ./INFRA.md
      targets:
        - id: vm
          label: VM
          default: true
          transport: { type: ssh, host: 10.0.0.5, user: ubuntu }
          capabilities: { terminal: true }
questions:
  - id: q1
    type: single_choice
    domain: d
    title: Q1
    weight: 100
    promptFile: prompts/q1.md
    options: [{ id: a, text: A }]
    answer: { correct: ["a"] }
`), 0o644)

	srv, err := New(Config{
		Addr:     "127.0.0.1:0",
		Store:    st,
		Drivers:  reg,
		PackDirs: []string{packDir},
		StateDir: filepath.Join(tmp, "sessions"),
		UIFS:     fstest.MapFS{"index.html": {Data: []byte("<html></html>")}},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	baseURL, err := srv.Start(ctx)
	if err != nil {
		t.Fatal(err)
	}

	assertNoSecrets := func(where string, raw []byte) {
		t.Helper()
		s := string(raw)
		for _, forbidden := range []string{
			"topologyJson",
			"sshPrivateKey",
			"sshPassword",
			"sshKeyPath",
			"kubeconfig",
			"hookVars",
			"sessionEnv",
			"cleanEnv",
			"urumi_targets",
			"custom_secret_flag",
			"db_pass",
			"pem_blob",
			"SECRET_KEY_BODY",
			"super-secret-pass",
			"db-secret-value",
			"hidden-by-sensitive-list",
			"INLINE_PEM_SECRET",
			"-----BEGIN",
		} {
			if strings.Contains(s, forbidden) {
				t.Errorf("%s leaked %q in response:\n%s", where, forbidden, s)
			}
		}
	}

	// 1. Create session and inspect POST response, GET /api/sessions, and GET /api/sessions/{id}.
	status, rawCreate := apiCall(t, srv.Token(), http.MethodPost, baseURL+"/api/sessions", `{"packId":"sanitize-pack","mode":"practice","trustSource":true}`)
	if status != http.StatusCreated {
		t.Fatalf("create session = %d %s", status, rawCreate)
	}
	assertNoSecrets("POST /api/sessions", rawCreate)
	if !strings.Contains(string(rawCreate), `"instanceId":"i-abc123"`) || !strings.Contains(string(rawCreate), `"public_ip":"10.0.0.5"`) {
		t.Fatalf("expected non-secret metadata and outputs preserved, got:\n%s", rawCreate)
	}

	var created struct {
		Session struct {
			ID string `json:"id"`
		} `json:"session"`
	}
	_ = json.Unmarshal(rawCreate, &created)
	sid1 := created.Session.ID

	status, rawList := apiCall(t, srv.Token(), http.MethodGet, baseURL+"/api/sessions", "")
	if status != http.StatusOK {
		t.Fatalf("list sessions = %d %s", status, rawList)
	}
	assertNoSecrets("GET /api/sessions", rawList)

	status, rawGet := apiCall(t, srv.Token(), http.MethodGet, baseURL+"/api/sessions/"+sid1, "")
	if status != http.StatusOK {
		t.Fatalf("get session = %d %s", status, rawGet)
	}
	assertNoSecrets("GET /api/sessions/{id}", rawGet)

	// DB must still hold full topology until teardown succeeds.
	rec1, err := st.GetSession(ctx, sid1)
	if err != nil || !strings.Contains(rec1.TopologyJSON, "SECRET_KEY_BODY") {
		t.Fatalf("expected full topology stored while session active, got %+v err=%v", rec1, err)
	}

	// 2. Successful teardown clears topology_json in SQLite.
	status, rawCancel := apiCall(t, srv.Token(), http.MethodPost, baseURL+"/api/sessions/"+sid1+"/cancel", "{}")
	if status != http.StatusOK {
		t.Fatalf("cancel session = %d %s", status, rawCancel)
	}
	rec1After, err := st.GetSession(ctx, sid1)
	if err != nil || rec1After.TopologyJSON != "{}" {
		t.Fatalf("expected topologyJson cleared to '{}' after teardown, got %q err=%v", rec1After.TopologyJSON, err)
	}

	// 3. Failed teardown keeps topology_json in SQLite so cleanup can retry.
	fakeDrv.teardownErr = errors.New("destroy failed")
	status, rawCreate2 := apiCall(t, srv.Token(), http.MethodPost, baseURL+"/api/sessions", `{"packId":"sanitize-pack","mode":"practice","trustSource":true}`)
	if status != http.StatusCreated {
		t.Fatalf("create session 2 = %d %s", status, rawCreate2)
	}
	var created2 struct {
		Session struct {
			ID string `json:"id"`
		} `json:"session"`
	}
	_ = json.Unmarshal(rawCreate2, &created2)
	sid2 := created2.Session.ID

	status, rawCancel2 := apiCall(t, srv.Token(), http.MethodPost, baseURL+"/api/sessions/"+sid2+"/cancel", "{}")
	if status != http.StatusOK {
		t.Fatalf("cancel session 2 = %d %s", status, rawCancel2)
	}
	rec2After, err := st.GetSession(ctx, sid2)
	if err != nil || rec2After.State != string(engine.StateOrphaned) || !strings.Contains(rec2After.TopologyJSON, "SECRET_KEY_BODY") {
		t.Fatalf("expected orphaned session to retain topologyJson for retry, got state=%q topo=%q err=%v", rec2After.State, rec2After.TopologyJSON, err)
	}
}

func TestRejectsPackDirAndIgnoresTerminalShellWorkdir(t *testing.T) {
	smokeDir, err := filepath.Abs(filepath.Join("..", "..", "packs", "smoke-local"))
	if err != nil {
		t.Fatalf("resolve smoke-local: %v", err)
	}
	srv, baseURL, _ := newTestServer(t, []string{filepath.Dir(smokeDir)})

	// 1. POST /api/sessions with only packDir (no packId) is rejected with 400.
	status, raw := apiCall(t, srv.Token(), http.MethodPost, baseURL+"/api/sessions", fmt.Sprintf(`{"packDir":%q,"mode":"practice"}`, smokeDir))
	if status != http.StatusBadRequest {
		t.Fatalf("expected 400 when packDir sent without packId, got %d %s", status, raw)
	}

	// 2. Create a valid session via packId and confirm terminal ignores shell/workdir overrides.
	status, raw = apiCall(t, srv.Token(), http.MethodPost, baseURL+"/api/sessions", `{"packId":"smoke-local","profile":"exec","mode":"practice"}`)
	if status != http.StatusCreated {
		t.Fatalf("create smoke session = %d %s", status, raw)
	}
	var detail struct {
		Session struct {
			ID string `json:"id"`
		} `json:"session"`
	}
	_ = json.Unmarshal(raw, &detail)
	sid := detail.Session.ID
	t.Cleanup(func() {
		_, _ = apiCall(t, srv.Token(), http.MethodPost, baseURL+"/api/sessions/"+sid+"/submit", "{}")
	})

	termBody, _ := json.Marshal(map[string]any{
		"termId":  "override-check",
		"shell":   []string{"/bin/sh", "-c", "echo HACKED_SHELL_OVERRIDE; sleep 1"},
		"workdir": "/",
	})
	status, termRaw := apiCall(t, srv.Token(), http.MethodPost, baseURL+"/api/sessions/"+sid+"/targets/workstation/terminals", string(termBody))
	if status != http.StatusCreated {
		t.Fatalf("create terminal = %d %s", status, termRaw)
	}
	var termOut struct {
		WSPath string `json:"wsPath"`
	}
	_ = json.Unmarshal(termRaw, &termOut)

	wsURL := "ws" + strings.TrimPrefix(baseURL, "http") + termOut.WSPath
	dialCtx, dialCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer dialCancel()
	conn, _, err := websocket.Dial(dialCtx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer " + srv.Token()}},
	})
	if err != nil {
		t.Fatalf("dial pty ws: %v", err)
	}
	defer conn.CloseNow()

	if err := conn.Write(dialCtx, websocket.MessageBinary, []byte("printf 'PTY_PWD=%s\\n__SHELL_''OK__\\n' \"$(cd -P . && pwd)\"\n")); err != nil {
		t.Fatalf("write pwd: %v", err)
	}
	var outBuf strings.Builder
	for !strings.Contains(outBuf.String(), "__SHELL_OK__") {
		_, chunk, err := conn.Read(dialCtx)
		if err != nil {
			t.Fatalf("read pty ws: %v (buf=%q)", err, outBuf.String())
		}
		outBuf.Write(chunk)
	}
	got := outBuf.String()
	if strings.Contains(got, "HACKED_SHELL_OVERRIDE") {
		t.Fatalf("terminal executed injected shell override: %q", got)
	}
	expectedWS := engine.SessionWorkspaceDir(filepath.Join(srv.stateDir, sid))
	if resolved, err := filepath.EvalSymlinks(expectedWS); err == nil {
		expectedWS = resolved
	}
	if !strings.Contains(got, expectedWS) {
		t.Fatalf("expected terminal pwd inside session workspace %q, got %q", expectedWS, got)
	}
}
