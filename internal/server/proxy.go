package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Ranjandas/urumi/internal/sandbox"
	"github.com/Ranjandas/urumi/pkg/driver"
)

const (
	sessionCookieName    = "urumi_session"
	proxyCookiePrefix    = "urumi_proxy_"
	proxyAuthPath        = "/_urumi_auth"
	proxyTokenTTL        = 60 * time.Second
	proxyShutdownTimeout = 2 * time.Second
)

type proxyKey struct {
	sessionID string
	targetID  string
	urlKey    string
}

type webTabInfo struct {
	URL        string `json:"url"`
	DisplayURL string `json:"displayUrl"`
	Origin     string `json:"origin"`
	EntryPath  string `json:"entryPath"`
	TargetID   string `json:"targetId"`
	URLKey     string `json:"urlKey,omitempty"`
}

// targetProxyHub manages per-target loopback HTTP listeners used by web tabs.
type targetProxyHub struct {
	mu        sync.Mutex
	listeners map[proxyKey]*targetProxyListener
}

func newTargetProxyHub() *targetProxyHub {
	return &targetProxyHub{
		listeners: make(map[proxyKey]*targetProxyListener),
	}
}

func (h *targetProxyHub) EnsureAndMintBootstrap(
	sessionID, targetID, urlKey string,
	upstream *url.URL,
	mainPort int,
	serverToken string,
	netPolicy sandbox.CheckNetwork,
) (webTabInfo, error) {
	entryPath := normalizeEntryPath(upstream.Path)
	upstreamBase := &url.URL{
		Scheme: upstream.Scheme,
		Host:   upstream.Host,
	}

	h.mu.Lock()
	key := proxyKey{sessionID: sessionID, targetID: targetID, urlKey: urlKey}
	existing := h.listeners[key]
	if existing != nil && (existing.upstreamBase.String() != upstreamBase.String() || existing.entryPath != entryPath) {
		delete(h.listeners, key)
		go existing.close()
		existing = nil
	}

	var listener *targetProxyListener
	if existing != nil {
		listener = existing
		listener.setMainPort(mainPort)
	} else {
		var err error
		listener, err = startTargetProxyListener(sessionID, targetID, entryPath, upstreamBase, mainPort, serverToken, netPolicy)
		if err != nil {
			h.mu.Unlock()
			return webTabInfo{}, err
		}
		h.listeners[key] = listener
	}
	h.mu.Unlock()

	tok, err := listener.mintToken()
	if err != nil {
		return webTabInfo{}, err
	}

	nextTarget := entryPath
	if upstream.RawQuery != "" {
		nextTarget += "?" + upstream.RawQuery
	}
	nextTarget = sanitizeRedirectTarget(nextTarget)

	bootstrapURL := fmt.Sprintf("%s%s?token=%s&next=%s",
		listener.origin,
		proxyAuthPath,
		url.QueryEscape(tok),
		url.QueryEscape(nextTarget),
	)

	return webTabInfo{
		URL:        bootstrapURL,
		DisplayURL: listener.origin + nextTarget,
		Origin:     listener.origin,
		EntryPath:  entryPath,
		TargetID:   targetID,
		URLKey:     urlKey,
	}, nil
}

func (h *targetProxyHub) CloseSession(sessionID string) {
	if h == nil {
		return
	}
	h.mu.Lock()
	var toClose []*targetProxyListener
	for k, l := range h.listeners {
		if k.sessionID == sessionID {
			toClose = append(toClose, l)
			delete(h.listeners, k)
		}
	}
	h.mu.Unlock()

	for _, l := range toClose {
		l.close()
	}
}

func (h *targetProxyHub) CloseAll() {
	if h == nil {
		return
	}
	h.mu.Lock()
	toClose := make([]*targetProxyListener, 0, len(h.listeners))
	for k, l := range h.listeners {
		toClose = append(toClose, l)
		delete(h.listeners, k)
	}
	h.mu.Unlock()

	for _, l := range toClose {
		l.close()
	}
}

type targetProxyListener struct {
	sessionID    string
	targetID     string
	entryPath    string
	upstreamBase *url.URL
	serverToken  string

	port       int
	host       string
	origin     string
	cookieName string
	cookieVal  string

	listener  net.Listener
	httpSrv   *http.Server
	transport *http.Transport

	mu       sync.Mutex
	mainPort int
	tokens   map[string]time.Time
}

func startTargetProxyListener(
	sessionID, targetID, entryPath string,
	upstreamBase *url.URL,
	mainPort int,
	serverToken string,
	netPolicy sandbox.CheckNetwork,
) (*targetProxyListener, error) {
	cookieVal, err := generateToken()
	if err != nil {
		return nil, fmt.Errorf("generate proxy session cookie: %w", err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("listen on loopback proxy port: %w", err)
	}
	tcpAddr, ok := ln.Addr().(*net.TCPAddr)
	if !ok {
		_ = ln.Close()
		return nil, errors.New("unexpected proxy listener address type")
	}

	port := tcpAddr.Port
	host := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))

	l := &targetProxyListener{
		sessionID:    sessionID,
		targetID:     targetID,
		entryPath:    entryPath,
		upstreamBase: upstreamBase,
		serverToken:  serverToken,
		port:         port,
		host:         host,
		origin:       "http://" + host,
		cookieName:   proxyCookiePrefix + strconv.Itoa(port),
		cookieVal:    cookieVal,
		listener:     ln,
		transport:    netPolicy.Transport(30 * time.Second),
		mainPort:     mainPort,
		tokens:       make(map[string]time.Time),
	}
	l.httpSrv = &http.Server{
		Handler:           l,
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		_ = l.httpSrv.Serve(ln)
	}()

	return l, nil
}

func (l *targetProxyListener) setMainPort(port int) {
	if port <= 0 {
		return
	}
	l.mu.Lock()
	l.mainPort = port
	l.mu.Unlock()
}

func (l *targetProxyListener) mintToken() (string, error) {
	tok, err := generateToken()
	if err != nil {
		return "", fmt.Errorf("generate bootstrap token: %w", err)
	}
	now := time.Now()
	l.mu.Lock()
	l.pruneExpiredLocked(now)
	l.tokens[tok] = now.Add(proxyTokenTTL)
	l.mu.Unlock()
	return tok, nil
}

func (l *targetProxyListener) consumeToken(tok string) bool {
	if tok == "" {
		return false
	}
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	l.pruneExpiredLocked(now)
	exp, ok := l.tokens[tok]
	if !ok {
		return false
	}
	delete(l.tokens, tok)
	return !now.After(exp)
}

func (l *targetProxyListener) pruneExpiredLocked(now time.Time) {
	for tok, exp := range l.tokens {
		if now.After(exp) {
			delete(l.tokens, tok)
		}
	}
}

func (l *targetProxyListener) isAllowedProxyOrigin(origin string) bool {
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	if !strings.EqualFold(u.Scheme, "http") || u.User != nil {
		return false
	}
	if u.Path != "" && u.Path != "/" {
		return false
	}
	if strings.EqualFold(u.Host, l.host) {
		return true
	}
	l.mu.Lock()
	mainPort := l.mainPort
	l.mu.Unlock()
	return mainPort > 0 && isAllowedOrigin(origin, mainPort)
}

func (l *targetProxyListener) close() {
	ctx, cancel := context.WithTimeout(context.Background(), proxyShutdownTimeout)
	defer cancel()
	_ = l.httpSrv.Shutdown(ctx)
	if l.transport != nil {
		l.transport.CloseIdleConnections()
	}
}

func (l *targetProxyListener) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Reject non-loopback Host headers (DNS rebinding protection).
	if !strings.EqualFold(r.Host, l.host) {
		writeError(w, http.StatusForbidden, "invalid host header")
		return
	}

	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin != "" && !l.isAllowedProxyOrigin(origin) {
		writeError(w, http.StatusForbidden, "origin not allowed")
		return
	}

	if r.URL.Path == proxyAuthPath {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		if !l.consumeToken(r.URL.Query().Get("token")) {
			writeError(w, http.StatusUnauthorized, "invalid or expired proxy bootstrap token")
			return
		}
		http.SetCookie(w, &http.Cookie{
			Name:     l.cookieName,
			Value:    l.cookieVal,
			Path:     "/",
			HttpOnly: true,
			SameSite: http.SameSiteLaxMode,
		})
		rawNext := r.URL.Query().Get("next")
		if rawNext == "" {
			rawNext = l.entryPath
		}
		http.Redirect(w, r, sanitizeRedirectTarget(rawNext), http.StatusFound)
		return
	}

	c, err := r.Cookie(l.cookieName)
	if err != nil || !tokenEqual(c.Value, l.cookieVal) {
		writeError(w, http.StatusUnauthorized, "proxy authentication required")
		return
	}

	if isWebSocketUpgrade(r) && origin == "" {
		writeError(w, http.StatusForbidden, "origin not allowed")
		return
	}

	proxy := &httputil.ReverseProxy{
		Transport: l.transport,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(l.upstreamBase)
			pr.Out.Host = l.upstreamBase.Host
			stripUrumiProxyAuth(pr.Out, l.serverToken)
		},
		ModifyResponse: func(resp *http.Response) error {
			resp.Header.Del("X-Frame-Options")
			loosenCSPFrameAncestors(resp.Header)
			resp.Header.Set("X-Urumi-Proxied-Target", l.targetID)

			if loc := resp.Header.Get("Location"); loc != "" {
				if rewritten := rewriteListenerRedirect(loc, l.upstreamBase, l.host); rewritten != "" {
					resp.Header.Set("Location", rewritten)
				}
			}
			return nil
		},
		ErrorHandler: func(rw http.ResponseWriter, _ *http.Request, proxyErr error) {
			if errors.Is(proxyErr, sandbox.ErrNotAllowed) {
				writeError(rw, http.StatusForbidden, fmt.Sprintf("web tab %s: %v", l.targetID, proxyErr))
				return
			}
			writeError(rw, http.StatusBadGateway, fmt.Sprintf("upstream target %q unreachable: %v", l.targetID, proxyErr))
		},
	}

	proxy.ServeHTTP(w, r)
}

type createWebTabRequest struct {
	URLKey string `json:"urlKey"`
}

func (s *Server) handleCreateWebTab(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("id")
	targetID := r.PathValue("target")

	_, target, topo, err := s.resolveSessionTargetWithTopology(r.Context(), sessionID, targetID, labOpenStates)
	if err != nil {
		writeTargetResolveError(w, err)
		return
	}

	urlKey := strings.TrimSpace(r.URL.Query().Get("urlKey"))
	if urlKey == "" && r.Body != nil {
		var body createWebTabRequest
		if decErr := json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&body); decErr != nil && !errors.Is(decErr, io.EOF) {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid request body: %v", decErr))
			return
		}
		urlKey = strings.TrimSpace(body.URLKey)
	}

	upstream, chosenKey, err := resolveProxyUpstream(target, urlKey)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	policy, err := sandbox.CheckPolicy(s.withSandbox(r.Context(), sessionID))
	if err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}
	var labHosts []string
	for _, t := range topo.Targets {
		if t.Host != "" {
			labHosts = append(labHosts, t.Host)
		}
		if t.PublicHost != "" {
			labHosts = append(labHosts, t.PublicHost)
		}
	}
	if host := upstream.Hostname(); host != "" {
		labHosts = append(labHosts, host)
	}
	netPolicy := policy.CheckNetwork(labHosts...).StrictMetadata()
	if err := netPolicy.CheckHost(upstream.Hostname()); err != nil {
		writeError(w, http.StatusForbidden, fmt.Sprintf("web tab %s: %v", targetID, err))
		return
	}

	info, err := s.proxies.EnsureAndMintBootstrap(sessionID, targetID, chosenKey, upstream, s.Port(), s.token, netPolicy)
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("start target proxy listener: %v", err))
		return
	}

	writeJSON(w, http.StatusOK, info)
}

func resolveProxyUpstream(target driver.TargetEndpoint, urlKey string) (*url.URL, string, error) {
	var rawURL string
	chosenKey := urlKey

	if urlKey != "" {
		var ok bool
		rawURL, ok = target.URLs[urlKey]
		if !ok {
			return nil, "", fmt.Errorf("target %q has no URL key %q", target.ID, urlKey)
		}
	} else if len(target.URLs) > 0 {
		for _, preferred := range []string{"ui", "web", "http"} {
			if u, ok := target.URLs[preferred]; ok && u != "" {
				rawURL = u
				chosenKey = preferred
				break
			}
		}
		if rawURL == "" {
			keys := make([]string, 0, len(target.URLs))
			for k := range target.URLs {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				if target.URLs[k] != "" {
					rawURL = target.URLs[k]
					chosenKey = k
					break
				}
			}
		}
	}

	if rawURL == "" {
		if strings.TrimSpace(target.Host) == "" {
			return nil, "", fmt.Errorf("target %q has no proxy URL or host configured", target.ID)
		}
		port := 0
		for _, preferred := range []string{"ui", "web", "http", "https"} {
			if p, ok := target.Ports[preferred]; ok && p > 0 {
				port = p
				break
			}
		}
		if port == 0 && len(target.Ports) > 0 {
			keys := make([]string, 0, len(target.Ports))
			for k := range target.Ports {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			port = target.Ports[keys[0]]
		}
		if port > 0 {
			rawURL = fmt.Sprintf("http://%s:%d", target.Host, port)
		} else {
			rawURL = fmt.Sprintf("http://%s", target.Host)
		}
	}

	parsed, err := url.Parse(rawURL)
	if err != nil {
		return nil, "", fmt.Errorf("invalid target proxy URL %q: %w", rawURL, err)
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, "", fmt.Errorf("unsupported proxy URL scheme %q (only http/https permitted)", parsed.Scheme)
	}
	return parsed, chosenKey, nil
}

func normalizeEntryPath(rawPath string) string {
	if rawPath == "" {
		return "/"
	}
	if !strings.HasPrefix(rawPath, "/") {
		return "/" + rawPath
	}
	return rawPath
}

func stripUrumiProxyAuth(req *http.Request, serverToken string) {
	if authz := req.Header.Get("Authorization"); authz != "" {
		const prefix = "Bearer "
		if len(authz) > len(prefix) && strings.EqualFold(authz[:len(prefix)], prefix) {
			tok := strings.TrimSpace(authz[len(prefix):])
			if serverToken == "" || tokenEqual(tok, serverToken) {
				req.Header.Del("Authorization")
			}
		}
	}

	cookies := req.Cookies()
	if len(cookies) == 0 {
		return
	}
	req.Header.Del("Cookie")
	for _, c := range cookies {
		if c.Name == sessionCookieName || strings.HasPrefix(c.Name, proxyCookiePrefix) {
			continue
		}
		req.AddCookie(c)
	}
}

func loosenCSPFrameAncestors(h http.Header) {
	csp := h.Get("Content-Security-Policy")
	if csp == "" || !strings.Contains(strings.ToLower(csp), "frame-ancestors") {
		return
	}
	parts := strings.Split(csp, ";")
	kept := make([]string, 0, len(parts))
	for _, p := range parts {
		trimmed := strings.TrimSpace(p)
		if trimmed == "" || strings.HasPrefix(strings.ToLower(trimmed), "frame-ancestors") {
			continue
		}
		kept = append(kept, trimmed)
	}
	if len(kept) == 0 {
		h.Del("Content-Security-Policy")
		return
	}
	h.Set("Content-Security-Policy", strings.Join(kept, "; "))
}

func rewriteListenerRedirect(location string, upstreamBase *url.URL, proxyHost string) string {
	u, err := url.Parse(location)
	if err != nil || !u.IsAbs() {
		return ""
	}
	if !strings.EqualFold(u.Host, upstreamBase.Host) {
		return ""
	}
	u.Scheme = "http"
	u.Host = proxyHost
	return u.String()
}

func sanitizeRedirectTarget(next string) string {
	if next == "" || !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") || strings.Contains(next, "\\") {
		return "/"
	}
	return next
}
