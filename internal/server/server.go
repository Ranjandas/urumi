package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Ranjandas/urumi/internal/applog"
	"github.com/Ranjandas/urumi/internal/engine"
	"github.com/Ranjandas/urumi/internal/grader"
	"github.com/Ranjandas/urumi/internal/pack"
	"github.com/Ranjandas/urumi/internal/packmgr"
	"github.com/Ranjandas/urumi/internal/report"
	"github.com/Ranjandas/urumi/internal/sandbox"
	"github.com/Ranjandas/urumi/internal/store"
	"github.com/Ranjandas/urumi/internal/supervisor"
	"github.com/Ranjandas/urumi/internal/toolcache"
	"github.com/Ranjandas/urumi/internal/webui"
	"github.com/Ranjandas/urumi/pkg/driver"
	"github.com/Ranjandas/urumi/pkg/schema"
	"github.com/Ranjandas/urumi/pkg/version"
)

// Config configures the local Urumi HTTP/WebSocket server.
type Config struct {
	Addr             string
	Store            *store.Store
	Drivers          *driver.Registry
	PackDirs         []string
	StateDir         string
	AppVersion       string
	Token            string
	SupervisorBinary string
	UIFS             fs.FS
	// DefaultCatalogURL, if set, is subscribed to once, the first time the Library asks for catalogs.
	DefaultCatalogURL string
	// CatalogAutoSync syncs stale catalogs in the background when the Library asks for them.
	CatalogAutoSync bool
}

type orderedTargets []driver.TargetEndpoint

func (o *orderedTargets) UnmarshalJSON(data []byte) error {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" {
		*o = nil
		return nil
	}
	if strings.HasPrefix(trimmed, "[") {
		var list []driver.TargetEndpoint
		if err := json.Unmarshal(data, &list); err != nil {
			return err
		}
		*o = list
		return nil
	}
	var m map[string]driver.TargetEndpoint
	if err := json.Unmarshal(data, &m); err != nil {
		return err
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	list := make([]driver.TargetEndpoint, 0, len(keys))
	for _, k := range keys {
		ep := m[k]
		if ep.ID == "" {
			ep.ID = k
		}
		list = append(list, ep)
	}
	*o = list
	return nil
}

type sessionTopology struct {
	Targets          orderedTargets    `json:"targets"`
	Outputs          map[string]any    `json:"outputs,omitempty"`
	SensitiveOutputs []string          `json:"sensitiveOutputs,omitempty"`
	HookVars         map[string]string `json:"hookVars,omitempty"`
	SessionEnv       map[string]string `json:"sessionEnv,omitempty"`
	CleanEnv         bool              `json:"cleanEnv,omitempty"`
	Workspace        string            `json:"workspace,omitempty"`
	Home             string            `json:"home,omitempty"`
}

type browserTopology struct {
	Targets []driver.TargetEndpoint `json:"targets"`
	Outputs map[string]any          `json:"outputs,omitempty"`
}

func isSensitiveCredentialKey(key string) bool {
	k := strings.ToLower(strings.TrimSpace(key))
	if k == "" {
		return false
	}
	if k == "pass" || strings.HasSuffix(k, "_pass") || strings.HasSuffix(k, "-pass") {
		return true
	}
	for _, needle := range []string{
		"sshprivatekey",
		"sshpassword",
		"sshkeypath",
		"privatekey",
		"private_key",
		"password",
		"passwd",
		"passphrase",
		"secret",
		"token",
		"kubeconfig",
	} {
		if strings.Contains(k, needle) {
			return true
		}
	}
	return false
}

func containsPrivateKeyPEM(val any) bool {
	switch v := val.(type) {
	case string:
		return strings.Contains(v, "-----BEGIN ") && strings.Contains(v, "PRIVATE KEY-----")
	case []any:
		for _, item := range v {
			if containsPrivateKeyPEM(item) {
				return true
			}
		}
	case map[string]any:
		for _, item := range v {
			if containsPrivateKeyPEM(item) {
				return true
			}
		}
	}
	return false
}

func sanitizeMetadataForBrowser(src map[string]any) map[string]any {
	if len(src) == 0 {
		return nil
	}
	out := make(map[string]any, len(src))
	for k, v := range src {
		if isSensitiveCredentialKey(k) || containsPrivateKeyPEM(v) {
			continue
		}
		out[k] = v
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func sanitizeTopologyForBrowser(topo sessionTopology) browserTopology {
	targets := make([]driver.TargetEndpoint, 0, len(topo.Targets))
	for _, ep := range topo.Targets {
		cp := ep
		if ep.Ports != nil {
			cp.Ports = maps.Clone(ep.Ports)
		}
		if ep.URLs != nil {
			cp.URLs = maps.Clone(ep.URLs)
		}
		if ep.Transport.Shell != nil {
			cp.Transport.Shell = slices.Clone(ep.Transport.Shell)
		}
		if ep.Capabilities.Editor != nil {
			ed := *ep.Capabilities.Editor
			cp.Capabilities.Editor = &ed
		}
		cp.Metadata = sanitizeMetadataForBrowser(ep.Metadata)
		targets = append(targets, cp)
	}

	sensSet := make(map[string]struct{}, len(topo.SensitiveOutputs)+1)
	sensSet["urumi_targets"] = struct{}{}
	for _, k := range topo.SensitiveOutputs {
		sensSet[k] = struct{}{}
	}

	var outputs map[string]any
	if len(topo.Outputs) > 0 {
		outputs = make(map[string]any, len(topo.Outputs))
		for k, v := range topo.Outputs {
			if _, blocked := sensSet[k]; blocked {
				continue
			}
			if isSensitiveCredentialKey(k) || containsPrivateKeyPEM(v) {
				continue
			}
			outputs[k] = v
		}
		if len(outputs) == 0 {
			outputs = nil
		}
	}

	return browserTopology{
		Targets: targets,
		Outputs: outputs,
	}
}

// hideOutputs keeps a lab's secret outputs out of the log.
func hideOutputs(outputs map[string]any, sensitive []string) {
	for k, v := range outputs {
		if slices.Contains(sensitive, k) || isSensitiveCredentialKey(k) || containsPrivateKeyPEM(v) {
			applog.HideAny(v)
		}
	}
}

func (t sessionTopology) TargetMap() map[string]driver.TargetEndpoint {
	out := make(map[string]driver.TargetEndpoint, len(t.Targets))
	for _, ep := range t.Targets {
		out[ep.ID] = ep
	}
	return out
}

func (t sessionTopology) TargetByID(id string) (driver.TargetEndpoint, bool) {
	for _, ep := range t.Targets {
		if ep.ID == id {
			return ep, true
		}
	}
	return driver.TargetEndpoint{}, false
}

type liveSession struct {
	pack        *schema.Scenario
	profileSpec schema.ProfileSpec
	driver      driver.Driver
	sessionCtx  driver.SessionContext
	envState    *engine.SessionEnvState
	supervisor  *supervisor.Manager
	timer       *engine.SessionTimer
	topology    sessionTopology
	rendered    *engine.RenderedScenario
	provCancel  context.CancelFunc
	provDone    chan struct{}
	keptAlive   bool

	buildMu  sync.Mutex
	buildLog buildLog
}

// maxBuildLogLines bounds the log lines that a reloaded page gets again.
const maxBuildLogLines = 2000

// buildLog keeps what a page needs to show a running build: the latest state of each step, and the
// last log lines.
type buildLog struct {
	stepOrder []string
	steps     map[string]sseEvent
	lines     []sseEvent
}

func (b *buildLog) addStep(step string, ev sseEvent) {
	if b.steps == nil {
		b.steps = make(map[string]sseEvent)
	}
	if _, seen := b.steps[step]; !seen {
		b.stepOrder = append(b.stepOrder, step)
	}
	b.steps[step] = ev
}

func (b *buildLog) addLine(ev sseEvent) {
	if len(b.lines) >= 2*maxBuildLogLines {
		b.lines = append([]sseEvent(nil), b.lines[len(b.lines)-maxBuildLogLines+1:]...)
	}
	b.lines = append(b.lines, ev)
}

func (b *buildLog) replay() []sseEvent {
	lines := b.lines
	if len(lines) > maxBuildLogLines {
		lines = lines[len(lines)-maxBuildLogLines:]
	}
	out := make([]sseEvent, 0, len(b.stepOrder)+len(lines))
	for _, step := range b.stepOrder {
		out = append(out, b.steps[step])
	}
	return append(out, lines...)
}

type sseEvent struct {
	event string
	data  string
}

// Server serves the embedded Urumi UI and authenticated local control-plane APIs.
type Server struct {
	addr             string
	token            string
	store            *store.Store
	drivers          *driver.Registry
	packMgr          *packmgr.Manager
	packDirs         []string
	stateDir         string
	tools            *toolcache.Cache
	supervisorBinary string
	uiFS             fs.FS
	mux              *http.ServeMux
	ptys             *PTYHub
	proxies          *targetProxyHub

	mu       sync.RWMutex
	port     int
	boundIP  net.IP
	listener net.Listener
	httpSrv  *http.Server
	sessions map[string]*liveSession
	errCh    chan error
	// stopping is closed when the server shuts down, to end the event streams.
	stopping chan struct{}
	stopOnce sync.Once

	subsMu sync.Mutex
	subs   map[string]map[chan sseEvent]struct{}

	bootCodesMu sync.Mutex
	bootCodes   map[string]time.Time

	ptyTicketsMu sync.Mutex
	ptyTickets   map[string]ptyTicketEntry

	finalizeMu   sync.Mutex
	finalizing   map[string]*finalizeRun
	cancelling   map[string]*finalizeRun
	gradeTimeout time.Duration

	defaultCatalogURL string
	catalogAutoSync   bool
	catalogMu         sync.Mutex
	catalogErrs       map[string]string
	catalogSyncing    bool
	catalogTried      time.Time
}

// New constructs a validated Urumi Server configured for loopback-only operation.
func New(cfg Config) (*Server, error) {
	if cfg.Store == nil {
		return nil, errors.New("server store is required")
	}
	if cfg.Drivers == nil {
		cfg.Drivers = driver.NewRegistry()
	}
	validAddr, err := validateLoopbackAddr(cfg.Addr)
	if err != nil {
		return nil, err
	}

	tok := strings.TrimSpace(cfg.Token)
	if tok == "" {
		tok, err = generateToken()
		if err != nil {
			return nil, err
		}
	}

	uiFS := cfg.UIFS
	if uiFS == nil {
		uiFS, err = webui.DistFS()
		if err != nil {
			return nil, fmt.Errorf("load embedded webui: %w", err)
		}
	}

	stateDir := cfg.StateDir
	if stateDir == "" {
		home, _ := os.UserHomeDir()
		if home != "" {
			stateDir = filepath.Join(home, ".urumi", "sessions")
		} else {
			stateDir = filepath.Join(os.TempDir(), "urumi-sessions")
		}
	}
	applog.Failed("repair the session folders' permissions", engine.RepairStateTreePermissions(stateDir))

	mgr := packmgr.New(packmgr.Config{
		Store:          cfg.Store,
		PacksDir:       filepath.Join(filepath.Dir(stateDir), "packs"),
		CurrentVersion: cfg.AppVersion,
	})

	applog.Hide(tok)
	s := &Server{
		addr:              validAddr,
		token:             tok,
		store:             cfg.Store,
		drivers:           cfg.Drivers,
		packMgr:           mgr,
		packDirs:          append([]string(nil), cfg.PackDirs...),
		stateDir:          stateDir,
		tools:             engine.ToolCache(stateDir),
		supervisorBinary:  cfg.SupervisorBinary,
		uiFS:              uiFS,
		mux:               http.NewServeMux(),
		ptys:              NewPTYHub(),
		proxies:           newTargetProxyHub(),
		sessions:          make(map[string]*liveSession),
		subs:              make(map[string]map[chan sseEvent]struct{}),
		defaultCatalogURL: cfg.DefaultCatalogURL,
		catalogAutoSync:   cfg.CatalogAutoSync,
		catalogErrs:       make(map[string]string),
		stopping:          make(chan struct{}),
	}
	s.registerRoutes()
	return s, nil
}

// Token returns the per-launch cryptographic session token.
func (s *Server) Token() string {
	return s.token
}

// Port returns the bound TCP port once Start has succeeded.
func (s *Server) Port() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.port
}

// BoundIP returns the bound loopback IP once Start has succeeded.
func (s *Server) BoundIP() net.IP {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.boundIP
}

// BaseURL returns the bound loopback URL once Start has succeeded.
func (s *Server) BaseURL() string {
	host := "127.0.0.1"
	if ip := s.BoundIP(); ip != nil && ip.To4() == nil {
		host = ip.String()
	}
	return "http://" + net.JoinHostPort(host, strconv.Itoa(s.Port()))
}

// AuthURL returns the tokenized URL fragment for authenticating the UI without cookies.
func (s *Server) AuthURL() string {
	return fmt.Sprintf("%s/#token=%s", s.BaseURL(), s.token)
}

// Handler returns the server HTTP handler.
func (s *Server) Handler() http.Handler {
	return s.withMainServerProtection(s.mux)
}

// Start binds to the loopback address and begins serving HTTP requests in the background.
func (s *Server) Start(ctx context.Context) (string, error) {
	ln, err := net.Listen("tcp", s.addr)
	if err != nil {
		return "", fmt.Errorf("listen %s: %w", s.addr, err)
	}
	tcpAddr, ok := ln.Addr().(*net.TCPAddr)
	if !ok {
		_ = ln.Close()
		return "", errors.New("unexpected listener address type")
	}

	srv := &http.Server{
		Handler:           s.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	s.mu.Lock()
	s.listener = ln
	s.port = tcpAddr.Port
	s.boundIP = tcpAddr.IP
	s.httpSrv = srv
	errCh := make(chan error, 1)
	s.errCh = errCh
	s.mu.Unlock()

	go func() {
		err := srv.Serve(ln)
		if errors.Is(err, http.ErrServerClosed) {
			err = nil
		}
		errCh <- err
	}()

	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = s.Shutdown(shutdownCtx)
	}()

	return s.BaseURL(), nil
}

// Wait waits until the running HTTP server stops and returns any serve error.
func (s *Server) Wait() error {
	s.mu.RLock()
	errCh := s.errCh
	s.mu.RUnlock()
	if errCh == nil {
		return nil
	}
	return <-errCh
}

// Shutdown stops active session timers and gracefully shuts down the HTTP server.
func (s *Server) Shutdown(ctx context.Context) error {
	// An open tab keeps its event stream open for good, and srv.Shutdown would wait for it.
	s.stopOnce.Do(func() { close(s.stopping) })
	s.mu.RLock()
	srv := s.httpSrv
	lives := make([]*liveSession, 0, len(s.sessions))
	for _, ls := range s.sessions {
		lives = append(lives, ls)
	}
	s.mu.RUnlock()

	for _, ls := range lives {
		if ls.timer != nil {
			ls.timer.Stop()
		}
	}
	if s.ptys != nil {
		s.ptys.CloseAll()
	}
	if s.proxies != nil {
		s.proxies.CloseAll()
	}
	if srv == nil {
		return nil
	}
	if err := srv.Shutdown(ctx); err != nil {
		_ = srv.Close()
		return err
	}
	return nil
}

func (s *Server) registerRoutes() {
	s.mux.HandleFunc("GET /api/health", s.withSecurity(false, s.handleHealth))
	s.mux.HandleFunc("POST /api/auth/exchange", s.withSecurity(false, s.handleAuthExchange))
	s.mux.HandleFunc("GET /api/version", s.withSecurity(true, s.handleVersion))
	s.mux.HandleFunc("GET /api/packs", s.withSecurity(true, s.handleListPacks))
	s.mux.HandleFunc("POST /api/packs/install", s.withSecurity(true, s.handleInstallPack))
	s.mux.HandleFunc("POST /api/packs/install-several", s.withSecurity(true, s.handleInstallSeveralPacks))
	s.mux.HandleFunc("DELETE /api/packs/{id}", s.withSecurity(true, s.handleRemovePack))
	s.mux.HandleFunc("POST /api/packs/{id}/update", s.withSecurity(true, s.handleUpdatePack))
	s.mux.HandleFunc("PUT /api/packs/{id}/visibility", s.withSecurity(true, s.handleSetPackVisibility))
	s.mux.HandleFunc("GET /api/packs/{packId}/scenarios/{scenarioId}/preflight", s.withSecurity(true, s.handlePackPreflight))
	s.mux.HandleFunc("GET /api/catalogs", s.withSecurity(true, s.handleListCatalogs))
	s.mux.HandleFunc("POST /api/catalogs", s.withSecurity(true, s.handleSubscribeCatalog))
	s.mux.HandleFunc("POST /api/catalogs/sync", s.withSecurity(true, s.handleSyncCatalogs))
	s.mux.HandleFunc("DELETE /api/catalogs", s.withSecurity(true, s.handleDeleteCatalog))
	s.mux.HandleFunc("GET /api/sessions", s.withSecurity(true, s.handleListSessions))
	s.mux.HandleFunc("POST /api/sessions", s.withSecurity(true, s.handleCreateSession))
	s.mux.HandleFunc("GET /api/sessions/{id}", s.withSecurity(true, s.handleGetSession))
	s.mux.HandleFunc("DELETE /api/sessions/{id}", s.withSecurity(true, s.handleDeleteSession))
	s.mux.HandleFunc("POST /api/sessions/{id}/pause", s.withSecurity(true, s.handlePauseSession))
	s.mux.HandleFunc("POST /api/sessions/{id}/resume", s.withSecurity(true, s.handleResumeSession))
	s.mux.HandleFunc("POST /api/sessions/{id}/submit", s.withSecurity(true, s.handleSubmitSession))
	s.mux.HandleFunc("GET /api/sessions/{id}/report", s.withSecurity(true, s.handleGetSessionReport))
	s.mux.HandleFunc("GET /api/sessions/{id}/report.json", s.withSecurity(true, s.handleExportSessionReport("json")))
	s.mux.HandleFunc("GET /api/sessions/{id}/report.md", s.withSecurity(true, s.handleExportSessionReport("md")))
	s.mux.HandleFunc("GET /api/sessions/{id}/report.pdf", s.withSecurity(true, s.handleExportSessionReport("pdf")))
	s.mux.HandleFunc("POST /api/sessions/{id}/cancel", s.withSecurity(true, s.handleCancelSession))
	s.mux.HandleFunc("PUT /api/sessions/{id}/answers/{qid}", s.withSecurity(true, s.handleUpsertAnswer))
	s.mux.HandleFunc("POST /api/sessions/{id}/questions/{qid}/focus", s.withSecurity(true, s.handleFocusQuestion))
	s.mux.HandleFunc("POST /api/sessions/{id}/questions/{qid}/check", s.withSecurity(true, s.handleCheckQuestion))
	s.mux.HandleFunc("GET /api/sessions/{id}/pictures", s.withSecurity(true, s.handleSessionPicture))
	s.mux.HandleFunc("GET /api/sessions/{id}/events", s.withSecurity(true, s.handleSessionEvents))
	s.mux.HandleFunc("GET /api/sessions/{id}/terminals", s.withSecurity(true, s.handleListTerminals))
	s.mux.HandleFunc("POST /api/sessions/{id}/targets/{target}/terminals", s.withSecurity(true, s.handleCreateTerminal))
	s.mux.HandleFunc("DELETE /api/sessions/{id}/targets/{target}/terminals/{termID}", s.withSecurity(true, s.handleDeleteTerminal))
	s.mux.HandleFunc("GET /api/sessions/{id}/targets/{target}/pty", s.withSecurity(false, s.handlePTYWebSocket))
	s.mux.HandleFunc("POST /api/sessions/{id}/targets/{target}/webtab", s.withSecurity(true, s.handleCreateWebTab))
	s.mux.HandleFunc("POST /api/sessions/{id}/targets/{target}/trust-host-key", s.withSecurity(true, s.handleTrustHostKey))
	s.mux.HandleFunc("GET /api/sessions/{id}/targets/{target}/fs/list", s.withSecurity(true, s.handleFSList))
	s.mux.HandleFunc("GET /api/sessions/{id}/targets/{target}/fs/read", s.withSecurity(true, s.handleFSRead))
	s.mux.HandleFunc("POST /api/sessions/{id}/targets/{target}/fs/write", s.withSecurity(true, s.handleFSWrite))
	s.mux.HandleFunc("PUT /api/sessions/{id}/targets/{target}/fs/write", s.withSecurity(true, s.handleFSWrite))
	s.mux.HandleFunc("POST /api/sessions/{id}/targets/{target}/fs/mkdir", s.withSecurity(true, s.handleFSMkdir))
	s.mux.HandleFunc("POST /api/sessions/{id}/targets/{target}/fs/delete", s.withSecurity(true, s.handleFSDelete))
	s.mux.HandleFunc("POST /api/sessions/{id}/targets/{target}/fs/rename", s.withSecurity(true, s.handleFSRename))
	s.mux.HandleFunc("/", s.withSecurity(false, s.handleSPA))
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"status":  "ok",
		"version": version.Version,
	})
}

func (s *Server) handleVersion(w http.ResponseWriter, _ *http.Request) {
	type versionResp struct {
		version.Info
		Drivers []driver.DriverMetadata `json:"drivers"`
		// Sandbox says whether this computer runs pack commands in the sandbox.
		Sandbox sandbox.Status `json:"sandbox"`
	}
	writeJSON(w, http.StatusOK, versionResp{
		Info:    version.Current(),
		Drivers: s.drivers.List(),
		Sandbox: sandbox.CurrentStatus(),
	})
}

type packSummary struct {
	// ID is the scenario's own ID. A scenario is known by PackID and ID together.
	ID string `json:"id"`
	// PackID is the pack the scenario belongs to: an installed pack, the nearest kind: Pack above it, or else the
	// scenario itself. PackTitle is empty when the scenario is its own pack.
	PackID         string                  `json:"packId"`
	PackTitle      string                  `json:"packTitle,omitempty"`
	PackVersion    string                  `json:"packVersion,omitempty"`
	Title          string                  `json:"title"`
	Version        string                  `json:"version"`
	MinAppVersion  string                  `json:"minAppVersion,omitempty"`
	Difficulty     string                  `json:"difficulty,omitempty"`
	Authors        []schema.Author         `json:"authors,omitempty"`
	License        string                  `json:"license,omitempty"`
	Tags           []string                `json:"tags,omitempty"`
	Summary        string                  `json:"summary,omitempty"`
	Rules          []string                `json:"rules,omitempty"`
	References     []schema.Reference      `json:"references,omitempty"`
	Settings       schema.Settings         `json:"settings"`
	Domains        []schema.Domain         `json:"domains"`
	DomainWeights  map[string]float64      `json:"domainWeights,omitempty"`
	DefaultProfile string                  `json:"defaultProfile"`
	Profiles       map[string]profileBrief `json:"profiles"`
	QuestionCount  int                     `json:"questionCount"`
	Path           string                  `json:"path"`
	SourceType     string                  `json:"sourceType"`
	// LockedReason says why the scenario can't be started yet: it is locked in every collection that lists it.
	LockedReason string `json:"lockedReason,omitempty"`
	// Hidden is true when this scenario is hidden in the Library (individually or via its pack).
	Hidden bool `json:"hidden,omitempty"`
	// PackHidden is true when the whole pack containing this scenario is hidden in the Library.
	PackHidden bool `json:"packHidden,omitempty"`
}

type profileBrief struct {
	Driver      string   `json:"driver"`
	TargetIDs   []string `json:"targetIds"`
	CostWarning string   `json:"costWarning,omitempty"`
	// Review is what the scenario does on this computer with this profile, and how contained it is.
	Review pack.HostReview `json:"review"`
}

// packProblem is a pack that Urumi knows about but could not load, so the Library can say why.
type packProblem struct {
	// ID is the installed pack's ID. It is empty for a folder found with --pack-dir.
	ID         string `json:"id,omitempty"`
	Title      string `json:"title,omitempty"`
	Path       string `json:"path"`
	SourceType string `json:"sourceType"`
	// Installed says whether Remove and Update work on this pack.
	Installed bool   `json:"installed"`
	Reason    string `json:"reason"`
}

// scenarioKey identifies a scenario: its pack and its own ID together.
type scenarioKey struct {
	Pack, Scenario string
}

// scenarioRef is where a discovered scenario is, and the pack it belongs to.
type scenarioRef struct {
	Dir         string
	PackTitle   string
	PackVersion string
}

// packDiscovery is every scenario Urumi found: the ones that load, and the ones that don't.
type packDiscovery struct {
	packs       []packSummary
	byKey       map[scenarioKey]scenarioRef
	problems    []packProblem
	collections []collectionRef
}

func (s *Server) discoverPacks(ctx context.Context) ([]packSummary, map[scenarioKey]scenarioRef, error) {
	d, err := s.discoverAllPacks(ctx)
	if err != nil {
		return nil, nil, err
	}
	return d.packs, d.byKey, nil
}

// packOf is the pack a scenario folder belongs to: an installed pack's ID, or the nearest kind: Pack between the
// folder and root. Without one, the scenario is its own pack, and the ID is empty.
type packOf struct {
	ID, Title, Version string
}

func nearestPack(dir, root string) packOf {
	for d := dir; ; d = filepath.Dir(d) {
		if pack.IsPack(d) {
			if p, err := pack.LoadPack(d); err == nil {
				return packOf{ID: p.Metadata.ID, Title: p.Metadata.Title, Version: p.Metadata.Version}
			}
		}
		if d == root || filepath.Dir(d) == d {
			return packOf{}
		}
	}
}

func (s *Server) discoverAllPacks(ctx context.Context) (packDiscovery, error) {
	seenPaths := make(map[string]struct{})
	byKey := make(map[scenarioKey]scenarioRef)
	var out []packSummary
	var problems []packProblem
	var collections []collectionRef
	seenCollections := map[string]bool{}

	addProblem := func(dir, sourceType string, rec *store.InstalledPackRecord, reason string) {
		prob := packProblem{Path: dir, SourceType: sourceType, Reason: reason}
		if rec != nil {
			prob.ID = rec.ID
			prob.Title = rec.Title
			prob.Installed = true
		}
		problems = append(problems, prob)
	}

	addScenario := func(dir, sourceType string, owner packOf, rec *store.InstalledPackRecord) {
		absDir, err := filepath.Abs(dir)
		if err != nil {
			return
		}
		if _, dup := seenPaths[absDir]; dup {
			return
		}
		seenPaths[absDir] = struct{}{}
		p, err := pack.Load(absDir)
		if err != nil {
			addProblem(absDir, sourceType, rec, loadProblemReason(err, absDir))
			return
		}
		if owner.ID == "" || owner.ID == p.Metadata.ID {
			// The scenario is its own pack.
			owner = packOf{ID: p.Metadata.ID, Version: p.Metadata.Version}
		}
		key := scenarioKey{Pack: owner.ID, Scenario: p.Metadata.ID}
		if _, taken := byKey[key]; taken {
			addProblem(absDir, sourceType, rec, fmt.Sprintf("Another scenario in the pack %q already has the ID %q, so this one is left out.", owner.ID, p.Metadata.ID))
			return
		}
		byKey[key] = scenarioRef{Dir: absDir, PackTitle: owner.Title, PackVersion: owner.Version}
		sum := summarizePack(p, absDir, sourceType)
		sum.PackID, sum.PackTitle, sum.PackVersion = owner.ID, owner.Title, owner.Version
		out = append(out, sum)
	}

	// addFolder adds the scenarios in a folder that is a scenario, a pack, or holds scenarios and packs below it.
	// Folders that look like scenarios but can't be read as one, such as ones with the old exam.yaml, are reported.
	addFolder := func(root, sourceType string, rec *store.InstalledPackRecord) {
		absRoot, err := filepath.Abs(root)
		if err != nil {
			return
		}
		var installed packOf
		if rec != nil {
			installed = packOf{ID: rec.ID, Title: rec.Title, Version: rec.Version}
		}
		h, headerErr := pack.ReadHeader(absRoot)
		_, statErr := os.Stat(absRoot)
		oneScenario := headerErr == nil && h.Kind == pack.KindScenario
		unreadable := headerErr != nil && !errors.Is(headerErr, pack.ErrNoManifest)
		gone := rec != nil && statErr != nil
		if oneScenario || unreadable || gone {
			// addScenario loads the folder, or says why it can't.
			addScenario(absRoot, sourceType, installed, rec)
			return
		}
		found := pack.FindScenarios(absRoot)
		for _, sub := range found.Scenarios {
			dir := filepath.Join(absRoot, sub)
			owner := installed
			if rec == nil {
				owner = nearestPack(dir, absRoot)
			}
			addScenario(dir, sourceType, owner, rec)
		}
		for _, prob := range found.Problems {
			dir := filepath.Join(absRoot, prob.Subpath)
			if _, dup := seenPaths[dir]; dup {
				continue
			}
			seenPaths[dir] = struct{}{}
			addProblem(dir, sourceType, rec, loadProblemReason(prob.Err, dir))
		}
		addCollections(absRoot, found.Collections, installed, seenCollections, &collections)
	}

	for _, root := range s.packDirs {
		if root != "" {
			addFolder(root, "local", nil)
		}
	}

	if installed, err := s.store.ListInstalledPacks(ctx); err == nil {
		for i := range installed {
			rec := installed[i]
			if rec.LocalPath != "" {
				src := rec.SourceType
				if src == "" {
					src = "installed"
				}
				addFolder(rec.LocalPath, src, &rec)
			}
		}
	}

	return packDiscovery{packs: out, byKey: byKey, problems: problems, collections: collections}, nil
}

// loadProblemReason turns a load error into a sentence for the Library. The Library shows the folder next to it, so
// the folder is left out of the reason.
func loadProblemReason(err error, dir string) string {
	if errors.Is(err, fs.ErrNotExist) {
		return "The pack's folder or its manifest is missing. It may have been moved or deleted."
	}
	return strings.ReplaceAll(err.Error(), dir+string(filepath.Separator), "")
}

func summarizePack(p *schema.Scenario, absDir, sourceType string) packSummary {
	profiles := make(map[string]profileBrief, len(p.Infrastructure.Profiles))
	costWarn := ""
	if p.Settings.Preflight != nil {
		costWarn = p.Settings.Preflight.CostWarning
	}
	for name, prof := range p.Infrastructure.Profiles {
		ids := make([]string, 0, len(prof.Targets))
		for _, t := range prof.Targets {
			ids = append(ids, t.ID)
		}
		profiles[name] = profileBrief{
			Driver:      prof.Driver,
			TargetIDs:   ids,
			CostWarning: costWarn,
			Review:      pack.Review(absDir, p, name, sandbox.Enabled()),
		}
	}
	domainWeights := make(map[string]float64, len(p.Domains))
	for _, q := range p.Questions {
		domainWeights[q.Domain] += q.Weight
	}
	return packSummary{
		ID:             p.Metadata.ID,
		Title:          p.Metadata.Title,
		Version:        p.Metadata.Version,
		MinAppVersion:  p.Metadata.MinAppVersion,
		Difficulty:     p.Metadata.Difficulty,
		Authors:        p.Metadata.Authors,
		License:        p.Metadata.License,
		Tags:           p.Metadata.Tags,
		Summary:        p.Metadata.Summary,
		Rules:          p.Metadata.Rules,
		References:     p.Metadata.References,
		Settings:       p.Settings,
		Domains:        p.Domains,
		DomainWeights:  domainWeights,
		DefaultProfile: p.Infrastructure.DefaultProfile,
		Profiles:       profiles,
		QuestionCount:  len(p.Questions),
		Path:           absDir,
		SourceType:     sourceType,
	}
}

func (s *Server) handleListPacks(w http.ResponseWriter, r *http.Request) {
	d, err := s.discoverAllPacks(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	packs, problems := d.packs, d.problems
	if packs == nil {
		packs = []packSummary{}
	}
	if problems == nil {
		problems = []packProblem{}
	}
	collections, locked := s.collectionsAndLocks(r.Context(), d)
	hiddenByPack, err := s.store.ListHiddenItems(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	for i := range packs {
		packs[i].LockedReason = locked[scenarioKey{Pack: packs[i].PackID, Scenario: packs[i].ID}]
		if hiddenItems := hiddenByPack[packs[i].PackID]; len(hiddenItems) > 0 {
			packs[i].PackHidden = hiddenItems[""]
			packs[i].Hidden = packs[i].PackHidden || hiddenItems[packs[i].ID]
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"packs": packs, "problems": problems, "collections": collections})
}

func (s *Server) handlePackPreflight(w http.ResponseWriter, r *http.Request) {
	key := scenarioKey{Pack: r.PathValue("packId"), Scenario: r.PathValue("scenarioId")}
	_, byKey, err := s.discoverPacks(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	ref, ok := byKey[key]
	if !ok {
		writeError(w, http.StatusNotFound, "scenario not found")
		return
	}
	packDir := ref.Dir
	p, err := pack.Load(packDir)
	if err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("load pack: %v", err))
		return
	}

	profileName := strings.TrimSpace(r.URL.Query().Get("profile"))
	if profileName == "" {
		profileName = p.Infrastructure.DefaultProfile
	}
	profSpec, ok := p.Infrastructure.Profiles[profileName]
	if !ok {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("unknown profile %q", profileName))
		return
	}

	var checks []driver.PreflightResult
	if p.Metadata.MinAppVersion != "" {
		if verErr := s.packMgr.CheckMinAppVersion(p.Metadata.MinAppVersion); verErr != nil {
			checks = append(checks, driver.PreflightResult{
				Name:    "urumi.minAppVersion",
				OK:      false,
				Message: verErr.Error(),
				FixHint: "brew upgrade urumi # or download the latest release",
			})
		} else {
			checks = append(checks, driver.PreflightResult{
				Name:    "urumi.minAppVersion",
				OK:      true,
				Message: fmt.Sprintf("Urumi satisfies minAppVersion >= %s", p.Metadata.MinAppVersion),
			})
		}
	}

	drv, ok := s.drivers.Get(profSpec.Driver)
	if !ok {
		checks = append(checks, driver.PreflightResult{
			Name:    "driver." + profSpec.Driver,
			OK:      false,
			Message: fmt.Sprintf("driver %q is not registered", profSpec.Driver),
			FixHint: fmt.Sprintf("Install urumi-driver-%s in ~/.urumi/plugins or PATH", profSpec.Driver),
		})
	} else {
		drvChecks, err := engine.RunPreflight(r.Context(), drv, driver.DriverConfig{
			Driver:        profSpec.Driver,
			Config:        profSpec.Config,
			Targets:       profSpec.Targets,
			OutputMapping: profSpec.OutputMapping,
			Preflight:     p.Settings.Preflight,
		}, packDir, s.stateDir, profSpec, s.tools)
		if err != nil {
			checks = append(checks, driver.PreflightResult{
				Name:    "driver." + profSpec.Driver,
				OK:      false,
				Message: err.Error(),
			})
		}
		checks = append(checks, drvChecks...)
	}

	ready := true
	for _, c := range checks {
		if !c.OK {
			ready = false
			break
		}
	}
	if checks == nil {
		checks = []driver.PreflightResult{}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ready":   ready,
		"profile": profileName,
		"checks":  checks,
	})
}

var nonSlugChars = regexp.MustCompile(`[^a-zA-Z0-9._-]+`)

func (s *Server) handleInstallPack(w http.ResponseWriter, r *http.Request) {
	var req packmgr.AddOptions
	if err := decodeJSONBody(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	rec, err := s.packMgr.Add(r.Context(), req)
	if err != nil {
		writePackError(w, err)
		return
	}
	// The answer is the first scenario of what was installed, as the Library lists it.
	if first, ok := s.firstScenarioOf(r.Context(), rec.ID); ok {
		writeJSON(w, http.StatusCreated, first)
		return
	}
	writeError(w, http.StatusInternalServerError, fmt.Sprintf("%s was installed, but it has no scenario that loads", rec.ID))
}

// firstScenarioOf returns the first scenario of a pack, as the Library lists it.
func (s *Server) firstScenarioOf(ctx context.Context, packID string) (packSummary, bool) {
	packs, _, err := s.discoverPacks(ctx)
	if err != nil {
		return packSummary{}, false
	}
	for _, p := range packs {
		if p.PackID == packID {
			return p, true
		}
	}
	return packSummary{}, false
}

// handleInstallSeveralPacks installs the scenarios that the user picked from a several_packs answer.
func (s *Server) handleInstallSeveralPacks(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Source   string   `json:"source"`
		Commit   string   `json:"commit"`
		Subpaths []string `json:"subpaths"`
	}
	if err := decodeJSONBody(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	added, err := s.packMgr.AddSeveral(r.Context(), req.Source, req.Commit, req.Subpaths)
	if err != nil {
		writePackError(w, err)
		return
	}
	type result struct {
		Subpath string `json:"subpath"`
		ID      string `json:"id,omitempty"`
		Error   string `json:"error,omitempty"`
	}
	results := make([]result, len(added))
	for i, a := range added {
		results[i].Subpath = a.Subpath
		if a.Err != nil {
			results[i].Error = a.Err.Error()
		} else {
			results[i].ID = a.Record.ID
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": results})
}

func (s *Server) handleRemovePack(w http.ResponseWriter, r *http.Request) {
	packID := r.PathValue("id")
	if err := s.packMgr.Remove(r.Context(), packID); err != nil {
		writePackError(w, err)
		return
	}
	_ = s.store.ClearPackHiddenItems(r.Context(), packID)
	writeJSON(w, http.StatusOK, map[string]any{"removed": packID})
}

func (s *Server) handleSetPackVisibility(w http.ResponseWriter, r *http.Request) {
	packID := strings.TrimSpace(r.PathValue("id"))
	if packID == "" {
		writeError(w, http.StatusBadRequest, "pack ID is required")
		return
	}
	var req struct {
		ScenarioID string `json:"scenarioId"`
		Hidden     bool   `json:"hidden"`
	}
	if err := decodeJSONBody(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	req.ScenarioID = strings.TrimSpace(req.ScenarioID)
	if req.Hidden {
		packs, byKey, err := s.discoverPacks(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if req.ScenarioID != "" {
			if _, ok := byKey[scenarioKey{Pack: packID, Scenario: req.ScenarioID}]; !ok {
				writeError(w, http.StatusNotFound, "scenario not found")
				return
			}
		} else {
			found := false
			for _, p := range packs {
				if p.PackID == packID {
					found = true
					break
				}
			}
			if !found {
				writeError(w, http.StatusNotFound, "pack not found")
				return
			}
		}
	}
	if err := s.store.SetPackItemHidden(r.Context(), packID, req.ScenarioID, req.Hidden); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"packId":     packID,
		"scenarioId": req.ScenarioID,
		"hidden":     req.Hidden,
	})
}

func (s *Server) handleUpdatePack(w http.ResponseWriter, r *http.Request) {
	var req struct {
		// ApproveCommit is the commit whose changed files the user has seen and accepted.
		ApproveCommit string `json:"approveCommit"`
	}
	if err := decodeJSONBodyOptional(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	updated, err := s.packMgr.Update(r.Context(), packmgr.UpdateOptions{
		PackID: r.PathValue("id"),
		Approve: func(_ store.InstalledPackRecord, commit string, _ []string) bool {
			return commit == req.ApproveCommit
		},
	})
	if err != nil {
		writePackError(w, err)
		return
	}
	if len(updated) == 0 {
		writeError(w, http.StatusNotFound, "pack not found")
		return
	}
	if first, ok := s.firstScenarioOf(r.Context(), updated[0].ID); ok {
		writeJSON(w, http.StatusOK, first)
		return
	}
	writeJSON(w, http.StatusOK, updated[0])
}

func (s *Server) handleListCatalogs(w http.ResponseWriter, r *http.Request) {
	s.ensureDefaultCatalog(r.Context())
	catalogs, entries, err := s.packMgr.ListCatalogs(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.syncStaleCatalogs(catalogs)
	catalogs = s.withSyncErrors(catalogs)
	if catalogs == nil {
		catalogs = []packmgr.CatalogSummary{}
	}
	if entries == nil {
		entries = []packmgr.CatalogPackEntry{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"catalogs": catalogs,
		"entries":  entries,
	})
}

func (s *Server) handleSubscribeCatalog(w http.ResponseWriter, r *http.Request) {
	var req struct {
		URL string `json:"url"`
	}
	if err := decodeJSONBody(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	summary, err := s.packMgr.SubscribeCatalog(r.Context(), req.URL)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, summary)
}

// handleSyncCatalogs downloads every catalog again. One that fails, such as when offline, doesn't stop the others:
// it keeps its last download and its error.
func (s *Server) handleSyncCatalogs(w http.ResponseWriter, r *http.Request) {
	before, _, err := s.packMgr.ListCatalogs(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	for _, c := range before {
		s.syncOne(r.Context(), c.URL)
	}
	catalogs, entries, err := s.packMgr.ListCatalogs(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	catalogs = s.withSyncErrors(catalogs)
	synced := make([]packmgr.CatalogSummary, 0, len(catalogs))
	for _, c := range catalogs {
		if c.SyncError == "" {
			synced = append(synced, c)
		}
	}
	if catalogs == nil {
		catalogs = []packmgr.CatalogSummary{}
	}
	if entries == nil {
		entries = []packmgr.CatalogPackEntry{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"synced":   synced,
		"catalogs": catalogs,
		"entries":  entries,
	})
}

func (s *Server) handleDeleteCatalog(w http.ResponseWriter, r *http.Request) {
	urlParam := strings.TrimSpace(r.URL.Query().Get("url"))
	if urlParam == "" {
		writeError(w, http.StatusBadRequest, "url query parameter is required")
		return
	}
	if err := s.packMgr.UnsubscribeCatalog(r.Context(), urlParam); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "catalog subscription not found")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.catalogMu.Lock()
	delete(s.catalogErrs, urlParam)
	s.catalogMu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"removed": urlParam})
}

type sessionReportSummary struct {
	SchemaVersion string  `json:"schemaVersion,omitempty"`
	Passed        bool    `json:"passed"`
	Incomplete    bool    `json:"incomplete,omitempty"`
	ErrorCount    int     `json:"errorCount,omitempty"`
	Score         float64 `json:"score"`
	MaxScore      float64 `json:"maxScore"`
	Percentage    float64 `json:"percentage"`
	CreatedAt     string  `json:"createdAt,omitempty"`
}

type sessionListItem struct {
	store.SessionRecord
	Report *sessionReportSummary `json:"report,omitempty"`
	// Interrupted marks a session that did not finish and whose lab may still exist: no process runs it any more, or
	// it could not be graded.
	Interrupted bool `json:"interrupted,omitempty"`
	// Running marks a session this process is building or running, which a page can go back to.
	Running bool `json:"running,omitempty"`
}

func (s *Server) handleListSessions(w http.ResponseWriter, r *http.Request) {
	sessions, err := s.store.ListSessions(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	reports, err := s.store.ListReports(r.Context())
	if err != nil {
		reports = map[string]store.ReportRecord{}
	}
	items := make([]sessionListItem, 0, len(sessions))
	for _, rec := range sessions {
		var rep *store.ReportRecord
		if found, ok := reports[rec.ID]; ok {
			rep = &found
		}
		items = append(items, s.sessionItem(rec, rep))
	}
	writeJSON(w, http.StatusOK, map[string]any{"sessions": items})
}

// sessionItem describes a session to the browser. rep is nil when it has no report.
func (s *Server) sessionItem(rec store.SessionRecord, rep *store.ReportRecord) sessionListItem {
	item := sessionListItem{
		SessionRecord: rec,
		Interrupted:   s.isInterrupted(&rec) || s.gradingFailed(&rec),
		Running:       s.isRunningHere(&rec),
	}
	if rep == nil {
		return item
	}
	summary := &sessionReportSummary{
		SchemaVersion: rep.SchemaVersion,
		Passed:        rep.Passed,
		Score:         rep.Score,
		MaxScore:      rep.MaxScore,
		Percentage:    rep.Percentage,
		CreatedAt:     rep.CreatedAt.UTC().Format(time.RFC3339),
	}
	if decoded, err := grader.DecodeReport([]byte(rep.ReportJSON)); rep.ReportJSON != "" && err == nil {
		summary.Incomplete = decoded.IsIncomplete()
		summary.ErrorCount = decoded.EffectiveErrorCount()
		if summary.Incomplete {
			summary.Passed = false
		}
	}
	item.Report = summary
	return item
}

// gradingFailed reports whether grading ended in an error and nobody has submitted the session again.
func (s *Server) gradingFailed(rec *store.SessionRecord) bool {
	return rec.State == string(engine.StateGrading) && rec.ErrorMessage != "" &&
		s.finalizeInProgress(rec.ID) == nil && !engine.OwnedElsewhere(rec)
}

// isRunningHere reports whether this process is building or running the session, before it is submitted.
func (s *Server) isRunningHere(rec *store.SessionRecord) bool {
	switch engine.SessionState(rec.State) {
	case engine.StatePreflight, engine.StateProvisioning, engine.StateActive, engine.StatePaused:
	default:
		return false
	}
	if s.finalizeInProgress(rec.ID) != nil {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.sessions[rec.ID] != nil
}

func (s *Server) isInterrupted(rec *store.SessionRecord) bool {
	switch state := engine.SessionState(rec.State); {
	case state == engine.StateOrphaned:
	case state == engine.StatePreflight || !engine.IsUnfinished(state):
		return false
	case s.finalizeInProgress(rec.ID) != nil || engine.OwnedElsewhere(rec):
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.sessions[rec.ID] == nil
}

func (s *Server) loadPersistedReport(ctx context.Context, sessionID string) (*grader.Report, int, error) {
	rec, err := s.store.GetReport(ctx, sessionID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, http.StatusNotFound, errors.New("report not found")
		}
		return nil, http.StatusInternalServerError, err
	}

	parsed, err := grader.DecodeReport([]byte(rec.ReportJSON))
	if err != nil {
		return nil, http.StatusInternalServerError, fmt.Errorf("decode persisted report: %w", err)
	}
	return &parsed, http.StatusOK, nil
}

func (s *Server) handleGetSessionReport(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	rep, status, err := s.loadPersistedReport(r.Context(), id)
	if err != nil {
		writeError(w, status, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, rep)
}

func (s *Server) handleExportSessionReport(format string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		rep, status, err := s.loadPersistedReport(r.Context(), id)
		if err != nil {
			writeError(w, status, err.Error())
			return
		}

		var data []byte
		var contentType, ext string
		switch format {
		case "json":
			data, err = report.ExportJSON(rep)
			contentType = "application/json"
			ext = "json"
		case "md":
			data, err = report.ExportMarkdown(rep)
			contentType = "text/markdown; charset=utf-8"
			ext = "md"
		case "pdf":
			data, err = report.ExportPDF(rep)
			contentType = "application/pdf"
			ext = "pdf"
		default:
			writeError(w, http.StatusBadRequest, "unsupported report format")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}

		safeID := nonSlugChars.ReplaceAllString(id, "-")
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="urumi-report-%s.%s"`, safeID, ext))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(data)
	}
}

type createSessionRequest struct {
	PackID string `json:"packId"`
	// ScenarioID is the scenario in the pack. It defaults to the pack's ID, for a scenario that is its own pack.
	ScenarioID string `json:"scenarioId"`
	Profile    string `json:"profile"`
	Mode       string `json:"mode"`
	Async      bool   `json:"async"`
	// TrustSource says that the user agreed to run packs from this pack's source, and to what the profile
	// asks for beyond the sandbox's defaults.
	TrustSource bool `json:"trustSource"`
	// AllowUnsandboxed says that the user confirmed a second time that the scenario may turn the sandbox off.
	AllowUnsandboxed bool `json:"allowUnsandboxed"`
}

func (s *Server) handleCreateSession(w http.ResponseWriter, r *http.Request) {
	var req createSessionRequest
	if err := decodeJSONBody(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	packID := strings.TrimSpace(req.PackID)
	if packID == "" {
		writeError(w, http.StatusBadRequest, "packId is required")
		return
	}
	scenarioID := strings.TrimSpace(req.ScenarioID)
	if scenarioID == "" {
		scenarioID = packID
	}
	d, err := s.discoverAllPacks(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	ref, ok := d.byKey[scenarioKey{Pack: packID, Scenario: scenarioID}]
	if !ok {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("there is no scenario %q in the pack %q", scenarioID, packID))
		return
	}
	if _, locked := s.collectionsAndLocks(r.Context(), d); locked[scenarioKey{Pack: packID, Scenario: scenarioID}] != "" {
		writeJSON(w, http.StatusConflict, map[string]any{
			"error": "This scenario is locked. " + locked[scenarioKey{Pack: packID, Scenario: scenarioID}],
			"code":  "locked",
		})
		return
	}
	absPackDir, err := filepath.Abs(ref.Dir)
	if err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("resolve packDir: %v", err))
		return
	}

	p, err := pack.Load(absPackDir)
	if err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("load pack: %v", err))
		return
	}
	if verErr := s.packMgr.CheckMinAppVersion(p.Metadata.MinAppVersion); verErr != nil {
		writeError(w, http.StatusUnprocessableEntity, verErr.Error())
		return
	}

	profileName := strings.TrimSpace(req.Profile)
	if profileName == "" {
		profileName = p.Infrastructure.DefaultProfile
	}
	profSpec, ok := p.Infrastructure.Profiles[profileName]
	if !ok {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("unknown profile %q", profileName))
		return
	}

	drv, ok := s.drivers.Get(profSpec.Driver)
	if !ok {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("driver %q is not registered", profSpec.Driver))
		return
	}
	if capErr := engine.CheckDriverEnvCapability(r.Context(), drv, profSpec.Env); capErr != nil {
		writeError(w, http.StatusUnprocessableEntity, capErr.Error())
		return
	}

	mode := strings.TrimSpace(req.Mode)
	if mode == "" {
		if p.Settings.Modes.Practice != nil && p.Settings.Modes.Practice.Enabled {
			mode = store.ModePractice
		} else {
			mode = store.ModeStrict
		}
	}
	if mode != store.ModeStrict && mode != store.ModePractice {
		writeError(w, http.StatusBadRequest, "mode must be 'strict' or 'practice'")
		return
	}

	dur, err := time.ParseDuration(p.Settings.Duration)
	if err != nil || dur <= 0 {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid duration %q", p.Settings.Duration))
		return
	}
	// Nothing from a pack may run before this point.
	review := pack.Review(absPackDir, p, profileName, sandbox.Enabled())
	if review.Why == pack.WhySandbox {
		if err := sandbox.CheckStart(); err != nil {
			writeJSON(w, http.StatusConflict, map[string]any{"error": err.Error() + ".", "code": "sandbox_unavailable"})
			return
		}
	}
	if !s.requireTrust(w, r, req, absPackDir, p.Metadata.ID, profileName, review) {
		return
	}
	perms, err := sandbox.PermissionsOf(profSpec.Sandbox)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	perms.Checks = &review.Checks
	packHash, err := pack.ContentHash(absPackDir)
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("read the pack's files: %v", err))
		return
	}

	maxBreaks := 0
	breakDurSec := 0
	if mode == store.ModeStrict && p.Settings.Modes.Strict != nil && p.Settings.Modes.Strict.AllowPause {
		maxBreaks = p.Settings.Modes.Strict.MaxBreaks
		if p.Settings.Modes.Strict.MaxBreakDuration != "" {
			if bd, err := time.ParseDuration(p.Settings.Modes.Strict.MaxBreakDuration); err == nil && bd > 0 {
				breakDurSec = int(bd.Seconds())
			}
		}
	}

	sessionID, err := newSessionID()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	sessionStateDir := filepath.Join(s.stateDir, sessionID)
	// The session keeps the permissions the person agreed to, even if the pack changes while it runs.
	if err := sandbox.Record(sessionStateDir, perms); err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("record the session's sandbox permissions: %v", err))
		return
	}
	envState, err := engine.PrepareSessionEnvPass1(sessionStateDir, sessionID, p.Metadata.ID, absPackDir, profileName, p.Settings.Duration, profSpec)
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, fmt.Sprintf("prepare session environment: %v", err))
		return
	}

	rec := &store.SessionRecord{
		ID:                    sessionID,
		PackID:                packID,
		PackVersion:           ref.PackVersion,
		ScenarioID:            p.Metadata.ID,
		ScenarioVersion:       p.Metadata.Version,
		PackDir:               absPackDir,
		PackHash:              packHash,
		Profile:               profileName,
		Driver:                profSpec.Driver,
		Mode:                  mode,
		State:                 string(engine.StatePreflight),
		DurationSeconds:       int(dur.Seconds()),
		RemainingSeconds:      int(dur.Seconds()),
		MaxBreaks:             maxBreaks,
		BreakRemainingSeconds: breakDurSec,
		TopologyJSON:          "{}",
	}
	rec.OwnerPID, rec.OwnerStartTime = engine.CurrentOwner()
	if err := s.store.CreateSession(r.Context(), rec); err != nil {
		applog.Failed("remove the session's folders", engine.RemoveSessionDirs(sessionStateDir), "session", sessionID)
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	slog.Info("session created", "session", sessionID, "pack", packID, "version", rec.PackVersion, "scenario", rec.ScenarioID,
		"profile", profileName, "driver", rec.Driver, "mode", rec.Mode)

	sessCtx := driver.SessionContext{
		SessionID:  sessionID,
		PackID:     packID,
		ScenarioID: p.Metadata.ID,
		PackDir:    absPackDir,
		Profile:    profileName,
		StateDir:   sessionStateDir,
		Env:        envState.HostEnv,
		CleanEnv:   envState.CleanEnv,
	}
	drvCfg := driver.DriverConfig{
		Driver:        profSpec.Driver,
		Config:        profSpec.Config,
		Targets:       profSpec.Targets,
		OutputMapping: profSpec.OutputMapping,
		Preflight:     p.Settings.Preflight,
	}

	ls := &liveSession{
		pack:        p,
		profileSpec: profSpec,
		driver:      drv,
		sessionCtx:  sessCtx,
		envState:    envState,
	}
	s.mu.Lock()
	s.sessions[sessionID] = ls
	s.mu.Unlock()

	if req.Async {
		provCtx, provCancel := context.WithCancel(context.Background())
		provDone := make(chan struct{})
		s.mu.Lock()
		ls.provCancel = provCancel
		ls.provDone = provDone
		s.mu.Unlock()
		go func() {
			defer close(provDone)
			defer provCancel()
			defer applog.Recover("build a lab", "session", sessionID)
			_ = s.provisionSession(provCtx, sessionID, profileName, drvCfg, ls, breakDurSec)
		}()
		detail, err := s.buildSessionDetail(r.Context(), sessionID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusAccepted, detail)
		return
	}

	if err := s.provisionSession(r.Context(), sessionID, profileName, drvCfg, ls, breakDurSec); err != nil {
		detail, _ := s.buildSessionDetail(r.Context(), sessionID)
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{
			"error":   err.Error(),
			"session": detail,
		})
		return
	}

	detail, err := s.buildSessionDetail(r.Context(), sessionID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, detail)
}

func (s *Server) emitBuildStep(sessionID string, ls *liveSession, step, status, msg string) {
	payload := map[string]any{
		"sessionId": sessionID,
		"step":      step,
		"status":    status,
	}
	slog.Debug("build step", "session", sessionID, "step", step, "status", status)
	if msg != "" {
		payload["message"] = msg
	}
	s.recordBuildEvent(ls, sessionID, "step", step, payload)
}

func (s *Server) recordBuildEvent(ls *liveSession, sessionID, event, step string, payload any) {
	data, err := json.Marshal(payload)
	if err != nil {
		return
	}
	ev := sseEvent{event: event, data: string(data)}
	if ls != nil {
		ls.buildMu.Lock()
		if step != "" {
			ls.buildLog.addStep(step, ev)
		} else {
			ls.buildLog.addLine(ev)
		}
		ls.buildMu.Unlock()
	}
	s.broadcastRaw(sessionID, ev)
}

// failedLabTeardownTimeout is long because a partly applied Terraform stack can take minutes to destroy.
const failedLabTeardownTimeout = 20 * time.Minute

// teardownFailedLab removes whatever a failed or cancelled build created. Stop hooks may depend on
// setup that never happened, so their failures are only logged.
func (s *Server) teardownFailedLab(ctx context.Context, rec *store.SessionRecord, ls *liveSession, outputs map[string]any, targets map[string]driver.TargetEndpoint, log driver.LogSink) error {
	ctx, cancel := context.WithTimeout(ctx, failedLabTeardownTimeout)
	defer cancel()
	log("[cleanup] removing the unfinished lab")
	opts, err := s.buildTeardownOptions(rec, ls, log, true)
	if err != nil {
		return err
	}
	opts.WarnOnlyOnPostStop = true
	opts.Outputs = outputs
	opts.Targets = targets
	if ls.envState != nil {
		opts.HookVars = maps.Clone(ls.envState.Vars)
	}
	if err := engine.TeardownLab(ctx, opts); err != nil {
		return err
	}
	if opts.SessionCtx.StateDir != "" {
		applog.Failed("remove the session's folders", engine.RemoveSessionDirs(opts.SessionCtx.StateDir), "session", opts.SessionCtx.SessionID)
	}
	return nil
}

// getTools downloads the tools the lab uses that the computer has no good enough copy of, lets the
// session's commands run them, and puts them first on PATH.
func (s *Server) getTools(ctx context.Context, sessionID string, ls *liveSession, logSink func(string)) error {
	s.emitBuildStep(sessionID, ls, "tools", "active", "Checking the lab's tools")
	plans := engine.PlanTools(ctx, ls.profileSpec, s.tools)
	var lastMsg string
	var lastAt time.Time
	progress := func(name string, done, total int64) {
		msg := fmt.Sprintf("Downloading %s: %s of %s", name, toolcache.FormatSize(done), toolcache.FormatSize(total))
		if msg == lastMsg || (done < total && time.Since(lastAt) < 250*time.Millisecond) {
			return
		}
		lastMsg, lastAt = msg, time.Now()
		s.emitBuildStep(sessionID, ls, "tools", "active", msg)
	}
	for _, line := range engine.DescribeToolPlans(plans) {
		logSink("[tools] " + line)
	}
	dirs, err := engine.FetchTools(ctx, plans, s.tools, progress)
	if err != nil {
		return err
	}
	if err := sandbox.RecordTools(ls.sessionCtx.StateDir, dirs); err != nil {
		return fmt.Errorf("let the lab run its tools: %w", err)
	}
	engine.ApplyToolDirs(ls.envState, dirs)
	if ls.envState != nil {
		ls.sessionCtx.Env = ls.envState.HostEnv
	}
	s.emitBuildStep(sessionID, ls, "tools", "done", engine.SummarizeToolPlans(plans))
	return nil
}

// withSandbox returns ctx with the sandbox policy of the session, so that its commands on this
// computer run in the sandbox when it is on. Without the session's record, ctx has no policy, and
// sandboxed commands are refused rather than run without limits.
func (s *Server) withSandbox(ctx context.Context, sessionID string) context.Context {
	rec, err := s.store.GetSession(context.WithoutCancel(ctx), sessionID)
	if err != nil || rec.PackDir == "" {
		return ctx
	}
	return sandbox.WithPolicy(ctx, sandbox.ForSession(filepath.Join(s.stateDir, sessionID), rec.PackDir))
}

func (s *Server) provisionSession(
	ctx context.Context,
	sessionID string,
	profileName string,
	drvCfg driver.DriverConfig,
	ls *liveSession,
	breakDurSec int,
) (failed error) {
	ctx = s.withSandbox(ctx, sessionID)
	logSink := func(line string) {
		s.recordBuildEvent(ls, sessionID, "log", "", map[string]any{
			"sessionId": sessionID,
			"line":      line,
		})
	}

	// provisionAttempted is set just before the driver runs. From then on resources may exist even if
	// the driver returns an error, so every failure has to tear the lab down.
	provisionAttempted := false
	var mergedOutputs map[string]any
	var targetsMap map[string]driver.TargetEndpoint

	failSession := func(step string, err error) error {
		if step != "" {
			s.emitBuildStep(sessionID, ls, step, "failed", err.Error())
		}
		next := engine.StateFailed
		// Use a background context in case the provisioning ctx was canceled.
		bg := context.Background()
		rec, curErr := s.store.GetSession(bg, sessionID)
		if provisionAttempted && curErr == nil {
			if tdErr := s.teardownFailedLab(bg, rec, ls, mergedOutputs, targetsMap, logSink); tdErr != nil {
				next = engine.StateOrphaned
				err = fmt.Errorf("%w (the lab could not be removed: %w)", err, tdErr)
			} else {
				applog.Failed("forget the removed lab", s.store.SaveTopology(bg, sessionID, "{}"), "session", sessionID)
			}
		} else if ls.supervisor != nil {
			applog.Failed("stop the lab's processes", ls.supervisor.Stop(bg), "session", sessionID)
		}
		if curErr == nil && engine.CanTransition(engine.SessionState(rec.State), next) {
			_, tErr := engine.TransitionSession(bg, s.store, sessionID, next, err.Error())
			applog.Failed("save why the build failed", tErr, "session", sessionID)
		}
		s.broadcast(sessionID, "state", map[string]any{
			"sessionId":    sessionID,
			"state":        string(next),
			"errorMessage": err.Error(),
		})
		return err
	}
	defer func() {
		if crash := recover(); crash != nil {
			failed = failSession("", applog.Panic("build a lab", crash, "session", sessionID))
		}
	}()

	s.emitBuildStep(sessionID, ls, "preflight", "active", "Running pre-flight checks")
	preflightResults, err := engine.RunPreflight(ctx, ls.driver, drvCfg, ls.sessionCtx.PackDir, s.stateDir, ls.profileSpec, s.tools)
	if err != nil {
		return failSession("preflight", fmt.Errorf("preflight: %w", err))
	}
	for _, res := range preflightResults {
		if !res.OK {
			msg := fmt.Sprintf("preflight check %q failed: %s", res.Name, res.Message)
			return failSession("preflight", errors.New(msg))
		}
		if res.Warning {
			logSink(fmt.Sprintf("[preflight] warning: %s: %s", res.Name, res.Message))
		}
	}
	s.emitBuildStep(sessionID, ls, "preflight", "done", "Pre-flight checks passed")

	if _, err := engine.TransitionSession(ctx, s.store, sessionID, engine.StateProvisioning, ""); err != nil {
		return failSession("preflight", err)
	}
	s.broadcast(sessionID, "state", map[string]any{
		"sessionId": sessionID,
		"state":     string(engine.StateProvisioning),
	})

	if len(ls.profileSpec.Tools) > 0 {
		if err := s.getTools(ctx, sessionID, ls, logSink); err != nil {
			return failSession("tools", err)
		}
		// The session's commands may now read and run the tools' folders.
		ctx = s.withSandbox(ctx, sessionID)
	}

	s.emitBuildStep(sessionID, ls, "pre_start", "active", "Running pre-start hooks")
	var hookEnv map[string]string
	var hookOutputs map[string]any
	if len(ls.profileSpec.Hooks.PreStart) > 0 {
		var sessEnv map[string]string
		var profileVars map[string]string
		var cleanEnv bool
		var ws, home string
		if ls.envState != nil {
			sessEnv = ls.envState.HostEnv
			profileVars = ls.envState.Vars
			cleanEnv = ls.envState.CleanEnv
			ws = ls.envState.Workspace
			home = ls.envState.Home
		}
		hr, err := engine.RunHooksWithOptions(ctx, engine.HookRunOptions{
			Phase:            "pre_start",
			SessionID:        sessionID,
			PackDir:          ls.sessionCtx.PackDir,
			Hooks:            ls.profileSpec.Hooks.PreStart,
			SessionEnv:       sessEnv,
			ProfileVars:      profileVars,
			CleanEnv:         cleanEnv,
			SessionWorkspace: ws,
			SessionHome:      home,
			InitialEnv:       hookEnv,
			LogSink:          engine.LogSink(logSink),
		})
		if err != nil {
			return failSession("pre_start", fmt.Errorf("pre_start hook: %w", err))
		}
		hookEnv = hr.Env
		hookOutputs = hr.Outputs
		if ls.envState != nil {
			engine.UpdateAfterPreStartHooks(ls.envState, ls.profileSpec, hookEnv)
			ls.sessionCtx.Env = ls.envState.HostEnv
		}
	}
	s.emitBuildStep(sessionID, ls, "pre_start", "done", "Pre-start hooks ready")

	s.emitBuildStep(sessionID, ls, "provision", "active", "Provisioning lab infrastructure")
	var procBindings []supervisor.TargetPortBinding
	if len(ls.profileSpec.Processes) > 0 {
		s.emitBuildStep(sessionID, ls, "provision", "active", "Starting supervised lab processes")
		var ws, home string
		var vars, hostEnv map[string]string
		var cleanEnv bool
		if ls.envState != nil {
			ws = ls.envState.Workspace
			home = ls.envState.Home
			vars = ls.envState.Vars
			hostEnv = ls.envState.HostEnv
			cleanEnv = ls.envState.CleanEnv
		}
		supMgr, procRes, procErr := supervisor.StartProcesses(ctx, supervisor.StartOptions{
			SessionID:        sessionID,
			PackID:           ls.sessionCtx.PackID,
			PackDir:          ls.sessionCtx.PackDir,
			Profile:          profileName,
			Duration:         ls.pack.Settings.Duration,
			Workspace:        ws,
			Home:             home,
			StateDir:         ls.sessionCtx.StateDir,
			Vars:             vars,
			HostEnv:          hostEnv,
			CleanEnv:         cleanEnv,
			Outputs:          hookOutputs,
			Processes:        ls.profileSpec.Processes,
			Store:            s.store,
			SupervisorBinary: s.supervisorBinary,
			LogSink:          logSink,
			OnProcessExit: func(info supervisor.ProcessExitInfo) {
				args := []any{"session", sessionID, "process", info.Name, "error", info.Error}
				if info.ExitCode != nil {
					args = append(args, "exit", *info.ExitCode)
				}
				slog.Warn("a lab process ended", args...)
				s.broadcast(sessionID, "process_exit", info)
			},
		})
		if procErr != nil {
			return failSession("provision", fmt.Errorf("processes: %w", procErr))
		}
		ls.supervisor = supMgr
		procBindings = procRes.TargetBindings
		if len(procRes.Outputs) > 0 {
			if hookOutputs == nil {
				hookOutputs = make(map[string]any, len(procRes.Outputs))
			}
			for k, v := range procRes.Outputs {
				hookOutputs[k] = v
			}
			ls.sessionCtx.Env = driver.BuildEnvMap(nil, nil, ls.sessionCtx.Env, engine.FormatOutputsEnv(procRes.Outputs))
		}
	}

	provisionAttempted = true
	prov, err := ls.driver.Provision(ctx, ls.sessionCtx, drvCfg, logSink)
	if err != nil {
		return failSession("provision", fmt.Errorf("provision: %w", err))
	}
	s.emitBuildStep(sessionID, ls, "provision", "done", "Infrastructure provisioned")

	hideOutputs(prov.Outputs, prov.SensitiveOutputs)
	mergedOutputs = make(map[string]any, len(prov.Outputs)+len(hookOutputs))
	for k, v := range prov.Outputs {
		mergedOutputs[k] = v
	}
	for k, v := range hookOutputs {
		mergedOutputs[k] = v
	}

	envState := ls.envState
	if envState == nil {
		envState, err = engine.PrepareSessionEnvPass1(ls.sessionCtx.StateDir, sessionID, ls.sessionCtx.PackID, ls.sessionCtx.PackDir, profileName, ls.pack.Settings.Duration, ls.profileSpec)
		if err != nil {
			return failSession("render", err)
		}
		ls.envState = envState
	}

	provTargets := engine.ApplyProcessTargetBindings(ls.profileSpec, prov.Targets, procBindings)
	var ordered []driver.TargetEndpoint
	ordered, targetsMap, _, err = engine.PrepareSessionEnvPass2(envState, ls.profileSpec, provTargets, mergedOutputs, hookEnv)
	if err != nil {
		return failSession("render", err)
	}
	ls.sessionCtx.Env = envState.HostEnv
	ls.sessionCtx.CleanEnv = envState.CleanEnv

	s.emitBuildStep(sessionID, ls, "post_start", "active", "Running post-start setup hooks")
	if len(ls.profileSpec.Hooks.PostStart) > 0 {
		targetExec := engine.NewTargetExecFuncWithEnv(ls.driver, targetsMap, envState.HostEnv, envState.CleanEnv)
		hr, err := engine.RunHooksWithOptions(ctx, engine.HookRunOptions{
			Phase:            "post_start",
			SessionID:        sessionID,
			PackDir:          ls.sessionCtx.PackDir,
			Hooks:            ls.profileSpec.Hooks.PostStart,
			SessionEnv:       envState.HostEnv,
			ProfileVars:      envState.Vars,
			CleanEnv:         envState.CleanEnv,
			SessionWorkspace: envState.Workspace,
			SessionHome:      envState.Home,
			InitialEnv:       hookEnv,
			InitialOutputs:   mergedOutputs,
			TargetExec:       targetExec,
			LogSink:          engine.LogSink(logSink),
		})
		if err != nil {
			return failSession("post_start", fmt.Errorf("post_start hook: %w", err))
		}
		hookEnv = hr.Env
		mergedOutputs = hr.Outputs
		if err := engine.ApplyPostStartHooks(envState, ls.profileSpec, mergedOutputs, hookEnv, targetsMap); err != nil {
			return failSession("post_start", err)
		}
		ls.sessionCtx.Env = envState.HostEnv
	}
	s.emitBuildStep(sessionID, ls, "post_start", "done", "Post-start hooks ready")

	s.emitBuildStep(sessionID, ls, "render", "active", "Rendering the scenario and its lab")
	topo := sessionTopology{
		Targets:          ordered,
		Outputs:          mergedOutputs,
		SensitiveOutputs: slices.Clone(prov.SensitiveOutputs),
		HookVars:         maps.Clone(envState.Vars),
		SessionEnv:       envState.HostEnv,
		CleanEnv:         envState.CleanEnv,
		Workspace:        envState.Workspace,
		Home:             envState.Home,
	}
	topoBytes, err := json.Marshal(topo)
	if err != nil {
		return failSession("render", fmt.Errorf("marshal topology: %w", err))
	}
	if err := s.store.SaveTopology(ctx, sessionID, string(topoBytes)); err != nil {
		return failSession("render", err)
	}

	rc := toRuntimeContext(sessionID, profileName, ls.pack.Settings.Duration, topo)
	rendered, err := engine.RenderScenario(ls.sessionCtx.PackDir, ls.pack, profileName, rc)
	if err != nil {
		return failSession("render", fmt.Errorf("render the scenario: %w", err))
	}
	s.emitBuildStep(sessionID, ls, "render", "done", "Scenario ready")

	rec, err := s.store.GetSession(ctx, sessionID)
	if err != nil {
		return failSession("render", err)
	}

	var firstQuestion string
	if len(ls.pack.Questions) > 0 {
		firstQuestion = ls.pack.Questions[0].ID
	}
	timer := engine.NewSessionTimer(engine.TimerConfig{
		Store:            s.store,
		SessionID:        sessionID,
		InitialState:     engine.StateActive,
		RemainingSeconds: rec.RemainingSeconds,
		DurationSeconds:  rec.DurationSeconds,
		RunsOver:         rec.Mode == store.ModePractice,
		BreaksUsed:       rec.BreaksUsed,
		MaxBreaks:        rec.MaxBreaks,
		BreakDurationSec: breakDurSec,
		BreakRemSeconds:  rec.BreakRemainingSeconds,
		FocusedQuestion:  firstQuestion,
		OnTick: func(snap engine.TimerSnapshot) {
			s.broadcast(sessionID, "timer", snap)
		},
		OnExpire: func(expireCtx context.Context, sid string) {
			_, err := s.finalizeSession(expireCtx, sid, false)
			applog.Failed("submit when the time ran out", err, "session", sid)
		},
	})

	s.mu.Lock()
	ls.topology = topo
	ls.rendered = rendered
	ls.timer = timer
	s.mu.Unlock()

	// Only now, because a page may use everything above as soon as the session is active.
	if _, err := engine.TransitionSession(ctx, s.store, sessionID, engine.StateActive, ""); err != nil {
		return failSession("render", err)
	}
	timer.Start(context.Background())

	s.broadcast(sessionID, "state", map[string]any{
		"sessionId": sessionID,
		"state":     string(engine.StateActive),
	})
	s.broadcast(sessionID, "timer", timer.Snapshot())
	return nil
}

func (s *Server) handleGetSession(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	detail, err := s.buildSessionDetail(r.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "session not found")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

func (s *Server) buildSessionDetail(ctx context.Context, id string) (map[string]any, error) {
	rec, err := s.store.GetSession(ctx, id)
	if err != nil {
		return nil, err
	}
	answers, err := s.store.ListAnswers(ctx, id)
	if err != nil {
		return nil, err
	}
	if answers == nil {
		answers = []store.AnswerRecord{}
	}

	rep, err := s.store.GetReport(ctx, id)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}

	var topo sessionTopology
	if rec.TopologyJSON != "" && rec.TopologyJSON != "{}" {
		_ = json.Unmarshal([]byte(rec.TopologyJSON), &topo)
	}

	s.mu.RLock()
	ls := s.sessions[id]
	var rendered *engine.RenderedScenario
	var loadedPack *schema.Scenario
	if ls != nil {
		rendered = ls.rendered
		loadedPack = ls.pack
	}
	s.mu.RUnlock()

	if loadedPack == nil && rec.PackDir != "" {
		if p, err := pack.Load(rec.PackDir); err == nil {
			loadedPack = p
		}
	}
	if rendered == nil && loadedPack != nil && rec.PackDir != "" {
		rc := toRuntimeContext(rec.ID, rec.Profile, loadedPack.Settings.Duration, topo)
		if rScenario, err := engine.RenderScenario(rec.PackDir, loadedPack, rec.Profile, rc); err == nil {
			rendered = rScenario
		}
	}

	out := map[string]any{
		"session":  s.sessionItem(*rec, rep),
		"answers":  answers,
		"topology": sanitizeTopologyForBrowser(topo),
	}
	if rendered != nil {
		if rec.Mode != "practice" || (loadedPack != nil && !loadedPack.Settings.Modes.Practice.HintsAllowed()) {
			rendered = withoutHints(rendered)
		}
		out["rendered"] = rendered
	}
	if loadedPack != nil {
		out["pack"] = map[string]any{
			"title":        loadedPack.Metadata.Title,
			"passingScore": loadedPack.Settings.PassingScore,
			"domains":      loadedPack.Domains,
			"settings":     loadedPack.Settings,
		}
	}
	if s.store != nil {
		if procRows, pErr := s.store.ListSessionProcesses(ctx, id); pErr == nil && len(procRows) > 0 {
			filtered := make([]store.SessionProcessRecord, 0, len(procRows))
			for _, pr := range procRows {
				if pr.Role != "supervisor" {
					filtered = append(filtered, pr)
				}
			}
			if len(filtered) > 0 {
				out["processes"] = filtered
			}
		}
	}
	return out, nil
}

// withoutHints returns a copy of scenario whose questions have no hints.
func withoutHints(scenario *engine.RenderedScenario) *engine.RenderedScenario {
	out := *scenario
	out.Questions = slices.Clone(scenario.Questions)
	for i := range out.Questions {
		out.Questions[i].Hints = nil
	}
	return &out
}

var errKeepLabNotAllowed = errors.New("this scenario does not allow keeping the lab after a practice run")

func (s *Server) handlePauseSession(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	ls, err := s.getLiveSession(r.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "session not found")
			return
		}
		writeError(w, http.StatusConflict, err.Error())
		return
	}

	snap, err := ls.timer.Pause(r.Context())
	if err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	s.broadcast(id, "state", map[string]any{
		"sessionId": id,
		"state":     snap.State,
	})
	s.broadcast(id, "timer", snap)

	rec, err := s.store.GetSession(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, rec)
}

func (s *Server) handleResumeSession(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	ls, err := s.getLiveSession(r.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "session not found")
			return
		}
		writeError(w, http.StatusConflict, err.Error())
		return
	}

	snap, err := ls.timer.Resume(r.Context())
	if err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	s.broadcast(id, "state", map[string]any{
		"sessionId": id,
		"state":     snap.State,
	})
	s.broadcast(id, "timer", snap)

	rec, err := s.store.GetSession(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, rec)
}

type submitSessionRequest struct {
	KeepAlive bool `json:"keepAlive"`
}

func (s *Server) handleSubmitSession(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req submitSessionRequest
	if r.Body != nil {
		if err := decodeJSONBodyOptional(r, &req); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
	}

	rec, err := s.finalizeSession(r.Context(), id, req.KeepAlive)
	if err != nil {
		if errors.Is(err, errKeepLabNotAllowed) {
			writeError(w, http.StatusForbidden, err.Error())
			return
		}
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "session not found")
			return
		}
		if errors.Is(err, errGradingFailed) {
			// Not writeError, because gradingStopped has logged it.
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, rec)
}

func (s *Server) handleCancelSession(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	// Finish the teardown even if the browser tab closes meanwhile.
	rec, err := s.cancelSession(context.WithoutCancel(r.Context()), id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "session not found")
			return
		}
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, rec)
}

func (s *Server) resolveSessionRuntime(rec *store.SessionRecord, ls *liveSession) (*schema.Scenario, driver.Driver, sessionTopology, engine.RuntimeContext, bool) {
	if rec == nil || rec.PackDir == "" {
		return nil, nil, sessionTopology{}, engine.RuntimeContext{}, false
	}
	var p *schema.Scenario
	var drv driver.Driver
	var topo sessionTopology

	if ls != nil {
		p = ls.pack
		drv = ls.driver
		topo = ls.topology
	}
	if p == nil {
		loaded, err := pack.Load(rec.PackDir)
		if err != nil {
			return nil, nil, sessionTopology{}, engine.RuntimeContext{}, false
		}
		p = loaded
	}
	if drv == nil {
		drv, _ = s.drivers.Get(rec.Driver)
	}
	if len(topo.Targets) == 0 && rec.TopologyJSON != "" && rec.TopologyJSON != "{}" {
		_ = json.Unmarshal([]byte(rec.TopologyJSON), &topo)
		hideOutputs(topo.Outputs, topo.SensitiveOutputs)
	}
	rc := toRuntimeContext(rec.ID, rec.Profile, p.Settings.Duration, topo)
	return p, drv, topo, rc, true
}

// logCheckErrors logs the checks that couldn't run. A check that fails is a result, not an error.
func logCheckErrors(sessionID string, questions ...grader.QuestionResult) {
	for _, q := range questions {
		for _, c := range q.Checks {
			if c.EffectiveStatus() == grader.CheckStatusError {
				slog.Error("a check could not run", "session", sessionID, "question", q.QuestionID, "check", c.CheckID, "error", c.Error)
			}
		}
	}
}

// gradeAndPersistReport grades a session and saves its report. The caller must not tear the lab down
// when it fails, because the lab is the only evidence left to grade again.
func (s *Server) gradeAndPersistReport(ctx context.Context, rec *store.SessionRecord, ls *liveSession) error {
	// A saved report is final. It exists here only if an earlier run stopped before teardown.
	if _, err := s.store.GetReport(ctx, rec.ID); err == nil {
		return nil
	} else if !errors.Is(err, store.ErrNotFound) {
		return err
	}

	p, drv, topo, rc, ok := s.resolveSessionRuntime(rec, ls)
	if !ok {
		return fmt.Errorf("scenario at %q could not be loaded", rec.PackDir)
	}

	ansList, err := s.store.ListAnswers(ctx, rec.ID)
	if err != nil {
		return err
	}
	ansMap := make(map[string]store.AnswerRecord, len(ansList))
	for _, a := range ansList {
		ansMap[a.QuestionID] = a
	}

	ctx = s.withSandbox(ctx, rec.ID)
	report := grader.Grade(ctx, grader.Options{
		SessionID:    rec.ID,
		PackID:       rec.PackID,
		PackDir:      rec.PackDir,
		ScenarioHash: rec.PackHash,
		Mode:         rec.Mode,
		Duration:     rec.DurationSeconds,
		TimeTaken:    max(0, rec.DurationSeconds-rec.RemainingSeconds),
		Pack:         p,
		Answers:      ansMap,
		Runtime:      rc,
		Driver:       drv,
		Targets:      topo.TargetMap(),
		BaseEnv:      topo.SessionEnv,
		CleanEnv:     topo.CleanEnv,
	})
	logCheckErrors(rec.ID, report.Questions...)
	// Checks cut short by the deadline look like wrong answers, so never save them as a result.
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("grading did not finish: %w", err)
	}
	repBytes, err := json.Marshal(report)
	if err != nil {
		return fmt.Errorf("encode report: %w", err)
	}
	return s.store.SaveReport(ctx, &store.ReportRecord{
		SessionID:     rec.ID,
		SchemaVersion: report.SchemaVersion,
		Passed:        report.Passed,
		Score:         report.Score,
		MaxScore:      report.MaxScore,
		Percentage:    report.Percentage,
		ReportJSON:    string(repBytes),
	})
}

func (s *Server) handleCheckQuestion(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("id")
	questionID := r.PathValue("qid")

	rec, err := s.store.GetSession(r.Context(), sessionID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "session not found")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	if engine.SessionState(rec.State) != engine.StateActive {
		writeError(w, http.StatusConflict, fmt.Sprintf("live check requires active session (currently %q)", rec.State))
		return
	}
	if rec.Mode != "practice" {
		writeError(w, http.StatusForbidden, "live checks are only enabled in practice mode")
		return
	}

	s.mu.RLock()
	ls := s.sessions[sessionID]
	s.mu.RUnlock()

	p, drv, topo, rc, ok := s.resolveSessionRuntime(rec, ls)
	if !ok {
		writeError(w, http.StatusInternalServerError, "session pack unavailable")
		return
	}

	if !p.Settings.Modes.Practice.LiveCheckAllowed() {
		writeError(w, http.StatusForbidden, "live checks are disabled for this scenario")
		return
	}

	var targetQuestion *schema.Question
	for i := range p.Questions {
		if p.Questions[i].ID == questionID {
			targetQuestion = &p.Questions[i]
			break
		}
	}
	if targetQuestion == nil {
		writeError(w, http.StatusNotFound, "question not found")
		return
	}

	var currentAns store.AnswerRecord
	if ansList, err := s.store.ListAnswers(r.Context(), sessionID); err == nil {
		for _, a := range ansList {
			if a.QuestionID == questionID {
				currentAns = a
				break
			}
		}
	}

	gradeCtx := s.withSandbox(r.Context(), sessionID)
	targetsMap := topo.TargetMap()
	scrubber := grader.NewScrubber()
	var scenarioEnv map[string]string
	var scenarioEnvErr error
	if p.Grading != nil && len(p.Grading.EnvFrom) > 0 {
		scenarioEnv, scenarioEnvErr = grader.ResolveEnvFromWithOptions(gradeCtx, p.Grading.EnvFrom, rc, nil, topo.SessionEnv, topo.CleanEnv, drv, targetsMap, scrubber)
	}

	qRes := grader.GradeQuestion(gradeCtx, grader.QuestionOptions{
		PackDir:     rec.PackDir,
		Question:    *targetQuestion,
		Answer:      currentAns,
		Runtime:     rc,
		ExtraEnv:    scenarioEnv,
		PreEnvError: scenarioEnvErr,
		Driver:      drv,
		Targets:     targetsMap,
		BaseEnv:     topo.SessionEnv,
		CleanEnv:    topo.CleanEnv,
		Scrubber:    scrubber,
	})
	logCheckErrors(sessionID, qRes)
	writeJSON(w, http.StatusOK, qRes)
}

func (s *Server) buildTeardownOptions(
	rec *store.SessionRecord,
	ls *liveSession,
	logSink driver.LogSink,
	warnOnlyPreStop bool,
) (engine.TeardownOptions, error) {
	if ls != nil {
		ws, home := ls.topology.Workspace, ls.topology.Home
		sessEnv, cleanEnv := ls.topology.SessionEnv, ls.topology.CleanEnv
		if ls.envState != nil {
			if ws == "" {
				ws = ls.envState.Workspace
			}
			if home == "" {
				home = ls.envState.Home
			}
			if len(sessEnv) == 0 {
				sessEnv = ls.envState.HostEnv
			}
			cleanEnv = cleanEnv || ls.envState.CleanEnv
		}
		return engine.TeardownOptions{
			SessionID:        rec.ID,
			PackDir:          ls.sessionCtx.PackDir,
			Driver:           ls.driver,
			SessionCtx:       ls.sessionCtx,
			Hooks:            ls.profileSpec.Hooks,
			HookVars:         ls.topology.HookVars,
			Outputs:          ls.topology.Outputs,
			Targets:          ls.topology.TargetMap(),
			SessionEnv:       sessEnv,
			CleanEnv:         cleanEnv,
			SessionWorkspace: ws,
			SessionHome:      home,
			StopProcesses: func(tdCtx context.Context) error {
				var errs []error
				if ls.supervisor != nil {
					if err := ls.supervisor.Stop(tdCtx); err != nil {
						errs = append(errs, err)
					}
				}
				if err := engine.CleanupSessionProcesses(tdCtx, s.store, rec.ID, logSink); err != nil {
					errs = append(errs, err)
				}
				return errors.Join(errs...)
			},
			Log:               logSink,
			WarnOnlyOnPreStop: warnOnlyPreStop,
		}, nil
	}

	drv, ok := s.drivers.Get(rec.Driver)
	if !ok {
		return engine.TeardownOptions{}, fmt.Errorf("driver %q not registered", rec.Driver)
	}
	var topo sessionTopology
	if rec.TopologyJSON != "" && rec.TopologyJSON != "{}" {
		_ = json.Unmarshal([]byte(rec.TopologyJSON), &topo)
	}

	var hooks schema.HookGroups
	if rec.PackDir != "" {
		if p, err := pack.Load(rec.PackDir); err == nil {
			profName := rec.Profile
			if profName == "" {
				profName = p.Infrastructure.DefaultProfile
			}
			if prof, ok := p.Infrastructure.Profiles[profName]; ok {
				hooks = prof.Hooks
			}
		} else if logSink != nil {
			logSink(fmt.Sprintf("[cleanup] warning: load pack %q for stop hooks: %v", rec.PackDir, err))
		}
	}

	stateDir := ""
	if s.stateDir != "" {
		stateDir = filepath.Join(s.stateDir, rec.ID)
	}
	ws := topo.Workspace
	if ws == "" && stateDir != "" {
		ws = engine.SessionWorkspaceDir(stateDir)
	}
	home := topo.Home
	if home == "" && stateDir != "" {
		home = engine.SessionHomeDir(stateDir)
	}

	sessCtx := driver.SessionContext{
		SessionID:  rec.ID,
		PackID:     rec.PackID,
		ScenarioID: rec.ScenarioID,
		PackDir:    rec.PackDir,
		Profile:    rec.Profile,
		StateDir:   stateDir,
		Env:        topo.SessionEnv,
		CleanEnv:   topo.CleanEnv,
	}

	return engine.TeardownOptions{
		SessionID:        rec.ID,
		PackDir:          rec.PackDir,
		Driver:           drv,
		SessionCtx:       sessCtx,
		Hooks:            hooks,
		HookVars:         topo.HookVars,
		Outputs:          topo.Outputs,
		Targets:          topo.TargetMap(),
		SessionEnv:       topo.SessionEnv,
		CleanEnv:         topo.CleanEnv,
		SessionWorkspace: ws,
		SessionHome:      home,
		StopProcesses: func(tdCtx context.Context) error {
			return engine.CleanupSessionProcesses(tdCtx, s.store, rec.ID, logSink)
		},
		Log:               logSink,
		WarnOnlyOnPreStop: warnOnlyPreStop,
	}, nil
}

// AbandonResult describes the outcome of tearing down an active session during server shutdown.
type AbandonResult struct {
	SessionID string
	Driver    string
	State     engine.SessionState
	Error     string
}

// ActiveSessions returns the unfinished, non-kept live sessions on this server.
func (s *Server) ActiveSessions(ctx context.Context) []store.SessionRecord {
	s.mu.RLock()
	candidates := make([]string, 0, len(s.sessions))
	for id, ls := range s.sessions {
		if ls != nil && !ls.keptAlive {
			candidates = append(candidates, id)
		}
	}
	s.mu.RUnlock()
	slices.Sort(candidates)

	var active []store.SessionRecord
	for _, id := range candidates {
		rec, err := s.store.GetSession(ctx, id)
		if err == nil && engine.IsUnfinished(engine.SessionState(rec.State)) {
			active = append(active, *rec)
		}
	}
	return active
}

// AbandonActiveSessions tears down active, non-kept live sessions on graceful shutdown.
// Sessions whose teardown succeeds are marked abandoned; failures or timeouts are marked orphaned.
func (s *Server) AbandonActiveSessions(ctx context.Context, log driver.LogSink) []AbandonResult {
	s.mu.RLock()
	type entry struct {
		id         string
		ls         *liveSession
		provCancel context.CancelFunc
		provDone   chan struct{}
		timer      *engine.SessionTimer
	}
	entries := make([]entry, 0, len(s.sessions))
	for id, ls := range s.sessions {
		if ls != nil && !ls.keptAlive {
			entries = append(entries, entry{
				id:         id,
				ls:         ls,
				provCancel: ls.provCancel,
				provDone:   ls.provDone,
				timer:      ls.timer,
			})
		}
	}
	s.mu.RUnlock()

	var results []AbandonResult
	for _, e := range entries {
		if e.timer != nil {
			e.timer.Stop()
		}
		// A submitted scenario keeps its score if grading can finish before the shutdown deadline.
		if run := s.finalizeInProgress(e.id); run != nil {
			_ = run.wait(ctx)
		}
		if e.provCancel != nil {
			e.provCancel()
		}
		if s.ptys != nil {
			s.ptys.CloseSession(e.id)
		}
		if s.proxies != nil {
			s.proxies.CloseSession(e.id)
		}
		if e.provDone != nil {
			select {
			case <-e.provDone:
			case <-ctx.Done():
			}
			s.stopTimer(e.ls)
		}

		rec, err := s.store.GetSession(context.Background(), e.id)
		if err != nil {
			continue
		}
		curState := engine.SessionState(rec.State)
		if !engine.IsUnfinished(curState) {
			s.mu.Lock()
			delete(s.sessions, e.id)
			s.mu.Unlock()
			// The build or the submission removed the lab itself, or tried to.
			if curState == engine.StateOrphaned {
				results = append(results, AbandonResult{
					SessionID: e.id,
					Driver:    rec.Driver,
					State:     curState,
					Error:     rec.ErrorMessage,
				})
			}
			continue
		}

		if curState == engine.StatePreflight {
			if _, err := engine.TransitionSession(context.Background(), s.store, e.id, engine.StateAbandoned, "abandoned on shutdown"); err == nil {
				s.mu.Lock()
				delete(s.sessions, e.id)
				s.mu.Unlock()
				results = append(results, AbandonResult{
					SessionID: e.id,
					Driver:    rec.Driver,
					State:     engine.StateAbandoned,
				})
			}
			continue
		}

		if engine.CanTransition(curState, engine.StateCleaningUp) {
			_, _ = engine.TransitionSession(context.Background(), s.store, e.id, engine.StateCleaningUp, "")
		}

		tdOpts, tdErr := s.buildTeardownOptions(rec, e.ls, log, true)
		if tdErr == nil && ctx.Err() == nil {
			tdErr = engine.TeardownLab(ctx, tdOpts)
		} else if tdErr == nil {
			tdErr = ctx.Err()
		}

		if tdErr == nil && ctx.Err() == nil {
			if tdOpts.SessionCtx.StateDir != "" {
				applog.Failed("remove the session's folders", engine.RemoveSessionDirs(tdOpts.SessionCtx.StateDir), "session", tdOpts.SessionCtx.SessionID)
			}
			applog.Failed("forget the removed lab", s.store.SaveTopology(context.Background(), e.id, "{}"), "session", e.id)
			if _, err := engine.TransitionSession(context.Background(), s.store, e.id, engine.StateAbandoned, "abandoned on shutdown"); err == nil {
				s.mu.Lock()
				delete(s.sessions, e.id)
				s.mu.Unlock()
				results = append(results, AbandonResult{
					SessionID: e.id,
					Driver:    rec.Driver,
					State:     engine.StateAbandoned,
				})
				continue
			}
		}

		errText := "abandoned on shutdown"
		if tdErr != nil {
			errText = fmt.Sprintf("abandoned on shutdown: %v", tdErr)
		} else if ctx.Err() != nil {
			errText = fmt.Sprintf("abandoned on shutdown: %v", ctx.Err())
		}
		markCtx, markCancel := context.WithTimeout(context.Background(), 5*time.Second)
		if cur, gErr := s.store.GetSession(markCtx, e.id); gErr == nil {
			if engine.CanTransition(engine.SessionState(cur.State), engine.StateOrphaned) {
				_, tErr := engine.TransitionSession(markCtx, s.store, e.id, engine.StateOrphaned, errText)
				applog.Failed("mark the lab that is left", tErr, "session", e.id)
			}
		}
		markCancel()

		s.mu.Lock()
		delete(s.sessions, e.id)
		s.mu.Unlock()
		results = append(results, AbandonResult{
			SessionID: e.id,
			Driver:    rec.Driver,
			State:     engine.StateOrphaned,
			Error:     errText,
		})
	}
	return results
}

// MarkActiveSessionsOrphaned marks any remaining unfinished non-kept live sessions as orphaned
// (or abandoned if still in preflight) so urumi cleanup can discover and clean them later.
func (s *Server) MarkActiveSessionsOrphaned(ctx context.Context, reason string) {
	s.mu.Lock()
	ids := make([]string, 0, len(s.sessions))
	for id, ls := range s.sessions {
		if ls != nil && !ls.keptAlive {
			if ls.timer != nil {
				ls.timer.Stop()
			}
			if ls.provCancel != nil {
				ls.provCancel()
			}
			ids = append(ids, id)
		}
	}
	s.mu.Unlock()

	for _, id := range ids {
		if s.ptys != nil {
			s.ptys.CloseSession(id)
		}
		if s.proxies != nil {
			s.proxies.CloseSession(id)
		}
		rec, err := s.store.GetSession(ctx, id)
		if err != nil {
			continue
		}
		curState := engine.SessionState(rec.State)
		if !engine.IsUnfinished(curState) {
			continue
		}
		next := engine.StateOrphaned
		if curState == engine.StatePreflight {
			next = engine.StateAbandoned
		}
		if engine.CanTransition(curState, next) {
			_, tErr := engine.TransitionSession(ctx, s.store, id, next, reason)
			applog.Failed("mark the lab that is left", tErr, "session", id)
		}
		s.mu.Lock()
		delete(s.sessions, id)
		s.mu.Unlock()
	}
}

// claimSession makes this process the owner of a session left behind by one that is gone, so that
// cleanup leaves it alone while it is being submitted or removed here.
func (s *Server) claimSession(ctx context.Context, rec *store.SessionRecord) error {
	if engine.OwnedElsewhere(rec) {
		return fmt.Errorf("this session is in use by another Urumi window (process %d)", rec.OwnerPID)
	}
	pid, start := engine.CurrentOwner()
	if rec.OwnerPID == pid && rec.OwnerStartTime == start {
		return nil
	}
	return s.store.ClaimSession(ctx, rec, pid, start)
}

// stopTimer stops the clock of a session whose build ended, because the build may have started it just
// before it was cancelled.
func (s *Server) stopTimer(ls *liveSession) {
	s.mu.RLock()
	timer := ls.timer
	s.mu.RUnlock()
	if timer != nil {
		timer.Stop()
	}
}

// cancelSession stops a session and removes its lab without a score. Concurrent calls for the same session
// share one run and its result, so the lab is removed once.
func (s *Server) cancelSession(ctx context.Context, id string) (*store.SessionRecord, error) {
	s.finalizeMu.Lock()
	if run := s.cancelling[id]; run != nil {
		s.finalizeMu.Unlock()
		if err := run.wait(ctx); err != nil {
			return nil, err
		}
		return run.rec, run.err
	}
	run := &finalizeRun{done: make(chan struct{}), err: errors.New("the lab could not be stopped")}
	if s.cancelling == nil {
		s.cancelling = make(map[string]*finalizeRun)
	}
	s.cancelling[id] = run
	s.finalizeMu.Unlock()

	defer func() {
		s.finalizeMu.Lock()
		delete(s.cancelling, id)
		s.finalizeMu.Unlock()
		close(run.done)
	}()
	run.rec, run.err = s.runCancel(ctx, id)
	return run.rec, run.err
}

func (s *Server) runCancel(ctx context.Context, id string) (*store.SessionRecord, error) {
	if run := s.finalizeInProgress(id); run != nil {
		run.cancelGrading()
		if err := run.wait(ctx); err != nil {
			return nil, err
		}
	}

	rec, err := s.store.GetSession(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := s.claimSession(ctx, rec); err != nil {
		return nil, err
	}

	s.mu.RLock()
	ls := s.sessions[id]
	var provCancel context.CancelFunc
	var provDone chan struct{}
	var timer *engine.SessionTimer
	if ls != nil {
		provCancel = ls.provCancel
		provDone = ls.provDone
		timer = ls.timer
	}
	s.mu.RUnlock()

	if timer != nil {
		timer.Stop()
	}
	if provCancel != nil {
		provCancel()
	}
	if s.ptys != nil {
		s.ptys.CloseSession(id)
	}
	if s.proxies != nil {
		s.proxies.CloseSession(id)
	}
	waitedProvision := false
	if provDone != nil {
		select {
		case <-provDone:
			waitedProvision = true
		case <-ctx.Done():
		}
		if fresh, fErr := s.store.GetSession(ctx, id); fErr == nil {
			rec = fresh
		}
		s.stopTimer(ls)
	}

	state := engine.SessionState(rec.State)
	if waitedProvision && state == engine.StateOrphaned {
		s.mu.Lock()
		delete(s.sessions, id)
		s.mu.Unlock()
		return rec, nil
	}
	switch state {
	case engine.StateCompleted, engine.StateFailed, engine.StateAbandoned:
		return rec, nil
	case engine.StatePreflight:
		var pfErr error
		if ls != nil {
			pfErr = ls.driver.Teardown(ctx, ls.sessionCtx, nil)
		}
		if pfErr == nil {
			applog.Failed("forget the removed lab", s.store.SaveTopology(ctx, id, "{}"), "session", id)
		}
		rec, err = engine.TransitionSession(ctx, s.store, id, engine.StateFailed, "cancelled by user")
		if err != nil {
			return nil, err
		}
		s.mu.Lock()
		delete(s.sessions, id)
		s.mu.Unlock()
		s.broadcast(id, "state", map[string]any{
			"sessionId":    id,
			"state":        string(engine.StateFailed),
			"errorMessage": "cancelled by user",
		})
		return rec, nil
	default:
		if engine.CanTransition(state, engine.StateCleaningUp) {
			// This fails if something else, such as a submit, changed the session first. The lab is theirs then.
			rec, err = engine.TransitionSession(ctx, s.store, id, engine.StateCleaningUp, "")
			if err != nil {
				return nil, err
			}
		}
		logSink := func(line string) {
			if ls != nil {
				s.recordBuildEvent(ls, id, "log", "", map[string]any{"sessionId": id, "line": line})
			} else {
				s.broadcast(id, "log", map[string]any{"sessionId": id, "line": line})
			}
		}
		tdOpts, tdErr := s.buildTeardownOptions(rec, ls, logSink, false)
		var runErr error
		if tdErr != nil {
			runErr = tdErr
		} else {
			runErr = engine.TeardownLab(ctx, tdOpts)
		}
		s.mu.Lock()
		delete(s.sessions, id)
		s.mu.Unlock()

		targetState := engine.StateCompleted
		errMsg := ""
		if runErr != nil {
			targetState = engine.StateOrphaned
			errMsg = runErr.Error()
		} else {
			if tdOpts.SessionCtx.StateDir != "" {
				applog.Failed("remove the session's folders", engine.RemoveSessionDirs(tdOpts.SessionCtx.StateDir), "session", tdOpts.SessionCtx.SessionID)
			}
			applog.Failed("forget the removed lab", s.store.SaveTopology(ctx, id, "{}"), "session", id)
		}
		rec, err = engine.TransitionSession(ctx, s.store, id, targetState, errMsg)
		if err != nil {
			return nil, err
		}
		s.broadcast(id, "state", map[string]any{
			"sessionId":    id,
			"state":        rec.State,
			"errorMessage": rec.ErrorMessage,
		})
		return rec, nil
	}
}

// defaultGradeTimeout bounds grading as a whole. Single checks have their own, shorter limits.
const defaultGradeTimeout = 15 * time.Minute

var errGradingFailed = errors.New("the session could not be graded, and its lab was kept so that you can submit again")

// finalizeRun is one attempt to grade and tear down a session, or to cancel it.
type finalizeRun struct {
	done          chan struct{}
	cancelGrading context.CancelFunc
	rec           *store.SessionRecord
	err           error
}

func (r *finalizeRun) wait(ctx context.Context) error {
	select {
	case <-r.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *Server) finalizeInProgress(id string) *finalizeRun {
	s.finalizeMu.Lock()
	defer s.finalizeMu.Unlock()
	return s.finalizing[id]
}

// finalizeSession grades a session, saves its report and tears its lab down. Concurrent calls for the
// same session, such as a double submit or a submit as the time runs out, share one run and its
// result. The run outlives ctx, so closing the browser tab does not interrupt it.
func (s *Server) finalizeSession(ctx context.Context, id string, keepAlive bool) (rec *store.SessionRecord, err error) {
	s.finalizeMu.Lock()
	if run := s.finalizing[id]; run != nil {
		s.finalizeMu.Unlock()
		if err := run.wait(ctx); err != nil {
			return nil, err
		}
		return run.rec, run.err
	}
	timeout := s.gradeTimeout
	if timeout <= 0 {
		timeout = defaultGradeTimeout
	}
	ctx = context.WithoutCancel(ctx)
	gradeCtx, cancelGrading := context.WithTimeout(ctx, timeout)
	run := &finalizeRun{done: make(chan struct{}), cancelGrading: cancelGrading, err: errGradingFailed}
	if s.finalizing == nil {
		s.finalizing = make(map[string]*finalizeRun)
	}
	s.finalizing[id] = run
	s.finalizeMu.Unlock()

	defer func() {
		// The clock starts this on its own goroutine, where a crash would stop Urumi and every other lab.
		if crash := recover(); crash != nil {
			_ = applog.Panic("finish a session", crash, "session", id)
			run.rec, run.err = nil, s.finalizeCrashed(ctx, id, crash)
		}
		rec, err = run.rec, run.err
		cancelGrading()
		s.finalizeMu.Lock()
		delete(s.finalizing, id)
		s.finalizeMu.Unlock()
		close(run.done)
	}()
	run.rec, run.err = s.runFinalize(ctx, gradeCtx, id, keepAlive)
	return run.rec, run.err
}

// finalizeCrashed leaves a session whose grading or teardown crashed in a state that people can act on.
func (s *Server) finalizeCrashed(ctx context.Context, id string, crash any) error {
	rec, err := s.store.GetSession(ctx, id)
	if err != nil || rec.State != string(engine.StateCleaningUp) {
		err := fmt.Errorf("%w: Urumi crashed: %v", errGradingFailed, crash)
		s.gradingStopped(ctx, id, err)
		return err
	}
	err = fmt.Errorf("Urumi crashed while it removed the lab: %v", crash)
	if _, tErr := engine.TransitionSession(ctx, s.store, id, engine.StateOrphaned, err.Error()); tErr != nil {
		return errors.Join(err, tErr)
	}
	s.mu.Lock()
	delete(s.sessions, id)
	s.mu.Unlock()
	s.broadcast(id, "state", map[string]any{
		"sessionId":    id,
		"state":        string(engine.StateOrphaned),
		"errorMessage": err.Error(),
	})
	return err
}

// gradingStopped tells the page why a session could not be graded, if it is still waiting for its grade.
func (s *Server) gradingStopped(ctx context.Context, id string, reason error) {
	grading := string(engine.StateGrading)
	slog.Error("grading stopped", "session", id, "error", reason)
	if err := s.store.CompareAndSetSessionState(ctx, id, grading, grading, reason.Error(), nil, nil); err != nil {
		applog.Failed("save why grading stopped", err, "session", id)
		return
	}
	s.broadcast(id, "state", map[string]any{
		"sessionId":    id,
		"state":        grading,
		"errorMessage": reason.Error(),
	})
}

func (s *Server) runFinalize(ctx, gradeCtx context.Context, id string, keepAlive bool) (*store.SessionRecord, error) {
	rec, err := s.store.GetSession(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := s.claimSession(ctx, rec); err != nil {
		return nil, err
	}

	s.mu.RLock()
	ls := s.sessions[id]
	s.mu.RUnlock()
	if keepAlive && rec.Mode == "practice" {
		var p *schema.Scenario
		if ls != nil {
			p = ls.pack
		} else if loaded, err := pack.Load(rec.PackDir); err == nil {
			p = loaded
		}
		if p != nil && !p.Settings.Modes.Practice.KeepAliveAllowed() {
			return nil, errKeepLabNotAllowed
		}
	}
	if ls != nil && ls.timer != nil {
		ls.timer.Stop()
	}

	state := engine.SessionState(rec.State)
	if state == engine.StateActive || state == engine.StatePaused {
		rec, err = engine.TransitionSession(ctx, s.store, id, engine.StateGrading, "")
		if err != nil {
			return nil, err
		}
		s.broadcast(id, "state", map[string]any{
			"sessionId": id,
			"state":     string(engine.StateGrading),
		})
	} else if state != engine.StateGrading {
		return nil, fmt.Errorf("cannot submit session in state %q", rec.State)
	} else if rec.ErrorMessage != "" {
		// Another try at grading: the last error no longer describes the session.
		if err := s.store.UpdateSessionState(ctx, id, string(engine.StateGrading), "", nil, nil); err != nil {
			return nil, err
		}
		s.broadcast(id, "state", map[string]any{
			"sessionId": id,
			"state":     string(engine.StateGrading),
		})
	}

	if err := s.gradeAndPersistReport(gradeCtx, rec, ls); err != nil {
		err = fmt.Errorf("%w: %w", errGradingFailed, err)
		s.gradingStopped(ctx, id, err)
		return nil, err
	}

	if keepAlive && rec.Mode == "practice" {
		if ls != nil && ls.supervisor != nil {
			applog.Failed("keep the lab's processes", ls.supervisor.Detach(ctx), "session", id)
		}
		s.mu.Lock()
		if ls != nil {
			ls.keptAlive = true
		}
		s.mu.Unlock()
		rec, err = engine.TransitionSession(ctx, s.store, id, engine.StateKept, "")
		if err != nil {
			return nil, err
		}
		s.broadcast(id, "state", map[string]any{
			"sessionId": id,
			"state":     string(engine.StateKept),
		})
		return rec, nil
	}

	rec, err = engine.TransitionSession(ctx, s.store, id, engine.StateCleaningUp, "")
	if err != nil {
		return nil, err
	}
	s.broadcast(id, "state", map[string]any{
		"sessionId": id,
		"state":     string(engine.StateCleaningUp),
	})
	if s.ptys != nil {
		s.ptys.CloseSession(id)
	}
	if s.proxies != nil {
		s.proxies.CloseSession(id)
	}

	logSink := func(line string) {
		s.broadcast(id, "log", map[string]any{
			"sessionId": id,
			"line":      line,
		})
	}

	tdOpts, tdBuildErr := s.buildTeardownOptions(rec, ls, logSink, false)
	var teardownErr error
	if tdBuildErr != nil {
		teardownErr = tdBuildErr
	} else {
		teardownErr = engine.TeardownLab(ctx, tdOpts)
	}
	s.mu.Lock()
	delete(s.sessions, id)
	s.mu.Unlock()

	if teardownErr != nil {
		rec, err = engine.TransitionSession(ctx, s.store, id, engine.StateOrphaned, teardownErr.Error())
		if err != nil {
			return nil, err
		}
		s.broadcast(id, "state", map[string]any{
			"sessionId":    id,
			"state":        string(engine.StateOrphaned),
			"errorMessage": teardownErr.Error(),
		})
		return rec, nil
	}

	if tdOpts.SessionCtx.StateDir != "" {
		applog.Failed("remove the session's folders", engine.RemoveSessionDirs(tdOpts.SessionCtx.StateDir), "session", tdOpts.SessionCtx.SessionID)
	}
	applog.Failed("forget the removed lab", s.store.SaveTopology(ctx, id, "{}"), "session", id)
	rec, err = engine.TransitionSession(ctx, s.store, id, engine.StateCompleted, "")
	if err != nil {
		return nil, err
	}
	s.broadcast(id, "state", map[string]any{
		"sessionId": id,
		"state":     string(engine.StateCompleted),
	})
	return rec, nil
}

type upsertAnswerRequest struct {
	Selected   []string `json:"selected"`
	TextAnswer string   `json:"textAnswer"`
	Flagged    bool     `json:"flagged"`
	Notes      string   `json:"notes"`
	Steps      []bool   `json:"steps"`
}

// handleFocusQuestion tells the session timer which question to credit with time spent. With the
// session open in several tabs, the most recently focused one wins.
func (s *Server) handleFocusQuestion(w http.ResponseWriter, r *http.Request) {
	questionID := r.PathValue("qid")
	ls, err := s.getLiveSession(r.Context(), r.PathValue("id"))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "session not found")
			return
		}
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	if !slices.ContainsFunc(ls.pack.Questions, func(q schema.Question) bool { return q.ID == questionID }) {
		writeError(w, http.StatusNotFound, "question not found")
		return
	}
	ls.timer.SetFocus(questionID)
	writeJSON(w, http.StatusOK, map[string]string{"questionId": questionID})
}

func (s *Server) handleUpsertAnswer(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("id")
	questionID := r.PathValue("qid")
	session, err := s.store.GetSession(r.Context(), sessionID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "session not found")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if engine.SessionState(session.State) != engine.StateActive {
		writeError(w, http.StatusConflict, fmt.Sprintf("answers can only be changed while the session is running (it is %q)", session.State))
		return
	}
	s.mu.RLock()
	ls := s.sessions[sessionID]
	s.mu.RUnlock()
	p, _, _, _, ok := s.resolveSessionRuntime(session, ls)
	if !ok {
		writeError(w, http.StatusInternalServerError, "session pack unavailable")
		return
	}
	if !slices.ContainsFunc(p.Questions, func(q schema.Question) bool { return q.ID == questionID }) {
		writeError(w, http.StatusNotFound, "question not found")
		return
	}

	var req upsertAnswerRequest
	if err := decodeJSONBody(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	rec := &store.AnswerRecord{
		SessionID:  sessionID,
		QuestionID: questionID,
		Selected:   req.Selected,
		TextAnswer: req.TextAnswer,
		Flagged:    req.Flagged,
		Notes:      req.Notes,
		Steps:      req.Steps,
	}
	if err := s.store.UpsertAnswer(r.Context(), rec); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, rec)
}

func (s *Server) handleSessionEvents(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("id")
	// Subscribe before reading the session, so a change in between is not lost.
	ch, unsubscribe := s.subscribe(sessionID)
	defer unsubscribe()
	rec, err := s.store.GetSession(r.Context(), sessionID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "session not found")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)

	writeSSE := func(ev sseEvent) error {
		if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev.event, ev.data); err != nil {
			return err
		}
		flusher.Flush()
		return nil
	}

	stateBytes, _ := json.Marshal(map[string]any{
		"sessionId":    rec.ID,
		"state":        rec.State,
		"errorMessage": rec.ErrorMessage,
	})
	if err := writeSSE(sseEvent{event: "state", data: string(stateBytes)}); err != nil {
		return
	}

	var buildReplay []sseEvent
	snap := engine.NewTimerSnapshot(rec.ID, rec.State, rec.DurationSeconds, rec.RemainingSeconds,
		rec.Mode == store.ModePractice, rec.BreaksUsed, rec.MaxBreaks, rec.BreakRemainingSeconds)
	s.mu.RLock()
	if ls := s.sessions[sessionID]; ls != nil {
		if ls.timer != nil {
			snap = ls.timer.Snapshot()
			// A stopped timer still holds the state it was stopped in.
			snap.State = rec.State
		}
		ls.buildMu.Lock()
		buildReplay = ls.buildLog.replay()
		ls.buildMu.Unlock()
	}
	s.mu.RUnlock()

	for _, ev := range buildReplay {
		if err := writeSSE(ev); err != nil {
			return
		}
	}

	if snapBytes, err := json.Marshal(snap); err == nil {
		if err := writeSSE(sseEvent{event: "timer", data: string(snapBytes)}); err != nil {
			return
		}
	}

	for {
		select {
		case <-r.Context().Done():
			return
		case <-s.stopping:
			return
		case ev := <-ch:
			if err := writeSSE(ev); err != nil {
				return
			}
		}
	}
}

func (s *Server) handleSPA(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		if !tokenEqual(extractBearerToken(r), s.token) {
			writeError(w, http.StatusUnauthorized, "authentication required")
			return
		}
		writeError(w, http.StatusNotFound, "api endpoint not found")
		return
	}

	cleanPath := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	if cleanPath != "" && cleanPath != "." {
		if info, err := fs.Stat(s.uiFS, cleanPath); err == nil && !info.IsDir() {
			http.FileServerFS(s.uiFS).ServeHTTP(w, r)
			return
		}
		if isStaticAssetPath(cleanPath) {
			http.NotFound(w, r)
			return
		}
	}

	indexBytes, err := fs.ReadFile(s.uiFS, "index.html")
	if err != nil {
		writeError(w, http.StatusNotFound, "ui index not found")
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(indexBytes)
}

func isStaticAssetPath(cleanPath string) bool {
	if strings.HasPrefix(cleanPath, "assets/") || strings.Contains(cleanPath, "/assets/") {
		return true
	}
	switch strings.ToLower(path.Ext(cleanPath)) {
	case ".js", ".mjs", ".css", ".map", ".wasm", ".svg", ".png", ".jpg", ".jpeg", ".gif", ".webp", ".ico", ".woff", ".woff2", ".ttf", ".eot":
		return true
	default:
		return false
	}
}

func (s *Server) getLiveSession(ctx context.Context, id string) (*liveSession, error) {
	if _, err := s.store.GetSession(ctx, id); err != nil {
		return nil, err
	}
	s.mu.RLock()
	ls := s.sessions[id]
	ready := ls != nil && ls.timer != nil
	s.mu.RUnlock()
	if !ready {
		return nil, errors.New("session is not active on this server")
	}
	return ls, nil
}

func (s *Server) subscribe(sessionID string) (chan sseEvent, func()) {
	ch := make(chan sseEvent, 1024)
	s.subsMu.Lock()
	if s.subs[sessionID] == nil {
		s.subs[sessionID] = make(map[chan sseEvent]struct{})
	}
	s.subs[sessionID][ch] = struct{}{}
	s.subsMu.Unlock()

	return ch, func() {
		s.subsMu.Lock()
		if set := s.subs[sessionID]; set != nil {
			delete(set, ch)
			if len(set) == 0 {
				delete(s.subs, sessionID)
			}
		}
		s.subsMu.Unlock()
	}
}

func (s *Server) broadcast(sessionID, event string, payload any) {
	data, err := json.Marshal(payload)
	if err != nil {
		return
	}
	s.broadcastRaw(sessionID, sseEvent{event: event, data: string(data)})
}

func (s *Server) broadcastRaw(sessionID string, ev sseEvent) {
	s.subsMu.Lock()
	defer s.subsMu.Unlock()
	for ch := range s.subs[sessionID] {
		select {
		case ch <- ev:
			continue
		default:
		}
		if ev.event == "log" {
			continue
		}
		// The page reads too slowly. Step, state and timer events matter more than an old log line.
		select {
		case <-ch:
		default:
		}
		select {
		case ch <- ev:
		default:
		}
	}
}

func newSessionID() (string, error) {
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate session id: %w", err)
	}
	return "sess-" + hex.EncodeToString(buf), nil
}

func toRuntimeContext(sessionID, profile, duration string, topo sessionTopology) engine.RuntimeContext {
	targets := make(map[string]engine.TargetInfo, len(topo.Targets))
	for _, ep := range topo.Targets {
		targets[ep.ID] = engine.TargetInfo{
			ID:         ep.ID,
			Label:      ep.Label,
			Host:       ep.Host,
			PublicHost: ep.PublicHost,
			Ports:      ep.Ports,
			URLs:       ep.URLs,
			Metadata:   ep.Metadata,
		}
	}
	sessMap := map[string]any{
		"id":       sessionID,
		"profile":  profile,
		"duration": duration,
	}
	if topo.Workspace != "" {
		sessMap["workspace"] = topo.Workspace
	}
	if topo.Home != "" {
		sessMap["home"] = topo.Home
	}
	return engine.RuntimeContext{
		Session: sessMap,
		Targets: targets,
		Outputs: topo.Outputs,
		Vars:    topo.HookVars,
	}
}

func decodeJSONBody(r *http.Request, dst any) error {
	return decodeJSONBodyLimit(r, dst, 1<<20)
}

func decodeJSONBodyLimit(r *http.Request, dst any, limit int64) error {
	defer r.Body.Close()
	dec := json.NewDecoder(io.LimitReader(r.Body, limit))
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("invalid JSON body: %w", err)
	}
	return nil
}

func decodeJSONBodyOptional(r *http.Request, dst any) error {
	defer r.Body.Close()
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("read request body: %w", err)
	}
	if len(strings.TrimSpace(string(body))) == 0 {
		return nil
	}
	if err := json.Unmarshal(body, dst); err != nil {
		return fmt.Errorf("invalid JSON body: %w", err)
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	if status >= http.StatusInternalServerError {
		slog.Error("a request failed", "status", status, "error", msg)
	}
	writeJSON(w, status, map[string]string{"error": msg})
}
