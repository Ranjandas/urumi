package server

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const bootCodeTTL = 60 * time.Second

func generateToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate auth token: %w", err)
	}
	return hex.EncodeToString(buf), nil
}

func tokenEqual(a, b string) bool {
	if len(a) == 0 || len(a) != len(b) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

func validateLoopbackAddr(addr string) (string, error) {
	if strings.TrimSpace(addr) == "" {
		return "127.0.0.1:0", nil
	}
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return "", fmt.Errorf("invalid listen address %q: %w", addr, err)
	}
	if host == "" {
		return "", fmt.Errorf("refusing non-loopback listen address %q: explicit loopback host required", addr)
	}
	if host != "localhost" {
		ip := net.ParseIP(host)
		if ip == nil || !ip.IsLoopback() {
			return "", fmt.Errorf("refusing non-loopback listen address %q: Urumi only binds to loopback", addr)
		}
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 0 || port > 65535 {
		return "", fmt.Errorf("invalid listen port in %q", addr)
	}
	return net.JoinHostPort(host, strconv.Itoa(port)), nil
}

func extractBearerToken(r *http.Request) string {
	if authz := r.Header.Get("Authorization"); authz != "" {
		const prefix = "Bearer "
		if len(authz) > len(prefix) && strings.EqualFold(authz[:len(prefix)], prefix) {
			return strings.TrimSpace(authz[len(prefix):])
		}
	}
	return ""
}

func isAllowedLoopbackHostname(host string, boundIP net.IP) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	if boundIP != nil {
		if ip := net.ParseIP(host); ip != nil {
			return ip.Equal(boundIP)
		}
		return false
	}
	return host == "127.0.0.1" || host == "::1"
}

func splitHostAndPort(raw string, expectedPort int) (host, portStr string, ok bool) {
	if raw == "" || strings.ContainsAny(raw, "/\\@?# \t\r\n") {
		return "", "", false
	}
	h, p, err := net.SplitHostPort(raw)
	if err == nil {
		return h, p, true
	}
	if expectedPort == 80 || expectedPort == 0 {
		trimmed := strings.TrimPrefix(strings.TrimSuffix(raw, "]"), "[")
		if strings.HasPrefix(raw, "[") && !strings.HasSuffix(raw, "]") {
			return "", "", false
		}
		if expectedPort == 80 {
			return trimmed, "80", true
		}
		return trimmed, "", true
	}
	return "", "", false
}

func isAllowedHost(hostHeader string, boundIP net.IP, port int) bool {
	host, reqPort, ok := splitHostAndPort(hostHeader, port)
	if !ok {
		return false
	}
	if port > 0 {
		if reqPort != strconv.Itoa(port) {
			return false
		}
	} else if reqPort != "" {
		p, err := strconv.Atoi(reqPort)
		if err != nil || p < 1 || p > 65535 {
			return false
		}
	}
	return isAllowedLoopbackHostname(host, boundIP)
}

func isAllowedOrigin(origin string, port int) bool {
	return isAllowedOriginForHost(origin, nil, port)
}

func isAllowedOriginForHost(origin string, boundIP net.IP, port int) bool {
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	if !strings.EqualFold(u.Scheme, "http") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	if u.Path != "" && u.Path != "/" {
		return false
	}
	return isAllowedHost(u.Host, boundIP, port)
}

func isWebSocketUpgrade(r *http.Request) bool {
	return strings.EqualFold(r.Header.Get("Upgrade"), "websocket")
}

func checkRequestOrigin(r *http.Request, boundIP net.IP, port int, bearerAuth bool) bool {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin != "" {
		return isAllowedOriginForHost(origin, boundIP, port)
	}
	if bearerAuth {
		return true
	}
	if isWebSocketUpgrade(r) {
		return false
	}
	if r.Method == http.MethodPost && r.URL.Path == "/api/auth/exchange" {
		return true
	}
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return true
	default:
		return false
	}
}

func (s *Server) withMainServerProtection(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		if !isAllowedHost(r.Host, s.BoundIP(), s.Port()) {
			w.Header().Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
			writeError(w, http.StatusForbidden, "host not allowed")
			return
		}
		w.Header().Set("Content-Security-Policy", mainPagePolicy(r.Host))
		next.ServeHTTP(w, r)
	})
}

func (s *Server) pruneBootCodesLocked(now time.Time) {
	for code, exp := range s.bootCodes {
		if !now.Before(exp) {
			delete(s.bootCodes, code)
		}
	}
}

// MintAutoOpenURL mints a short-lived single-use bootstrap link for browser auto-open.
func (s *Server) MintAutoOpenURL() (string, error) {
	code, err := generateToken()
	if err != nil {
		return "", err
	}
	now := time.Now()
	s.bootCodesMu.Lock()
	if s.bootCodes == nil {
		s.bootCodes = make(map[string]time.Time)
	}
	s.pruneBootCodesLocked(now)
	s.bootCodes[code] = now.Add(bootCodeTTL)
	s.bootCodesMu.Unlock()
	return fmt.Sprintf("%s/#boot=%s", s.BaseURL(), code), nil
}

func (s *Server) consumeBootCode(code string) bool {
	trimmed := strings.TrimSpace(code)
	if trimmed == "" {
		return false
	}
	now := time.Now()
	s.bootCodesMu.Lock()
	defer s.bootCodesMu.Unlock()
	s.pruneBootCodesLocked(now)
	exp, ok := s.bootCodes[trimmed]
	if ok {
		delete(s.bootCodes, trimmed)
	}
	return ok && now.Before(exp)
}

func (s *Server) handleAuthExchange(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Code string `json:"code"`
	}
	if err := decodeJSONBody(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	// Checked before the code is used up, so that another user can't make it fail for the person.
	if fromAnotherUser(r) {
		writeError(w, http.StatusForbidden, "only the person who started Urumi can use this sign-in link")
		return
	}
	if !s.consumeBootCode(req.Code) {
		writeError(w, http.StatusUnauthorized, "invalid or expired boot code")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"token": s.token})
}

func (s *Server) withSecurity(requireAuth bool, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		boundIP := s.BoundIP()
		port := s.Port()
		origin := strings.TrimSpace(r.Header.Get("Origin"))
		if origin != "" && !isAllowedOriginForHost(origin, boundIP, port) {
			writeError(w, http.StatusForbidden, "origin not allowed")
			return
		}
		tok := extractBearerToken(r)
		validTok := tokenEqual(tok, s.token)
		if requireAuth && !validTok {
			writeError(w, http.StatusUnauthorized, "authentication required")
			return
		}
		if !checkRequestOrigin(r, boundIP, port, validTok) {
			writeError(w, http.StatusForbidden, "origin not allowed")
			return
		}
		// Not the query, which can hold a sign-in ticket.
		slog.Debug("request", "method", r.Method, "path", r.URL.Path)
		next(w, r)
	}
}

// mainPagePolicy is the content security policy of Urumi's own page. The page holds the token that can open
// a terminal on this computer, so it may only run its own scripts and talk to its own server. host is the
// request's Host, already checked by isAllowedHost; the terminal's WebSocket is named with it, because some
// browsers don't count ws: as 'self'.
//   - 'wasm-unsafe-eval' lets the terminal (ghostty-web) compile its WebAssembly.
//   - 'unsafe-inline' styles are needed by React's style attributes and the editor (Monaco).
//   - blob: workers are the editor's.
//   - frames are web tabs, which the lab proxy serves on its own ports on 127.0.0.1.
func mainPagePolicy(host string) string {
	return strings.Join([]string{
		"default-src 'none'",
		"script-src 'self' 'wasm-unsafe-eval'",
		"style-src 'self' 'unsafe-inline'",
		"img-src 'self' data: blob:",
		"font-src 'self' data:",
		"connect-src 'self' data: ws://" + host,
		"worker-src 'self' blob:",
		"frame-src http://127.0.0.1:*",
		"manifest-src 'self'",
		"base-uri 'none'",
		"form-action 'none'",
		"frame-ancestors 'none'",
	}, "; ")
}
