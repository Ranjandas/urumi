package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Ranjandas/urumi/internal/engine"
	"github.com/coder/websocket"
)

func createActiveSmokeSession(t *testing.T, baseURL, token string) string {
	t.Helper()
	return createSmokeSessionInMode(t, baseURL, token, "practice")
}

func createSmokeSessionInMode(t *testing.T, baseURL, token, mode string) string {
	t.Helper()
	body, _ := json.Marshal(map[string]any{
		"packId":  "smoke-local",
		"profile": "exec",
		"mode":    mode,
	})
	req, _ := http.NewRequest(http.MethodPost, baseURL+"/api/sessions", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("create smoke session: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		var buf bytes.Buffer
		_, _ = buf.ReadFrom(resp.Body)
		t.Fatalf("expected 201 creating session, got %d: %s", resp.StatusCode, buf.String())
	}
	var payload struct {
		Session struct {
			ID string `json:"id"`
		} `json:"session"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		t.Fatalf("decode create session response: %v", err)
	}
	return payload.Session.ID
}

func TestPTYWebSocketMultiplexingResizeAndScrollbackReplay(t *testing.T) {
	smokeDir, err := filepath.Abs(filepath.Join("..", "..", "packs", "smoke-local"))
	if err != nil {
		t.Fatalf("resolve smoke-local: %v", err)
	}
	srv, baseURL, _ := newTestServer(t, []string{filepath.Dir(smokeDir)})
	sid := createActiveSmokeSession(t, baseURL, srv.Token())

	// Ensure session cleans up on exit.
	t.Cleanup(func() {
		req, _ := http.NewRequest(http.MethodPost, baseURL+"/api/sessions/"+sid+"/submit", nil)
		req.Header.Set("Authorization", "Bearer "+srv.Token())
		resp, err := http.DefaultClient.Do(req)
		if err == nil {
			resp.Body.Close()
		}
	})

	// 1. Create a named terminal via REST API.
	createReqBody, _ := json.Marshal(map[string]any{
		"termId": "main",
		"rows":   24,
		"cols":   80,
	})
	req, _ := http.NewRequest(http.MethodPost, baseURL+"/api/sessions/"+sid+"/targets/workstation/terminals", bytes.NewReader(createReqBody))
	req.Header.Set("Authorization", "Bearer "+srv.Token())
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("create terminal: %v", err)
	}
	var termResp struct {
		TermID   string `json:"termId"`
		TargetID string `json:"targetId"`
		WSPath   string `json:"wsPath"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&termResp)
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated || termResp.TermID != "main" {
		t.Fatalf("unexpected terminal response: status=%d payload=%+v", resp.StatusCode, termResp)
	}

	wsURL := "ws" + strings.TrimPrefix(baseURL, "http") + termResp.WSPath

	// 2. Reject WebSocket connection with disallowed Origin (403).
	evilHeaders := http.Header{
		"Authorization": {"Bearer " + srv.Token()},
		"Origin":        {"https://evil.example"},
	}
	dialCtx, dialCancel := context.WithTimeout(context.Background(), 3*time.Second)
	_, evilResp, evilErr := websocket.Dial(dialCtx, wsURL, &websocket.DialOptions{HTTPHeader: evilHeaders})
	dialCancel()
	if evilErr == nil {
		t.Fatalf("expected evil Origin websocket dial to fail")
	}
	if evilResp == nil || evilResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for evil Origin websocket, got resp=%+v err=%v", evilResp, evilErr)
	}

	// 3. Connect authenticated WebSocket, write command, verify output + resize frame.
	headers := http.Header{
		"Authorization": {"Bearer " + srv.Token()},
	}
	ctx1, cancel1 := context.WithTimeout(context.Background(), 8*time.Second)
	conn1, _, err := websocket.Dial(ctx1, wsURL, &websocket.DialOptions{HTTPHeader: headers})
	if err != nil {
		cancel1()
		t.Fatalf("dial pty ws #1: %v", err)
	}

	if err := conn1.Write(ctx1, websocket.MessageBinary, []byte("echo URUMI_PTY_OK\n")); err != nil {
		cancel1()
		t.Fatalf("write command to pty: %v", err)
	}
	resizeFrame, _ := json.Marshal(map[string]any{"type": "resize", "rows": 40, "cols": 120})
	if err := conn1.Write(ctx1, websocket.MessageText, resizeFrame); err != nil {
		cancel1()
		t.Fatalf("write resize frame: %v", err)
	}

	var acc strings.Builder
	for !strings.Contains(acc.String(), "URUMI_PTY_OK") {
		_, chunk, err := conn1.Read(ctx1)
		if err != nil {
			cancel1()
			t.Fatalf("read pty ws #1 (accumulated=%q): %v", acc.String(), err)
		}
		acc.Write(chunk)
	}
	_ = conn1.Close(websocket.StatusNormalClosure, "reconnect test")
	cancel1()

	// 4. Reconnect with the same termId and verify scrollback ring buffer replays previous output.
	ctx2, cancel2 := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel2()
	conn2, _, err := websocket.Dial(ctx2, wsURL, &websocket.DialOptions{HTTPHeader: headers})
	if err != nil {
		t.Fatalf("dial pty ws #2: %v", err)
	}
	defer conn2.CloseNow()

	var replayAcc strings.Builder
	for !strings.Contains(replayAcc.String(), "URUMI_PTY_OK") {
		_, chunk, err := conn2.Read(ctx2)
		if err != nil {
			t.Fatalf("read replay from pty ws #2 (got=%q): %v", replayAcc.String(), err)
		}
		replayAcc.Write(chunk)
	}
	_ = conn2.Close(websocket.StatusNormalClosure, "done")

	// 5. Close named terminal via DELETE endpoint.
	delReq, _ := http.NewRequest(http.MethodDelete, baseURL+"/api/sessions/"+sid+"/targets/workstation/terminals/main", nil)
	delReq.Header.Set("Authorization", "Bearer "+srv.Token())
	delResp, err := http.DefaultClient.Do(delReq)
	if err != nil {
		t.Fatalf("delete terminal: %v", err)
	}
	delResp.Body.Close()
	if delResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 deleting terminal, got %d", delResp.StatusCode)
	}
}

func TestConcurrentSessionsIsolatedEnvPTYAndTargetFS(t *testing.T) {
	t.Setenv("URUMI_HOST_SECRET", "top-secret-host-token")

	smokeDir, err := filepath.Abs(filepath.Join("..", "..", "packs", "smoke-local"))
	if err != nil {
		t.Fatalf("resolve smoke-local: %v", err)
	}
	srv, baseURL, _ := newTestServer(t, []string{filepath.Dir(smokeDir)})

	sid1 := createActiveSmokeSession(t, baseURL, srv.Token())
	sid2 := createActiveSmokeSession(t, baseURL, srv.Token())
	t.Cleanup(func() {
		for _, sid := range []string{sid1, sid2} {
			req, _ := http.NewRequest(http.MethodPost, baseURL+"/api/sessions/"+sid+"/submit", nil)
			req.Header.Set("Authorization", "Bearer "+srv.Token())
			if resp, err := http.DefaultClient.Do(req); err == nil {
				resp.Body.Close()
			}
		}
	})

	ws1 := engine.SessionWorkspaceDir(filepath.Join(srv.stateDir, sid1))
	ws2 := engine.SessionWorkspaceDir(filepath.Join(srv.stateDir, sid2))
	home1 := engine.SessionHomeDir(filepath.Join(srv.stateDir, sid1))
	if ws1 == ws2 {
		t.Fatalf("expected distinct session workspaces, both %q", ws1)
	}

	// Write a file into session 1's workspace via TargetFS and confirm session 2 does not see it.
	writeBody, _ := json.Marshal(map[string]string{
		"path":    filepath.Join(ws1, "only-in-s1.txt"),
		"content": "isolated-s1\n",
	})
	wReq, _ := http.NewRequest(http.MethodPut, baseURL+"/api/sessions/"+sid1+"/targets/workstation/fs/write", bytes.NewReader(writeBody))
	wReq.Header.Set("Authorization", "Bearer "+srv.Token())
	wReq.Header.Set("Content-Type", "application/json")
	wResp, err := http.DefaultClient.Do(wReq)
	if err != nil {
		t.Fatalf("TargetFS write s1: %v", err)
	}
	wResp.Body.Close()
	if wResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 writing TargetFS s1, got %d", wResp.StatusCode)
	}

	listFS := func(sid string) []string {
		req, _ := http.NewRequest(http.MethodGet, baseURL+"/api/sessions/"+sid+"/targets/workstation/fs/list", nil)
		req.Header.Set("Authorization", "Bearer "+srv.Token())
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("TargetFS list %s: %v", sid, err)
		}
		defer resp.Body.Close()
		var out struct {
			Entries []struct {
				Name string `json:"name"`
			} `json:"entries"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatalf("decode fs/list %s: %v", sid, err)
		}
		names := make([]string, 0, len(out.Entries))
		for _, e := range out.Entries {
			names = append(names, e.Name)
		}
		return names
	}
	entries1 := strings.Join(listFS(sid1), ",")
	entries2 := strings.Join(listFS(sid2), ",")
	if !strings.Contains(entries1, "only-in-s1.txt") {
		t.Fatalf("expected only-in-s1.txt in session 1 fs/list, got %s", entries1)
	}
	if strings.Contains(entries2, "only-in-s1.txt") {
		t.Fatalf("did not expect only-in-s1.txt in session 2 fs/list, got %s", entries2)
	}

	// Open PTY on session 1 and verify initial workdir, HOME, and stripped URUMI_HOST_SECRET.
	termBody, _ := json.Marshal(map[string]any{"termId": "envchk", "rows": 24, "cols": 80})
	tReq, _ := http.NewRequest(http.MethodPost, baseURL+"/api/sessions/"+sid1+"/targets/workstation/terminals", bytes.NewReader(termBody))
	tReq.Header.Set("Authorization", "Bearer "+srv.Token())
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
	dialCtx, dialCancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer dialCancel()
	conn, _, err := websocket.Dial(dialCtx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer " + srv.Token()}},
	})
	if err != nil {
		t.Fatalf("dial pty ws: %v", err)
	}
	defer conn.CloseNow()

	evalSymlink := func(p string) string {
		if resolved, err := filepath.EvalSymlinks(p); err == nil {
			return resolved
		}
		return p
	}
	cmd := "printf 'PTY_PWD=%s\\nPTY_HOME=%s\\nPTY_SECRET=%s\\n__ENV_''DONE__\\n' \"$(cd -P . && pwd)\" \"$HOME\" \"${URUMI_HOST_SECRET:-UNSET}\"\n"
	if err := conn.Write(dialCtx, websocket.MessageBinary, []byte(cmd)); err != nil {
		t.Fatalf("write pty cmd: %v", err)
	}

	var ptyBuf strings.Builder
	wantPwd := "PTY_PWD=" + evalSymlink(ws1)
	for !strings.Contains(ptyBuf.String(), "__ENV_DONE__") {
		_, chunk, err := conn.Read(dialCtx)
		if err != nil {
			t.Fatalf("read pty ws (buf=%q): %v", ptyBuf.String(), err)
		}
		ptyBuf.Write(chunk)
	}
	outStr := ptyBuf.String()
	if !strings.Contains(outStr, wantPwd) {
		t.Fatalf("expected PTY initial workdir %q in output %q", wantPwd, outStr)
	}
	wantHome := "PTY_HOME=" + evalSymlink(home1)
	if !strings.Contains(outStr, wantHome) && !strings.Contains(outStr, "PTY_HOME="+home1) {
		t.Fatalf("expected PTY HOME %q in output %q", wantHome, outStr)
	}
	if !strings.Contains(outStr, "PTY_SECRET=UNSET") {
		t.Fatalf("expected URUMI_HOST_SECRET unset in PTY, got %q", outStr)
	}
}

func TestPTYTicketAuth(t *testing.T) {
	smokeDir, err := filepath.Abs(filepath.Join("..", "..", "packs", "smoke-local"))
	if err != nil {
		t.Fatalf("resolve smoke-local: %v", err)
	}
	srv, baseURL, _ := newTestServer(t, []string{filepath.Dir(smokeDir)})
	sid := createActiveSmokeSession(t, baseURL, srv.Token())

	t.Cleanup(func() {
		req, _ := http.NewRequest(http.MethodPost, baseURL+"/api/sessions/"+sid+"/submit", nil)
		req.Header.Set("Authorization", "Bearer "+srv.Token())
		if resp, err := http.DefaultClient.Do(req); err == nil {
			resp.Body.Close()
		}
	})

	mintTicket := func(termID string) (string, string) {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"termId": termID, "rows": 24, "cols": 80})
		req, _ := http.NewRequest(http.MethodPost, baseURL+"/api/sessions/"+sid+"/targets/workstation/terminals", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+srv.Token())
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("create terminal: %v", err)
		}
		defer resp.Body.Close()
		var out struct {
			TermID string `json:"termId"`
			WSPath string `json:"wsPath"`
			Ticket string `json:"ticket"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatalf("decode create terminal: %v", err)
		}
		if resp.StatusCode != http.StatusCreated || out.Ticket == "" {
			t.Fatalf("expected 201 + non-empty ticket, got status=%d out=%+v", resp.StatusCode, out)
		}
		return out.WSPath, out.Ticket
	}

	wsPath, ticket := mintTicket("ticket-1")
	wsBase := "ws" + strings.TrimPrefix(baseURL, "http") + wsPath

	// 1. Cookie without Bearer or ticket must be rejected (403 missing Origin / 401 bad ticket).
	cookieCtx, cookieCancel := context.WithTimeout(context.Background(), 3*time.Second)
	_, cookieResp, cookieErr := websocket.Dial(cookieCtx, wsBase, &websocket.DialOptions{
		HTTPHeader: http.Header{
			"Origin": {baseURL},
			"Cookie": {sessionCookieName + "=" + srv.Token()},
		},
	})
	cookieCancel()
	if cookieErr == nil || cookieResp == nil || cookieResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for cookie-only PTY dial, resp=%+v err=%v", cookieResp, cookieErr)
	}

	// 2. Missing Origin with valid ticket must fail (403) without burning the ticket.
	noOrgCtx, noOrgCancel := context.WithTimeout(context.Background(), 3*time.Second)
	_, noOrgResp, noOrgErr := websocket.Dial(noOrgCtx, wsBase+"&ticket="+ticket, nil)
	noOrgCancel()
	if noOrgErr == nil || noOrgResp == nil || noOrgResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for missing Origin with ticket, resp=%+v err=%v", noOrgResp, noOrgErr)
	}

	// 3. Evil Origin with valid ticket must fail (403) without burning the ticket.
	evilCtx, evilCancel := context.WithTimeout(context.Background(), 3*time.Second)
	_, evilResp, evilErr := websocket.Dial(evilCtx, wsBase+"&ticket="+ticket, &websocket.DialOptions{
		HTTPHeader: http.Header{"Origin": {"https://evil.example"}},
	})
	evilCancel()
	if evilErr == nil || evilResp == nil || evilResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for evil Origin with ticket, resp=%+v err=%v", evilResp, evilErr)
	}

	// 4. Ticket bound to another termId must fail (401).
	otherURL := "ws" + strings.TrimPrefix(baseURL, "http") + "/api/sessions/" + sid + "/targets/workstation/pty?termId=other&ticket=" + ticket
	otherCtx, otherCancel := context.WithTimeout(context.Background(), 3*time.Second)
	_, otherResp, otherErr := websocket.Dial(otherCtx, otherURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Origin": {baseURL}},
	})
	otherCancel()
	if otherErr == nil || otherResp == nil || otherResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for mismatched termId ticket, resp=%+v err=%v", otherResp, otherErr)
	}

	// 5. Valid Origin + ticket connects cleanly.
	okCtx, okCancel := context.WithTimeout(context.Background(), 5*time.Second)
	conn, _, err := websocket.Dial(okCtx, wsBase+"&ticket="+ticket, &websocket.DialOptions{
		HTTPHeader: http.Header{"Origin": {baseURL}},
	})
	if err != nil {
		okCancel()
		t.Fatalf("expected ticket auth WS dial to succeed, got %v", err)
	}
	_ = conn.Close(websocket.StatusNormalClosure, "done")
	okCancel()

	// 6. Replaying the same single-use ticket fails (401).
	replayCtx, replayCancel := context.WithTimeout(context.Background(), 3*time.Second)
	_, replayResp, replayErr := websocket.Dial(replayCtx, wsBase+"&ticket="+ticket, &websocket.DialOptions{
		HTTPHeader: http.Header{"Origin": {baseURL}},
	})
	replayCancel()
	if replayErr == nil || replayResp == nil || replayResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 on ticket replay, resp=%+v err=%v", replayResp, replayErr)
	}
}
