package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Ranjandas/urumi/internal/engine"
	"github.com/Ranjandas/urumi/internal/sandbox"
	"github.com/Ranjandas/urumi/internal/store"
	"github.com/Ranjandas/urumi/pkg/driver"
	"github.com/Ranjandas/urumi/pkg/schema"
	"github.com/coder/websocket"
)

func TestPerTargetProxyListeners(t *testing.T) {
	// Gopherstack-style upstream: base path /dashboard, trailing-slash redirect,
	// absolute asset paths, XFO/CSP headers, and WebSocket support.
	var gopherHost string
	gopherUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
			if err != nil {
				return
			}
			defer conn.CloseNow()
			typ, msg, err := conn.Read(r.Context())
			if err == nil {
				_ = conn.Write(r.Context(), typ, append([]byte("echo:"), msg...))
			}
			_ = conn.Close(websocket.StatusNormalClosure, "ok")
			return
		}

		// Urumi cookies and Urumi bearer tokens must never reach upstream.
		for _, c := range r.Cookies() {
			if c.Name == sessionCookieName || strings.HasPrefix(c.Name, proxyCookiePrefix) {
				http.Error(w, "urumi cookie leaked: "+c.Name, http.StatusInternalServerError)
				return
			}
		}
		if strings.Contains(r.Header.Get("Authorization"), "urumi") {
			http.Error(w, "urumi auth leaked", http.StatusInternalServerError)
			return
		}

		switch r.URL.Path {
		case "/dashboard":
			http.Redirect(w, r, "/dashboard/", http.StatusTemporaryRedirect)
		case "/dashboard/abs-redirect":
			http.Redirect(w, r, "http://"+gopherHost+"/dashboard/", http.StatusFound)
		case "/dashboard/":
			w.Header().Set("X-Frame-Options", "DENY")
			w.Header().Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'")
			appCookie := ""
			if c, err := r.Cookie("app_pref"); err == nil {
				appCookie = c.Value
			}
			_, _ = io.WriteString(w, `<!doctype html><script type="module" src="/dashboard/_app/immutable/entry/start.js"></script>`+
				"|appCookie="+appCookie+"|auth="+r.Header.Get("Authorization")+"|query="+r.URL.RawQuery)
		case "/dashboard/_app/immutable/entry/start.js":
			w.Header().Set("Content-Type", "application/javascript")
			_, _ = io.WriteString(w, "export const start = true;")
		default:
			w.Header().Set("X-Frame-Options", "DENY")
			w.Header().Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'")
			_, _ = io.WriteString(w, "path="+r.URL.Path+"|query="+r.URL.RawQuery)
		}
	}))
	defer gopherUpstream.Close()
	if parsed, err := url.Parse(gopherUpstream.URL); err == nil {
		gopherHost = parsed.Host
	}

	// Vault-style upstream: base path /ui/, static assets under /ui/assets/, API at /v1/sys/health.
	vaultUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ui":
			http.Redirect(w, r, "/ui/", http.StatusMovedPermanently)
		case "/ui/":
			_, _ = io.WriteString(w, `<!doctype html><script src="/ui/assets/vault.js"></script>`)
		case "/ui/assets/vault.js":
			w.Header().Set("Content-Type", "application/javascript")
			_, _ = io.WriteString(w, "window.VAULT_UI = true;")
		case "/v1/sys/seal-status":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"sealed":false,"vaultToken":"`+r.Header.Get("X-Vault-Token")+`"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer vaultUpstream.Close()

	srv, baseURL, _ := newTestServer(t, nil)

	ctx := context.Background()
	topo := sessionTopology{
		Targets: orderedTargets{
			{
				ID:    "gopherstack",
				Label: "Gopherstack Dashboard",
				Host:  "127.0.0.1",
				URLs: map[string]string{
					"web": gopherUpstream.URL + "/dashboard",
				},
				Capabilities: schema.TargetCapabilities{
					WebTab: true,
				},
			},
			{
				ID:    "vault-1",
				Label: "Vault UI",
				Host:  "127.0.0.1",
				URLs: map[string]string{
					"ui": vaultUpstream.URL + "/ui/",
				},
				Capabilities: schema.TargetCapabilities{
					WebTab: true,
				},
			},
			{
				ID:   "bad",
				Host: "127.0.0.1",
				URLs: map[string]string{"ui": "file:///etc/passwd"},
			},
		},
	}
	topoBytes, _ := json.Marshal(topo)

	if err := srv.store.CreateSession(ctx, &store.SessionRecord{
		ID:               "sess-proxy",
		PackID:           "p1",
		PackVersion:      "1.0.0",
		Profile:          "exec",
		Driver:           "exec",
		Mode:             "practice",
		State:            string(engine.StateActive),
		DurationSeconds:  600,
		RemainingSeconds: 600,
		TopologyJSON:     string(topoBytes),
	}); err != nil {
		t.Fatalf("create session: %v", err)
	}

	// 1. Unauthenticated /webtab requests return 401.
	resp, err := http.Post(baseURL+"/api/sessions/sess-proxy/targets/gopherstack/webtab", "application/json", nil)
	if err != nil {
		t.Fatalf("unauth webtab request: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 on unauth /webtab, got %d", resp.StatusCode)
	}

	// 2. Disallowed Origin returns 403; file:// scheme returns 400.
	req, _ := http.NewRequest(http.MethodPost, baseURL+"/api/sessions/sess-proxy/targets/gopherstack/webtab", nil)
	req.Header.Set("Authorization", "Bearer "+srv.Token())
	req.Header.Set("Origin", "https://evil.example")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("evil origin webtab request: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 with evil origin, got %d", resp.StatusCode)
	}

	req, _ = http.NewRequest(http.MethodPost, baseURL+"/api/sessions/sess-proxy/targets/bad/webtab", nil)
	req.Header.Set("Authorization", "Bearer "+srv.Token())
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("bad scheme webtab request: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 on file:// upstream URL, got %d", resp.StatusCode)
	}

	// 3. Provision per-target listener for Gopherstack (/dashboard).
	req, _ = http.NewRequest(http.MethodPost, baseURL+"/api/sessions/sess-proxy/targets/gopherstack/webtab", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer "+srv.Token())
	req.Header.Set("Content-Type", "application/json")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("open webtab: %v", err)
	}
	var tab webTabInfo
	if err := json.NewDecoder(resp.Body).Decode(&tab); err != nil {
		resp.Body.Close()
		t.Fatalf("decode webtab response: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 from webtab endpoint, got %d", resp.StatusCode)
	}
	if !strings.HasPrefix(tab.Origin, "http://127.0.0.1:") {
		t.Fatalf("expected 127.0.0.1 origin, got %q", tab.Origin)
	}
	if tab.EntryPath != "/dashboard" || tab.DisplayURL != tab.Origin+"/dashboard" {
		t.Fatalf("unexpected webtab metadata: %+v", tab)
	}

	noRedirect := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	// 4. Reject direct proxied access without proxy cookie (401).
	resp, err = noRedirect.Get(tab.Origin + "/dashboard/")
	if err != nil {
		t.Fatalf("unauth listener GET: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 without proxy cookie, got %d", resp.StatusCode)
	}

	// 5. Reject invalid Host header (DNS rebinding guard) with 403.
	parsedTabURL, _ := url.Parse(tab.URL)
	req, _ = http.NewRequest(http.MethodGet, tab.URL, nil)
	req.Host = "evil.com:" + parsedTabURL.Port()
	resp, err = noRedirect.Do(req)
	if err != nil {
		t.Fatalf("evil host GET: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 on wrong Host header, got %d", resp.StatusCode)
	}

	// 6. Exchange single-use bootstrap token for HttpOnly; SameSite=Lax cookie.
	resp, err = noRedirect.Get(tab.URL)
	if err != nil {
		t.Fatalf("bootstrap exchange: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("expected 302 from /_urumi_auth, got %d", resp.StatusCode)
	}
	if loc := resp.Header.Get("Location"); loc != "/dashboard" {
		t.Fatalf("expected redirect to /dashboard, got %q", loc)
	}
	var proxyCookie *http.Cookie
	for _, c := range resp.Cookies() {
		if strings.HasPrefix(c.Name, proxyCookiePrefix) {
			proxyCookie = c
			break
		}
	}
	if proxyCookie == nil {
		t.Fatalf("expected %s* cookie to be set", proxyCookiePrefix)
	}
	if !proxyCookie.HttpOnly || proxyCookie.SameSite != http.SameSiteLaxMode {
		t.Fatalf("expected HttpOnly + SameSite=Lax cookie, got HttpOnly=%v SameSite=%v", proxyCookie.HttpOnly, proxyCookie.SameSite)
	}

	// 7. Reusing the same bootstrap token must fail (401).
	resp, err = noRedirect.Get(tab.URL)
	if err != nil {
		t.Fatalf("reused bootstrap exchange: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 when reusing single-use bootstrap token, got %d", resp.StatusCode)
	}

	// 8. Redirect /dashboard -> /dashboard/ does not repeat base path, and /dashboard/_app/... asset loads 200 JS.
	req, _ = http.NewRequest(http.MethodGet, tab.Origin+"/dashboard", nil)
	req.AddCookie(proxyCookie)
	resp, err = noRedirect.Do(req)
	if err != nil {
		t.Fatalf("GET /dashboard: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusTemporaryRedirect {
		t.Fatalf("expected 307 from upstream, got %d", resp.StatusCode)
	}
	if loc := resp.Header.Get("Location"); loc != "/dashboard/" {
		t.Fatalf("expected preserved Location /dashboard/, got %q", loc)
	}

	// Absolute Location targeting upstream host is rewritten to proxy listener host.
	req, _ = http.NewRequest(http.MethodGet, tab.Origin+"/dashboard/abs-redirect", nil)
	req.AddCookie(proxyCookie)
	resp, err = noRedirect.Do(req)
	if err != nil {
		t.Fatalf("GET /dashboard/abs-redirect: %v", err)
	}
	resp.Body.Close()
	if loc := resp.Header.Get("Location"); loc != tab.Origin+"/dashboard/" {
		t.Fatalf("expected rewritten Location %q, got %q", tab.Origin+"/dashboard/", loc)
	}

	// Follow redirects automatically with a cookie jar from /dashboard -> /dashboard/,
	// sending Urumi session/proxy cookies + app cookies to confirm stripping.
	jar, _ := cookiejar.New(nil)
	jarClient := &http.Client{Jar: jar}
	req, _ = http.NewRequest(http.MethodGet, tab.Origin+"/dashboard", nil)
	req.AddCookie(proxyCookie)
	req.AddCookie(&http.Cookie{Name: proxyCookiePrefix + "99999", Value: "other-target-cookie"})
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: srv.Token()})
	req.AddCookie(&http.Cookie{Name: "app_pref", Value: "dark"})
	req.Header.Set("Authorization", "Bearer "+srv.Token())
	resp, err = jarClient.Do(req)
	if err != nil {
		t.Fatalf("GET /dashboard with redirect: %v", err)
	}
	bodyBytes, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 after redirect, got %d: %s", resp.StatusCode, string(bodyBytes))
	}
	if !strings.Contains(string(bodyBytes), `/dashboard/_app/immutable/entry/start.js`) {
		t.Fatalf("expected dashboard HTML, got %q", string(bodyBytes))
	}
	if !strings.Contains(string(bodyBytes), "|appCookie=dark|auth=|") {
		t.Fatalf("expected app cookie preserved and urumi auth stripped, got %q", string(bodyBytes))
	}
	if resp.Header.Get("X-Frame-Options") != "" {
		t.Fatalf("expected X-Frame-Options stripped, got %q", resp.Header.Get("X-Frame-Options"))
	}
	if strings.Contains(resp.Header.Get("Content-Security-Policy"), "frame-ancestors") {
		t.Fatalf("expected frame-ancestors stripped from CSP, got %q", resp.Header.Get("Content-Security-Policy"))
	}
	if resp.Header.Get("X-Urumi-Proxied-Target") != "gopherstack" {
		t.Fatalf("expected X-Urumi-Proxied-Target=gopherstack, got %q", resp.Header.Get("X-Urumi-Proxied-Target"))
	}

	// Non-Urumi Authorization header (app JWT) is preserved upstream.
	req, _ = http.NewRequest(http.MethodGet, tab.Origin+"/dashboard/", nil)
	req.AddCookie(proxyCookie)
	req.Header.Set("Authorization", "Bearer app-jwt")
	resp, err = noRedirect.Do(req)
	if err != nil {
		t.Fatalf("GET /dashboard/ with app auth: %v", err)
	}
	appAuthBody, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(appAuthBody), "|auth=Bearer app-jwt|") {
		t.Fatalf("expected non-urumi Authorization preserved, got %q", string(appAuthBody))
	}

	// Absolute asset path resolves cleanly under proxy root.
	req, _ = http.NewRequest(http.MethodGet, tab.Origin+"/dashboard/_app/immutable/entry/start.js", nil)
	req.AddCookie(proxyCookie)
	resp, err = noRedirect.Do(req)
	if err != nil {
		t.Fatalf("GET asset script: %v", err)
	}
	jsBytes, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(jsBytes) != "export const start = true;" {
		t.Fatalf("unexpected asset response %d: %q", resp.StatusCode, string(jsBytes))
	}

	// Disallowed Origin header rejected on listener.
	req, _ = http.NewRequest(http.MethodGet, tab.Origin+"/dashboard/", nil)
	req.AddCookie(proxyCookie)
	req.Header.Set("Origin", "https://evil.example")
	resp, err = noRedirect.Do(req)
	if err != nil {
		t.Fatalf("evil origin on listener: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 on listener evil origin, got %d", resp.StatusCode)
	}

	// 9. WebSocket upgrade requires valid Origin and proxies cleanly with cookie.
	wsURL := "ws" + strings.TrimPrefix(tab.Origin, "http") + "/dashboard/ws"
	wsCtx, wsCancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer wsCancel()
	if _, _, err := websocket.Dial(wsCtx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Cookie": {proxyCookie.String()}},
	}); err == nil {
		t.Fatal("expected websocket dial without Origin to be rejected")
	}

	conn, _, err := websocket.Dial(wsCtx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{
			"Cookie": {proxyCookie.String()},
			"Origin": {tab.Origin},
		},
	})
	if err != nil {
		t.Fatalf("dial proxied websocket: %v", err)
	}
	if err := conn.Write(wsCtx, websocket.MessageText, []byte("ping")); err != nil {
		_ = conn.CloseNow()
		t.Fatalf("write proxied ws: %v", err)
	}
	_, echoMsg, err := conn.Read(wsCtx)
	_ = conn.CloseNow()
	if err != nil {
		t.Fatalf("read proxied ws: %v", err)
	}
	if string(echoMsg) != "echo:ping" {
		t.Fatalf("expected echo:ping, got %q", string(echoMsg))
	}

	// 10. Vault UI webtab (/ui/ + /ui/assets/... + root /v1/sys/seal-status).
	req, _ = http.NewRequest(http.MethodPost, baseURL+"/api/sessions/sess-proxy/targets/vault-1/webtab", nil)
	req.Header.Set("Authorization", "Bearer "+srv.Token())
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("open vault webtab: %v", err)
	}
	var vaultTab webTabInfo
	_ = json.NewDecoder(resp.Body).Decode(&vaultTab)
	resp.Body.Close()

	vaultJar, _ := cookiejar.New(nil)
	vaultClient := &http.Client{Jar: vaultJar}
	resp, err = vaultClient.Get(vaultTab.URL)
	if err != nil {
		t.Fatalf("bootstrap vault tab: %v", err)
	}
	vaultHTML, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(vaultHTML), `/ui/assets/vault.js`) {
		t.Fatalf("expected Vault UI HTML, got %q", string(vaultHTML))
	}
	resp, err = vaultClient.Get(vaultTab.Origin + "/ui/assets/vault.js")
	if err != nil {
		t.Fatalf("fetch vault JS: %v", err)
	}
	vaultJS, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(vaultJS) != "window.VAULT_UI = true;" {
		t.Fatalf("unexpected vault.js response %d: %q", resp.StatusCode, string(vaultJS))
	}
	req, _ = http.NewRequest(http.MethodGet, vaultTab.Origin+"/v1/sys/seal-status", nil)
	req.Header.Set("X-Vault-Token", "root-token")
	resp, err = vaultClient.Do(req)
	if err != nil {
		t.Fatalf("fetch /v1/sys/seal-status: %v", err)
	}
	sealBody, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(sealBody), `"sealed":false`) || !strings.Contains(string(sealBody), `"root-token"`) {
		t.Fatalf("unexpected vault API response %d: %q", resp.StatusCode, string(sealBody))
	}

	// 11. Closing the session shuts down per-target proxy listeners.
	srv.proxies.CloseSession("sess-proxy")
	if _, err := noRedirect.Get(tab.Origin + "/dashboard/"); err == nil {
		t.Fatal("expected listener to refuse connections after CloseSession")
	}
}

func TestWebTabNetworkLimits(t *testing.T) {
	metadataURLs := map[string]string{
		"imds-v4":    "http://169.254.169.254/latest/meta-data/",
		"ec2-v6":     "http://[fd00:ec2::254]/latest/meta-data/",
		"gcp-v6":     "http://[fd20:ce::254]/",
		"alibaba":    "http://100.100.100.200/",
		"gcp-name":   "http://metadata.google.internal/",
		"gcp-domain": "http://metadata.goog/",
	}
	makeSession := func(t *testing.T, srv *Server, id string, envOff bool, perms sandbox.Permissions, targets orderedTargets) {
		t.Helper()
		if envOff {
			t.Setenv(sandbox.EnvVar, "off")
		} else {
			t.Setenv(sandbox.EnvVar, "on")
		}
		if err := sandbox.Record(filepath.Join(srv.stateDir, id), perms); err != nil {
			t.Fatalf("record sandbox permissions: %v", err)
		}
		topoBytes, _ := json.Marshal(sessionTopology{Targets: targets})
		if err := srv.store.CreateSession(context.Background(), &store.SessionRecord{
			ID:               id,
			PackID:           "p1",
			PackVersion:      "1.0.0",
			PackDir:          t.TempDir(),
			Profile:          "local",
			Driver:           "exec",
			Mode:             "practice",
			State:            string(engine.StateActive),
			DurationSeconds:  600,
			RemainingSeconds: 600,
			TopologyJSON:     string(topoBytes),
		}); err != nil {
			t.Fatalf("create session %s: %v", id, err)
		}
	}
	openTab := func(t *testing.T, srv *Server, baseURL, sessionID, targetID string) int {
		t.Helper()
		req, _ := http.NewRequest(http.MethodPost, baseURL+"/api/sessions/"+sessionID+"/targets/"+targetID+"/webtab", strings.NewReader(`{}`))
		req.Header.Set("Authorization", "Bearer "+srv.Token())
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("POST webtab %s/%s: %v", sessionID, targetID, err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}

	buildTargets := func(extra orderedTargets) orderedTargets {
		targets := orderedTargets{
			{ID: "loopback", Host: "127.0.0.1", URLs: map[string]string{"ui": "http://127.0.0.1:8080/"}, Capabilities: schema.TargetCapabilities{WebTab: true}},
			{ID: "external", Host: "example.com", URLs: map[string]string{"ui": "https://example.com/"}, Capabilities: schema.TargetCapabilities{WebTab: true}},
			{ID: "public-ip", Host: "203.0.113.9", URLs: map[string]string{"ui": "http://203.0.113.9/"}, Capabilities: schema.TargetCapabilities{WebTab: true}},
			{ID: "private-lab", Host: "192.168.64.2", URLs: map[string]string{"ui": "http://192.168.64.2:8080/"}, Capabilities: schema.TargetCapabilities{WebTab: true}},
		}
		for id, rawURL := range metadataURLs {
			u, _ := url.Parse(rawURL)
			targets = append(targets, driverTargetForTest(id, u.Hostname(), rawURL))
		}
		return append(targets, extra...)
	}

	cases := []struct {
		name      string
		envOff    bool
		perms     sandbox.Permissions
		wantExt   int
		wantPubIP int
	}{
		{name: "default local", perms: sandbox.Permissions{}, wantExt: http.StatusForbidden, wantPubIP: http.StatusForbidden},
		{name: "containers only", perms: sandbox.Permissions{Checks: &sandbox.CheckAccess{NoCommands: true}}, wantExt: http.StatusForbidden, wantPubIP: http.StatusForbidden},
		{name: "internet allowed", perms: sandbox.Permissions{Internet: true}, wantExt: http.StatusOK, wantPubIP: http.StatusOK},
		{name: "profile sandbox off", perms: sandbox.Permissions{Off: true}, wantExt: http.StatusOK, wantPubIP: http.StatusOK},
		{name: "env sandbox off", envOff: true, perms: sandbox.Permissions{}, wantExt: http.StatusOK, wantPubIP: http.StatusOK},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, baseURL, _ := newTestServer(t, nil)
			makeSession(t, srv, "sess-net", tc.envOff, tc.perms, buildTargets(nil))

			if got := openTab(t, srv, baseURL, "sess-net", "loopback"); got != http.StatusOK {
				t.Errorf("loopback status = %d, want 200", got)
			}
			if got := openTab(t, srv, baseURL, "sess-net", "private-lab"); got != http.StatusOK {
				t.Errorf("private-lab status = %d, want 200", got)
			}
			if got := openTab(t, srv, baseURL, "sess-net", "external"); got != tc.wantExt {
				t.Errorf("external status = %d, want %d", got, tc.wantExt)
			}
			if got := openTab(t, srv, baseURL, "sess-net", "public-ip"); got != tc.wantPubIP {
				t.Errorf("public-ip status = %d, want %d", got, tc.wantPubIP)
			}
			for id := range metadataURLs {
				if got := openTab(t, srv, baseURL, "sess-net", id); got != http.StatusForbidden {
					t.Errorf("%s status = %d, want 403", id, got)
				}
			}
		})
	}

	t.Run("dial error returns 403", func(t *testing.T) {
		t.Setenv(sandbox.EnvVar, "on")
		upstream, _ := url.Parse("http://example.com/")
		l, err := startTargetProxyListener("sess-err", "ext", "/", upstream, 0, "tok", sandbox.Policy{}.CheckNetwork().StrictMetadata())
		if err != nil {
			t.Fatalf("start listener: %v", err)
		}
		defer l.close()

		boot, err := l.mintToken()
		if err != nil {
			t.Fatalf("mint token: %v", err)
		}
		jar, _ := cookiejar.New(nil)
		client := &http.Client{Jar: jar}
		resp, err := client.Get(l.origin + proxyAuthPath + "?token=" + url.QueryEscape(boot) + "&next=/")
		if err != nil {
			t.Fatalf("proxied GET: %v", err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("blocked upstream dial status = %d, want 403", resp.StatusCode)
		}
	})
}

func driverTargetForTest(id, host, rawURL string) driver.TargetEndpoint {
	return driver.TargetEndpoint{
		ID:           id,
		Host:         host,
		URLs:         map[string]string{"ui": rawURL},
		Capabilities: schema.TargetCapabilities{WebTab: true},
	}
}
