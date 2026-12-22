package server

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Ranjandas/urumi/internal/applog"
	"github.com/Ranjandas/urumi/internal/engine"
	"github.com/Ranjandas/urumi/internal/store"
	"github.com/Ranjandas/urumi/pkg/driver"
	"github.com/coder/websocket"
)

const (
	defaultScrollbackBytes = 256 * 1024
	defaultTermID          = "default"
)

type scrollbackBuffer struct {
	capacity int
	data     []byte
}

func newScrollbackBuffer(capacity int) *scrollbackBuffer {
	if capacity <= 0 {
		capacity = defaultScrollbackBytes
	}
	return &scrollbackBuffer{capacity: capacity}
}

func (b *scrollbackBuffer) append(p []byte) {
	if len(p) == 0 {
		return
	}
	if len(p) >= b.capacity {
		b.data = append(b.data[:0], p[len(p)-b.capacity:]...)
		return
	}
	b.data = append(b.data, p...)
	if len(b.data) > b.capacity {
		overflow := len(b.data) - b.capacity
		copy(b.data, b.data[overflow:])
		b.data = b.data[:b.capacity]
	}
}

func (b *scrollbackBuffer) snapshot() []byte {
	if len(b.data) == 0 {
		return nil
	}
	out := make([]byte, len(b.data))
	copy(out, b.data)
	return out
}

type managedPTY struct {
	key        string
	id         string
	sessionID  string
	targetID   string
	pty        driver.PTYSession
	cancel     context.CancelFunc
	mu         sync.Mutex
	scrollback *scrollbackBuffer
	clients    map[*ptyClient]struct{}
	closed     bool
	released   sync.Once
	done       chan struct{}
	// seq orders terminals by when they opened.
	seq uint64
}

func newManagedPTY(key, id, sessionID, targetID string, sess driver.PTYSession, cancel context.CancelFunc) *managedPTY {
	m := &managedPTY{
		key:        key,
		id:         id,
		sessionID:  sessionID,
		targetID:   targetID,
		pty:        sess,
		cancel:     cancel,
		scrollback: newScrollbackBuffer(defaultScrollbackBytes),
		clients:    make(map[*ptyClient]struct{}),
		done:       make(chan struct{}),
	}
	go m.readLoop()
	return m
}

func (m *managedPTY) readLoop() {
	defer applog.Recover("read a terminal", "session", m.sessionID)
	defer func() {
		m.mu.Lock()
		m.closed = true
		for c := range m.clients {
			close(c.ch)
			delete(m.clients, c)
		}
		m.mu.Unlock()
		close(m.done)
		// The shell ended by itself. Its terminal device stays open until someone closes it.
		_ = m.release()
	}()

	buf := make([]byte, 8192)
	for {
		n, err := m.pty.Read(buf)
		if n > 0 {
			chunk := make([]byte, n)
			copy(chunk, buf[:n])

			m.mu.Lock()
			m.scrollback.append(chunk)
			for c := range m.clients {
				select {
				case c.ch <- chunk:
				default:
					// The page can't keep up. Skipping this piece would leave its screen
					// wrong with no sign, so drop the page instead: it connects again and
					// gets the recent output from the scrollback.
					c.behind = true
					close(c.ch)
					delete(m.clients, c)
				}
			}
			m.mu.Unlock()
		}
		if err != nil {
			return
		}
	}
}

// ptyClientQueue is how many pieces of output wait for one page before it is
// counted as too slow and dropped.
const ptyClientQueue = 256

// ptyClient is one page watching a terminal.
type ptyClient struct {
	ch chan []byte
	// behind is set, before ch is closed, when the page fell too far behind.
	behind bool
}

// fellBehind says whether the client was dropped for being too slow. Call it
// only after ch is closed.
func (c *ptyClient) fellBehind() bool { return c.behind }

func (m *managedPTY) subscribe() (replay []byte, client *ptyClient, unsubscribe func(), isClosed bool) {
	m.mu.Lock()
	defer m.mu.Unlock()

	replay = m.scrollback.snapshot()
	if m.closed {
		return replay, nil, func() {}, true
	}

	client = &ptyClient{ch: make(chan []byte, ptyClientQueue)}
	m.clients[client] = struct{}{}
	return replay, client, func() {
		m.mu.Lock()
		if _, ok := m.clients[client]; ok {
			delete(m.clients, client)
			close(client.ch)
		}
		m.mu.Unlock()
	}, false
}

func (m *managedPTY) write(p []byte) error {
	_, err := m.pty.Write(p)
	return err
}

func (m *managedPTY) resize(rows, cols uint16) error {
	return m.pty.Resize(rows, cols)
}

func (m *managedPTY) close() error {
	m.mu.Lock()
	m.closed = true
	m.mu.Unlock()
	return m.release()
}

// release closes the terminal device, once, whether the shell ended by itself or Urumi closes it.
func (m *managedPTY) release() error {
	var err error
	m.released.Do(func() {
		if m.cancel != nil {
			m.cancel()
		}
		err = m.pty.Close()
	})
	return err
}

// PTYHub multiplexes named interactive PTY sessions and retains a 256 KB scrollback buffer per terminal.
type PTYHub struct {
	mu      sync.Mutex
	terms   map[string]*managedPTY
	nextSeq uint64
}

// NewPTYHub creates an empty PTYHub.
func NewPTYHub() *PTYHub {
	return &PTYHub{
		terms: make(map[string]*managedPTY),
	}
}

func ptyKey(sessionID, targetID, termID string) string {
	return sessionID + "\x00" + targetID + "\x00" + termID
}

// GetOrCreate returns an active managedPTY for (sessionID, targetID, termID) or spawns a new one via drv.OpenPTY.
func (h *PTYHub) GetOrCreate(
	ctx context.Context,
	drv driver.Driver,
	target driver.TargetEndpoint,
	sessionID, targetID, termID string,
	opts driver.PTYOptions,
) (*managedPTY, error) {
	if termID == "" {
		termID = defaultTermID
	}
	if opts.Rows == 0 {
		opts.Rows = 24
	}
	if opts.Cols == 0 {
		opts.Cols = 80
	}

	key := ptyKey(sessionID, targetID, termID)

	h.mu.Lock()
	if existing, ok := h.terms[key]; ok {
		existing.mu.Lock()
		closed := existing.closed
		existing.mu.Unlock()
		if !closed {
			h.mu.Unlock()
			return existing, nil
		}
		delete(h.terms, key)
	}
	h.mu.Unlock()

	// Use a detached lifecycle context so HTTP request completion does not kill long-lived PTY processes.
	// It keeps ctx's values, such as the sandbox policy, but not its end.
	ptyCtx, ptyCancel := context.WithCancel(context.WithoutCancel(ctx))
	sess, err := drv.OpenPTY(ptyCtx, target, opts)
	if err != nil {
		ptyCancel()
		return nil, err
	}

	m := newManagedPTY(key, termID, sessionID, targetID, sess, ptyCancel)

	h.mu.Lock()
	// Check race: if another caller registered first while OpenPTY was in flight, keep the earlier one.
	if existing, ok := h.terms[key]; ok {
		existing.mu.Lock()
		closed := existing.closed
		existing.mu.Unlock()
		if !closed {
			h.mu.Unlock()
			_ = m.close()
			return existing, nil
		}
	}
	h.nextSeq++
	m.seq = h.nextSeq
	h.terms[key] = m
	h.mu.Unlock()

	return m, nil
}

// OpenTerminal names a terminal that is still open, so a page that comes back can reattach to it.
type OpenTerminal struct {
	TargetID string `json:"targetId"`
	TermID   string `json:"termId"`
}

// ListTerminals returns a session's open terminals, oldest first.
func (h *PTYHub) ListTerminals(sessionID string) []OpenTerminal {
	h.mu.Lock()
	var open []*managedPTY
	for _, m := range h.terms {
		if m.sessionID != sessionID {
			continue
		}
		m.mu.Lock()
		closed := m.closed
		m.mu.Unlock()
		if !closed {
			open = append(open, m)
		}
	}
	h.mu.Unlock()
	slices.SortFunc(open, func(a, b *managedPTY) int { return cmp.Compare(a.seq, b.seq) })
	out := make([]OpenTerminal, 0, len(open))
	for _, m := range open {
		out = append(out, OpenTerminal{TargetID: m.targetID, TermID: m.id})
	}
	return out
}

// CloseTerminal closes and removes a specific terminal from the hub.
func (h *PTYHub) CloseTerminal(sessionID, targetID, termID string) error {
	key := ptyKey(sessionID, targetID, termID)
	h.mu.Lock()
	m, ok := h.terms[key]
	if ok {
		delete(h.terms, key)
	}
	h.mu.Unlock()
	if !ok {
		return store.ErrNotFound
	}
	return m.close()
}

// CloseSession terminates all terminals belonging to a session.
func (h *PTYHub) CloseSession(sessionID string) {
	prefix := sessionID + "\x00"
	h.mu.Lock()
	var victim []*managedPTY
	for k, m := range h.terms {
		if strings.HasPrefix(k, prefix) {
			victim = append(victim, m)
			delete(h.terms, k)
		}
	}
	h.mu.Unlock()

	for _, m := range victim {
		_ = m.close()
	}
}

// CloseAll terminates all managed PTYs across all sessions.
func (h *PTYHub) CloseAll() {
	h.mu.Lock()
	var victim []*managedPTY
	for k, m := range h.terms {
		victim = append(victim, m)
		delete(h.terms, k)
	}
	h.mu.Unlock()

	for _, m := range victim {
		_ = m.close()
	}
}

const ptyTicketTTL = 30 * time.Second

type ptyTicketEntry struct {
	sessionID string
	targetID  string
	termID    string
	expiresAt time.Time
}

func (s *Server) prunePTYTicketsLocked(now time.Time) {
	for ticket, entry := range s.ptyTickets {
		if !now.Before(entry.expiresAt) {
			delete(s.ptyTickets, ticket)
		}
	}
}

func (s *Server) mintPTYTicket(sessionID, targetID, termID string) (string, error) {
	ticket, err := generateToken()
	if err != nil {
		return "", err
	}
	now := time.Now()
	s.ptyTicketsMu.Lock()
	if s.ptyTickets == nil {
		s.ptyTickets = make(map[string]ptyTicketEntry)
	}
	s.prunePTYTicketsLocked(now)
	s.ptyTickets[ticket] = ptyTicketEntry{
		sessionID: sessionID,
		targetID:  targetID,
		termID:    termID,
		expiresAt: now.Add(ptyTicketTTL),
	}
	s.ptyTicketsMu.Unlock()
	return ticket, nil
}

func (s *Server) consumePTYTicket(ticket, sessionID, targetID, termID string) bool {
	trimmed := strings.TrimSpace(ticket)
	if trimmed == "" {
		return false
	}
	now := time.Now()
	s.ptyTicketsMu.Lock()
	defer s.ptyTicketsMu.Unlock()
	s.prunePTYTicketsLocked(now)
	entry, ok := s.ptyTickets[trimmed]
	if !ok || entry.sessionID != sessionID || entry.targetID != targetID || entry.termID != termID {
		return false
	}
	delete(s.ptyTickets, trimmed)
	return now.Before(entry.expiresAt)
}

type createTerminalRequest struct {
	TermID string `json:"termId"`
	Rows   uint16 `json:"rows"`
	Cols   uint16 `json:"cols"`
}

func (s *Server) handleCreateTerminal(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("id")
	targetID := r.PathValue("target")

	var req createTerminalRequest
	if err := decodeJSONBodyOptional(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	termID := strings.TrimSpace(req.TermID)
	if termID == "" {
		buf := make([]byte, 4)
		_, _ = rand.Read(buf)
		termID = "term-" + hex.EncodeToString(buf)
	}

	drv, target, topo, err := s.resolveSessionTargetWithTopology(r.Context(), sessionID, targetID, labOpenStates)
	if err != nil {
		writeTargetResolveError(w, err)
		return
	}

	ptyOpts := driver.PTYOptions{
		Rows: req.Rows,
		Cols: req.Cols,
	}
	if driver.IsHostTarget(target) {
		ptyOpts.Env = topo.SessionEnv
		ptyOpts.CleanEnv = topo.CleanEnv
	}

	m, err := s.ptys.GetOrCreate(s.withSandbox(r.Context(), sessionID), drv, target, sessionID, targetID, termID, ptyOpts)
	if writeHostKeyError(w, err) {
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("open pty: %v", err))
		return
	}

	ticket, err := s.mintPTYTicket(sessionID, targetID, m.id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("issue pty ticket: %v", err))
		return
	}

	writeJSON(w, http.StatusCreated, map[string]any{
		"termId":   m.id,
		"targetId": targetID,
		"wsPath":   fmt.Sprintf("/api/sessions/%s/targets/%s/pty?termId=%s", sessionID, targetID, m.id),
		"ticket":   ticket,
	})
}

func (s *Server) handleListTerminals(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("id")
	if _, err := s.store.GetSession(r.Context(), sessionID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "session not found")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"terminals": s.ptys.ListTerminals(sessionID)})
}

func (s *Server) handleDeleteTerminal(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("id")
	targetID := r.PathValue("target")
	termID := r.PathValue("termID")

	if err := s.ptys.CloseTerminal(sessionID, targetID, termID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "terminal not found")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"closed": true, "termId": termID})
}

type ptyControlFrame struct {
	Type string `json:"type"`
	Rows uint16 `json:"rows"`
	Cols uint16 `json:"cols"`
}

func (s *Server) handlePTYWebSocket(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("id")
	targetID := r.PathValue("target")
	termID := strings.TrimSpace(r.URL.Query().Get("termId"))
	if termID == "" {
		termID = defaultTermID
	}

	if !tokenEqual(extractBearerToken(r), s.token) {
		origin := strings.TrimSpace(r.Header.Get("Origin"))
		if origin == "" || !isAllowedOriginForHost(origin, s.BoundIP(), s.Port()) {
			writeError(w, http.StatusForbidden, "origin not allowed")
			return
		}
		if !s.consumePTYTicket(r.URL.Query().Get("ticket"), sessionID, targetID, termID) {
			writeError(w, http.StatusUnauthorized, "invalid or expired terminal ticket")
			return
		}
	}

	rows := parseUint16Query(r.URL.Query().Get("rows"), 24)
	cols := parseUint16Query(r.URL.Query().Get("cols"), 80)

	drv, target, topo, err := s.resolveSessionTargetWithTopology(r.Context(), sessionID, targetID, labOpenStates)
	if err != nil {
		writeTargetResolveError(w, err)
		return
	}

	ptyOpts := driver.PTYOptions{
		Rows: rows,
		Cols: cols,
	}
	if driver.IsHostTarget(target) {
		ptyOpts.Env = topo.SessionEnv
		ptyOpts.CleanEnv = topo.CleanEnv
	}

	m, err := s.ptys.GetOrCreate(s.withSandbox(r.Context(), sessionID), drv, target, sessionID, targetID, termID, ptyOpts)
	if writeHostKeyError(w, err) {
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("open pty: %v", err))
		return
	}

	// Origin has already been strictly validated by withSecurity middleware.
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: true,
	})
	if err != nil {
		return
	}
	defer conn.CloseNow()
	// The browser splits pastes into much smaller messages.
	conn.SetReadLimit(1 << 20)

	replay, client, unsubscribe, closed := m.subscribe()
	defer unsubscribe()

	wsCtx, cancel := context.WithCancel(r.Context())
	defer cancel()

	if len(replay) > 0 {
		writeCtx, wCancel := context.WithTimeout(wsCtx, 5*time.Second)
		err := conn.Write(writeCtx, websocket.MessageBinary, replay)
		wCancel()
		if err != nil {
			return
		}
	}

	if closed {
		_ = conn.Close(websocket.StatusNormalClosure, "pty closed")
		return
	}

	writerDone := make(chan struct{})
	go func() {
		defer close(writerDone)
		for {
			select {
			case <-wsCtx.Done():
				return
			case chunk, ok := <-client.ch:
				if !ok {
					if client.fellBehind() {
						_ = conn.Close(ptyCloseBehind, "fell behind")
					} else {
						_ = conn.Close(websocket.StatusNormalClosure, "pty exited")
					}
					return
				}
				writeCtx, wCancel := context.WithTimeout(wsCtx, 5*time.Second)
				err := conn.Write(writeCtx, websocket.MessageBinary, chunk)
				wCancel()
				if err != nil {
					cancel()
					return
				}
			}
		}
	}()

	for {
		msgType, data, err := conn.Read(wsCtx)
		if err != nil {
			cancel()
			<-writerDone
			return
		}

		if msgType == websocket.MessageText {
			var ctrl ptyControlFrame
			if json.Unmarshal(data, &ctrl) == nil && ctrl.Type == "resize" {
				if ctrl.Rows > 0 && ctrl.Cols > 0 {
					_ = m.resize(ctrl.Rows, ctrl.Cols)
				}
				continue
			}
		}

		if len(data) > 0 {
			if err := m.write(data); err != nil {
				cancel()
				<-writerDone
				return
			}
		}
	}
}

// ptyCloseBehind is the close code for a page that fell too far behind the
// terminal's output. The page connects again straight away.
const ptyCloseBehind websocket.StatusCode = 4000

func parseUint16Query(raw string, fallback uint16) uint16 {
	if raw == "" {
		return fallback
	}
	v, err := strconv.ParseUint(raw, 10, 16)
	if err != nil || v == 0 {
		return fallback
	}
	return uint16(v)
}

var (
	errTargetNotFound  = errors.New("target not found")
	errLabNotAvailable = errors.New("the lab is not available now")
)

// Labs can be opened while the scenario runs and after a practice run that kept its lab. During a break
// the lab keeps running and open terminals and files stay usable, but nothing new can be opened.
var (
	labOpenStates = []engine.SessionState{engine.StateActive, engine.StateKept}
	labFileStates = []engine.SessionState{engine.StateActive, engine.StatePaused, engine.StateKept}
)

func (s *Server) resolveSessionTarget(ctx context.Context, sessionID, targetID string, allowed []engine.SessionState) (driver.Driver, driver.TargetEndpoint, error) {
	drv, target, _, err := s.resolveSessionTargetWithTopology(ctx, sessionID, targetID, allowed)
	return drv, target, err
}

func (s *Server) resolveSessionTargetWithTopology(ctx context.Context, sessionID, targetID string, allowed []engine.SessionState) (driver.Driver, driver.TargetEndpoint, sessionTopology, error) {
	rec, err := s.store.GetSession(ctx, sessionID)
	if err != nil {
		return nil, driver.TargetEndpoint{}, sessionTopology{}, err
	}
	if !slices.Contains(allowed, engine.SessionState(rec.State)) {
		return nil, driver.TargetEndpoint{}, sessionTopology{}, fmt.Errorf("%w (the session is %q)", errLabNotAvailable, rec.State)
	}

	var topo sessionTopology
	s.mu.RLock()
	ls := s.sessions[sessionID]
	if ls != nil {
		topo = ls.topology
	}
	s.mu.RUnlock()

	if len(topo.Targets) == 0 && rec.TopologyJSON != "" && rec.TopologyJSON != "{}" {
		if err := json.Unmarshal([]byte(rec.TopologyJSON), &topo); err != nil {
			return nil, driver.TargetEndpoint{}, sessionTopology{}, fmt.Errorf("parse session topology: %w", err)
		}
	}

	target, ok := topo.TargetByID(targetID)
	if !ok {
		return nil, driver.TargetEndpoint{}, sessionTopology{}, fmt.Errorf("%w: %s", errTargetNotFound, targetID)
	}

	drv, ok := s.drivers.Get(rec.Driver)
	if !ok {
		return nil, driver.TargetEndpoint{}, sessionTopology{}, fmt.Errorf("driver %q not registered", rec.Driver)
	}
	return drv, target, topo, nil
}

func writeTargetResolveError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "session not found")
	case errors.Is(err, errLabNotAvailable):
		writeError(w, http.StatusConflict, err.Error())
	case errors.Is(err, errTargetNotFound):
		writeError(w, http.StatusNotFound, err.Error())
	default:
		writeError(w, http.StatusInternalServerError, err.Error())
	}
}
