package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// ErrNotFound is returned when a requested record does not exist.
var ErrNotFound = errors.New("record not found")

// ErrStateChanged is returned when a session left the expected state before an update applied.
var ErrStateChanged = errors.New("session state changed concurrently")

// SessionRecord stores persisted state for a scenario or practice session.
type SessionRecord struct {
	ID string `json:"id"`
	// PackID and PackVersion are the installed pack's. A scenario is known by PackID and ScenarioID together.
	PackID          string `json:"packId"`
	PackVersion     string `json:"packVersion"`
	ScenarioID      string `json:"scenarioId"`
	ScenarioVersion string `json:"scenarioVersion"`
	// PackDir is the scenario's folder.
	PackDir string `json:"packDir"`
	// PackHash identifies the pack's files when the session started.
	PackHash              string     `json:"packHash,omitempty"`
	Profile               string     `json:"profile"`
	Driver                string     `json:"driver"`
	Mode                  string     `json:"mode"`
	State                 string     `json:"state"`
	DurationSeconds       int        `json:"durationSeconds"`
	RemainingSeconds      int        `json:"remainingSeconds"`
	BreaksUsed            int        `json:"breaksUsed"`
	MaxBreaks             int        `json:"maxBreaks"`
	BreakRemainingSeconds int        `json:"breakRemainingSeconds"`
	TopologyJSON          string     `json:"-"`
	ErrorMessage          string     `json:"errorMessage,omitempty"`
	StartedAt             *time.Time `json:"startedAt,omitempty"`
	FinishedAt            *time.Time `json:"finishedAt,omitempty"`
	CreatedAt             time.Time  `json:"createdAt"`
	UpdatedAt             time.Time  `json:"updatedAt"`
	// OwnerPID and OwnerStartTime identify the process that runs this session.
	OwnerPID       int    `json:"-"`
	OwnerStartTime string `json:"-"`
}

// AnswerRecord stores candidate answers, flags, notes, and time spent for a question.
type AnswerRecord struct {
	SessionID        string    `json:"sessionId"`
	QuestionID       string    `json:"questionId"`
	Selected         []string  `json:"selected"`
	TextAnswer       string    `json:"textAnswer"`
	Flagged          bool      `json:"flagged"`
	Notes            string    `json:"notes"`
	Steps            []bool    `json:"steps"`
	TimeSpentSeconds int       `json:"timeSpentSeconds"`
	UpdatedAt        time.Time `json:"updatedAt"`
}

// ReportRecord stores the serialized grading report for a completed session.
type ReportRecord struct {
	SessionID     string    `json:"sessionId"`
	SchemaVersion string    `json:"schemaVersion"`
	Passed        bool      `json:"passed"`
	Score         float64   `json:"score"`
	MaxScore      float64   `json:"maxScore"`
	Percentage    float64   `json:"percentage"`
	ReportJSON    string    `json:"reportJson"`
	CreatedAt     time.Time `json:"createdAt"`
}

// InstalledPackRecord stores metadata for an installed pack.
type InstalledPackRecord struct {
	ID         string `json:"id"`
	Title      string `json:"title"`
	Version    string `json:"version"`
	SourceType string `json:"sourceType"`
	SourceURL  string `json:"sourceUrl,omitempty"`
	// Commit is the Git commit that is installed.
	Commit       string    `json:"commit,omitempty"`
	LocalPath    string    `json:"localPath"`
	ManifestJSON string    `json:"manifestJson"`
	InstalledAt  time.Time `json:"installedAt"`
	UpdatedAt    time.Time `json:"updatedAt"`
}

// CatalogSourceRecord persists a subscribed catalog and its cached JSON.
type CatalogSourceRecord struct {
	URL       string    `json:"url"`
	Name      string    `json:"name"`
	ETag      string    `json:"etag,omitempty"`
	IndexJSON string    `json:"indexJson"`
	SyncedAt  time.Time `json:"syncedAt"`
}

func formatTime(t time.Time) string {
	return t.UTC().Format(time.RFC3339Nano)
}

func formatNullTime(t *time.Time) sql.NullString {
	if t == nil {
		return sql.NullString{}
	}
	return sql.NullString{String: formatTime(*t), Valid: true}
}

func parseTime(raw string) (time.Time, error) {
	return time.Parse(time.RFC3339Nano, raw)
}

func parseNullTime(ns sql.NullString) (*time.Time, error) {
	if !ns.Valid || ns.String == "" {
		return nil, nil
	}
	t, err := parseTime(ns.String)
	if err != nil {
		return nil, err
	}
	return &t, nil
}

// CreateSession inserts a new session row.
func (s *Store) CreateSession(ctx context.Context, rec *SessionRecord) error {
	now := time.Now().UTC()
	if rec.CreatedAt.IsZero() {
		rec.CreatedAt = now
	}
	if rec.UpdatedAt.IsZero() {
		rec.UpdatedAt = now
	}
	if rec.TopologyJSON == "" {
		rec.TopologyJSON = "{}"
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO sessions (
			id, pack_id, pack_version, pack_dir, profile, driver, mode, state,
			duration_seconds, remaining_seconds, breaks_used, max_breaks, break_remaining_seconds,
			topology_json, error_message, started_at, finished_at, created_at, updated_at, owner_pid, owner_start_time, pack_hash, scenario_id, scenario_version
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		rec.ID, rec.PackID, rec.PackVersion, rec.PackDir, rec.Profile, rec.Driver, rec.Mode, rec.State,
		rec.DurationSeconds, rec.RemainingSeconds, rec.BreaksUsed, rec.MaxBreaks, rec.BreakRemainingSeconds,
		rec.TopologyJSON, rec.ErrorMessage, formatNullTime(rec.StartedAt), formatNullTime(rec.FinishedAt),
		formatTime(rec.CreatedAt), formatTime(rec.UpdatedAt), rec.OwnerPID, rec.OwnerStartTime, rec.PackHash,
		rec.ScenarioID, rec.ScenarioVersion,
	)
	if err != nil {
		return fmt.Errorf("insert session: %w", err)
	}
	return nil
}

// GetSession retrieves a session by ID.
func (s *Store) GetSession(ctx context.Context, id string) (*SessionRecord, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT id, pack_id, pack_version, pack_dir, profile, driver, mode, state,
			duration_seconds, remaining_seconds, breaks_used, max_breaks, break_remaining_seconds,
			topology_json, error_message, started_at, finished_at, created_at, updated_at, owner_pid, owner_start_time, pack_hash, scenario_id, scenario_version
		FROM sessions WHERE id = ?`, id)
	return scanSession(row)
}

// ListSessions returns all sessions ordered newest first.
func (s *Store) ListSessions(ctx context.Context) ([]SessionRecord, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, pack_id, pack_version, pack_dir, profile, driver, mode, state,
			duration_seconds, remaining_seconds, breaks_used, max_breaks, break_remaining_seconds,
			topology_json, error_message, started_at, finished_at, created_at, updated_at, owner_pid, owner_start_time, pack_hash, scenario_id, scenario_version
		FROM sessions ORDER BY created_at DESC`)
	if err != nil {
		return nil, fmt.Errorf("list sessions: %w", err)
	}
	defer rows.Close()
	return collectSessions(rows)
}

// ListActiveOrOrphanedSessions returns sessions whose infrastructure may still exist, including
// finished ones whose lab the candidate chose to keep.
func (s *Store) ListActiveOrOrphanedSessions(ctx context.Context) ([]SessionRecord, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, pack_id, pack_version, pack_dir, profile, driver, mode, state,
			duration_seconds, remaining_seconds, breaks_used, max_breaks, break_remaining_seconds,
			topology_json, error_message, started_at, finished_at, created_at, updated_at, owner_pid, owner_start_time, pack_hash, scenario_id, scenario_version
		FROM sessions
		WHERE state IN ('provisioning', 'active', 'paused', 'grading', 'cleaning_up', 'orphaned', 'kept')
		ORDER BY created_at DESC`)
	if err != nil {
		return nil, fmt.Errorf("list active/orphaned sessions: %w", err)
	}
	defer rows.Close()
	return collectSessions(rows)
}

// UpdateSessionState updates the session state, optional error message, and timestamps.
func (s *Store) UpdateSessionState(ctx context.Context, id, state, errMsg string, startedAt, finishedAt *time.Time) error {
	now := formatTime(time.Now().UTC())
	res, err := s.db.ExecContext(ctx, `
		UPDATE sessions
		SET state = ?,
			error_message = ?,
			started_at = COALESCE(?, started_at),
			finished_at = COALESCE(?, finished_at),
			updated_at = ?
		WHERE id = ?`,
		state, errMsg, formatNullTime(startedAt), formatNullTime(finishedAt), now, id,
	)
	if err != nil {
		return fmt.Errorf("update session state: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// CompareAndSetSessionState moves a session from one state to another only if it is still in the
// expected state, so that concurrent requests and processes cannot both make the same transition.
func (s *Store) CompareAndSetSessionState(ctx context.Context, id, from, to, errMsg string, startedAt, finishedAt *time.Time) error {
	res, err := s.db.ExecContext(ctx, `
		UPDATE sessions
		SET state = ?,
			error_message = ?,
			started_at = COALESCE(?, started_at),
			finished_at = COALESCE(?, finished_at),
			updated_at = ?
		WHERE id = ? AND state = ?`,
		to, errMsg, formatNullTime(startedAt), formatNullTime(finishedAt), formatTime(time.Now().UTC()), id, from,
	)
	if err != nil {
		return fmt.Errorf("update session state: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrStateChanged
	}
	return nil
}

// ClaimSession makes a new process the owner of rec's session. It fails with ErrStateChanged if
// another process claimed the session first.
func (s *Store) ClaimSession(ctx context.Context, rec *SessionRecord, pid int, startTime string) error {
	res, err := s.db.ExecContext(ctx, `
		UPDATE sessions SET owner_pid = ?, owner_start_time = ?
		WHERE id = ? AND owner_pid = ? AND owner_start_time = ?`,
		pid, startTime, rec.ID, rec.OwnerPID, rec.OwnerStartTime,
	)
	if err != nil {
		return fmt.Errorf("claim session: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrStateChanged
	}
	rec.OwnerPID, rec.OwnerStartTime = pid, startTime
	return nil
}

// UpdateTimerCheckpoint persists remaining scenario/break time and breaks used.
func (s *Store) UpdateTimerCheckpoint(ctx context.Context, id string, remainingSec, breaksUsed, breakRemainingSec int) error {
	now := formatTime(time.Now().UTC())
	res, err := s.db.ExecContext(ctx, `
		UPDATE sessions
		SET remaining_seconds = ?, breaks_used = ?, break_remaining_seconds = ?, updated_at = ?
		WHERE id = ?`,
		remainingSec, breaksUsed, breakRemainingSec, now, id,
	)
	if err != nil {
		return fmt.Errorf("update timer checkpoint: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// SaveTopology persists the JSON-serialized runtime topology for a session.
func (s *Store) SaveTopology(ctx context.Context, id, topologyJSON string) error {
	now := formatTime(time.Now().UTC())
	res, err := s.db.ExecContext(ctx, `UPDATE sessions SET topology_json = ?, updated_at = ? WHERE id = ?`, topologyJSON, now, id)
	if err != nil {
		return fmt.Errorf("save topology: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// AddQuestionTime adds seconds to the time spent on a question, creating its answer record if needed.
func (s *Store) AddQuestionTime(ctx context.Context, sessionID, questionID string, seconds int) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO session_answers (session_id, question_id, time_spent_seconds, updated_at)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(session_id, question_id) DO UPDATE SET
			time_spent_seconds = time_spent_seconds + excluded.time_spent_seconds`,
		sessionID, questionID, seconds, formatTime(time.Now().UTC()),
	)
	if err != nil {
		return fmt.Errorf("add question time: %w", err)
	}
	return nil
}

// UpsertAnswer inserts or updates candidate response state for a question. Time spent belongs to
// the session timer (see AddQuestionTime): an update leaves it alone and reads it back into ans.
func (s *Store) UpsertAnswer(ctx context.Context, ans *AnswerRecord) error {
	now := time.Now().UTC()
	if ans.UpdatedAt.IsZero() {
		ans.UpdatedAt = now
	}
	selBytes, err := json.Marshal(ans.Selected)
	if err != nil {
		return err
	}
	if ans.Selected == nil {
		selBytes = []byte("[]")
	}
	stepsBytes, err := json.Marshal(ans.Steps)
	if err != nil {
		return err
	}
	if ans.Steps == nil {
		stepsBytes = []byte("[]")
	}
	flagged := 0
	if ans.Flagged {
		flagged = 1
	}

	err = s.db.QueryRowContext(ctx, `
		INSERT INTO session_answers (
			session_id, question_id, selected_json, text_answer, flagged, notes, steps_json, time_spent_seconds, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(session_id, question_id) DO UPDATE SET
			selected_json = excluded.selected_json,
			text_answer = excluded.text_answer,
			flagged = excluded.flagged,
			notes = excluded.notes,
			steps_json = excluded.steps_json,
			updated_at = excluded.updated_at
		RETURNING time_spent_seconds`,
		ans.SessionID, ans.QuestionID, string(selBytes), ans.TextAnswer, flagged, ans.Notes, string(stepsBytes), ans.TimeSpentSeconds, formatTime(ans.UpdatedAt),
	).Scan(&ans.TimeSpentSeconds)
	if err != nil {
		return fmt.Errorf("upsert answer: %w", err)
	}
	return nil
}

// ListAnswers retrieves all saved answers for a session.
func (s *Store) ListAnswers(ctx context.Context, sessionID string) ([]AnswerRecord, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT session_id, question_id, selected_json, text_answer, flagged, notes, steps_json, time_spent_seconds, updated_at
		FROM session_answers WHERE session_id = ? ORDER BY question_id ASC`, sessionID)
	if err != nil {
		return nil, fmt.Errorf("list answers: %w", err)
	}
	defer rows.Close()

	var out []AnswerRecord
	for rows.Next() {
		var r AnswerRecord
		var selRaw, stepsRaw, updatedRaw string
		var flaggedInt int
		if err := rows.Scan(&r.SessionID, &r.QuestionID, &selRaw, &r.TextAnswer, &flaggedInt, &r.Notes, &stepsRaw, &r.TimeSpentSeconds, &updatedRaw); err != nil {
			return nil, err
		}
		r.Flagged = flaggedInt != 0
		_ = json.Unmarshal([]byte(selRaw), &r.Selected)
		_ = json.Unmarshal([]byte(stepsRaw), &r.Steps)
		if t, err := parseTime(updatedRaw); err == nil {
			r.UpdatedAt = t
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// SaveReport persists the grading report for a session. The first report is final: later ones for
// the same session are ignored, because they may come from grading a lab that is being torn down.
func (s *Store) SaveReport(ctx context.Context, rep *ReportRecord) error {
	now := time.Now().UTC()
	if rep.CreatedAt.IsZero() {
		rep.CreatedAt = now
	}
	passed := 0
	if rep.Passed {
		passed = 1
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO session_reports (
			session_id, schema_version, passed, score, max_score, percentage, report_json, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(session_id) DO NOTHING`,
		rep.SessionID, rep.SchemaVersion, passed, rep.Score, rep.MaxScore, rep.Percentage, rep.ReportJSON, formatTime(rep.CreatedAt),
	)
	if err != nil {
		return fmt.Errorf("save report: %w", err)
	}
	return nil
}

// GetReport retrieves a grading report by session ID.
func (s *Store) GetReport(ctx context.Context, sessionID string) (*ReportRecord, error) {
	var r ReportRecord
	var passedInt int
	var createdRaw string
	err := s.db.QueryRowContext(ctx, `
		SELECT session_id, schema_version, passed, score, max_score, percentage, report_json, created_at
		FROM session_reports WHERE session_id = ?`, sessionID).
		Scan(&r.SessionID, &r.SchemaVersion, &passedInt, &r.Score, &r.MaxScore, &r.Percentage, &r.ReportJSON, &createdRaw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get report: %w", err)
	}
	r.Passed = passedInt != 0
	r.CreatedAt, _ = parseTime(createdRaw)
	return &r, nil
}

// ListReports returns all persisted grading reports keyed by session ID.
func (s *Store) ListReports(ctx context.Context) (map[string]ReportRecord, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT session_id, schema_version, passed, score, max_score, percentage, report_json, created_at
		FROM session_reports ORDER BY created_at DESC`)
	if err != nil {
		return nil, fmt.Errorf("list reports: %w", err)
	}
	defer rows.Close()

	out := make(map[string]ReportRecord)
	for rows.Next() {
		var r ReportRecord
		var passedInt int
		var createdRaw string
		if err := rows.Scan(&r.SessionID, &r.SchemaVersion, &passedInt, &r.Score, &r.MaxScore, &r.Percentage, &r.ReportJSON, &createdRaw); err != nil {
			return nil, err
		}
		r.Passed = passedInt != 0
		r.CreatedAt, _ = parseTime(createdRaw)
		out[r.SessionID] = r
	}
	return out, rows.Err()
}

// ReplacePackAddress changes where an installed pack comes from, also in the copy from before the last upgrade.
func (s *Store) ReplacePackAddress(ctx context.Context, id, url string) error {
	const query = `UPDATE installed_packs SET source_url = ? WHERE id = ?`
	// The copy first: if this stops halfway, the database still shows that there is something to replace.
	if err := s.editCopy(ctx, query, url, id); err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx, query, url, id); err != nil {
		return fmt.Errorf("replace pack address: %w", err)
	}
	return nil
}

// UpsertInstalledPack saves or updates an installed pack entry.
func (s *Store) UpsertInstalledPack(ctx context.Context, rec *InstalledPackRecord) error {
	now := time.Now().UTC()
	if rec.InstalledAt.IsZero() {
		rec.InstalledAt = now
	}
	rec.UpdatedAt = now
	if rec.ManifestJSON == "" {
		rec.ManifestJSON = "{}"
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO installed_packs (
			id, title, version, source_type, source_url, local_path, manifest_json, installed_at, updated_at, commit_sha
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			title = excluded.title,
			version = excluded.version,
			source_type = excluded.source_type,
			source_url = excluded.source_url,
			local_path = excluded.local_path,
			manifest_json = excluded.manifest_json,
			updated_at = excluded.updated_at,
			commit_sha = excluded.commit_sha`,
		rec.ID, rec.Title, rec.Version, rec.SourceType, rec.SourceURL, rec.LocalPath, rec.ManifestJSON, formatTime(rec.InstalledAt), formatTime(rec.UpdatedAt), rec.Commit,
	)
	if err != nil {
		return fmt.Errorf("upsert installed pack: %w", err)
	}
	return nil
}

// ListInstalledPacks returns all installed packs sorted by title.
func (s *Store) ListInstalledPacks(ctx context.Context) ([]InstalledPackRecord, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, title, version, source_type, source_url, local_path, manifest_json, installed_at, updated_at, commit_sha
		FROM installed_packs ORDER BY title ASC`)
	if err != nil {
		return nil, fmt.Errorf("list installed packs: %w", err)
	}
	defer rows.Close()

	var out []InstalledPackRecord
	for rows.Next() {
		var r InstalledPackRecord
		var instRaw, updRaw string
		if err := rows.Scan(&r.ID, &r.Title, &r.Version, &r.SourceType, &r.SourceURL, &r.LocalPath, &r.ManifestJSON, &instRaw, &updRaw, &r.Commit); err != nil {
			return nil, err
		}
		r.InstalledAt, _ = parseTime(instRaw)
		r.UpdatedAt, _ = parseTime(updRaw)
		out = append(out, r)
	}
	return out, rows.Err()
}

// GetInstalledPack loads a single installed pack record by ID.
func (s *Store) GetInstalledPack(ctx context.Context, id string) (*InstalledPackRecord, error) {
	var r InstalledPackRecord
	var instRaw, updRaw string
	err := s.db.QueryRowContext(ctx, `
		SELECT id, title, version, source_type, source_url, local_path, manifest_json, installed_at, updated_at, commit_sha
		FROM installed_packs WHERE id = ?`, id).
		Scan(&r.ID, &r.Title, &r.Version, &r.SourceType, &r.SourceURL, &r.LocalPath, &r.ManifestJSON, &instRaw, &updRaw, &r.Commit)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get installed pack: %w", err)
	}
	r.InstalledAt, _ = parseTime(instRaw)
	r.UpdatedAt, _ = parseTime(updRaw)
	return &r, nil
}

// DeleteInstalledPack removes an installed pack entry by ID.
func (s *Store) DeleteInstalledPack(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM installed_packs WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("delete installed pack: %w", err)
	}
	affected, _ := res.RowsAffected()
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

// UpsertCatalogSource inserts or updates a catalog subscription and its cached index JSON.
func (s *Store) UpsertCatalogSource(ctx context.Context, rec *CatalogSourceRecord) error {
	if rec.SyncedAt.IsZero() {
		rec.SyncedAt = time.Now().UTC()
	}
	if rec.IndexJSON == "" {
		rec.IndexJSON = "{}"
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO catalog_sources (url, name, etag, index_json, synced_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(url) DO UPDATE SET
			name = excluded.name,
			etag = excluded.etag,
			index_json = excluded.index_json,
			synced_at = excluded.synced_at`,
		rec.URL, rec.Name, rec.ETag, rec.IndexJSON, formatTime(rec.SyncedAt),
	)
	if err != nil {
		return fmt.Errorf("upsert catalog source: %w", err)
	}
	return nil
}

// ListCatalogSources returns all subscribed catalog indexes sorted by name.
func (s *Store) ListCatalogSources(ctx context.Context) ([]CatalogSourceRecord, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT url, name, etag, index_json, synced_at
		FROM catalog_sources ORDER BY name ASC, url ASC`)
	if err != nil {
		return nil, fmt.Errorf("list catalog sources: %w", err)
	}
	defer rows.Close()

	var out []CatalogSourceRecord
	for rows.Next() {
		var r CatalogSourceRecord
		var syncedRaw string
		if err := rows.Scan(&r.URL, &r.Name, &r.ETag, &r.IndexJSON, &syncedRaw); err != nil {
			return nil, err
		}
		r.SyncedAt, _ = parseTime(syncedRaw)
		out = append(out, r)
	}
	return out, rows.Err()
}

// DeleteCatalogSource removes a subscribed catalog by URL.
func (s *Store) DeleteCatalogSource(ctx context.Context, url string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM catalog_sources WHERE url = ?`, url)
	if err != nil {
		return fmt.Errorf("delete catalog source: %w", err)
	}
	affected, _ := res.RowsAffected()
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

type scannable interface {
	Scan(dest ...any) error
}

func scanSession(row scannable) (*SessionRecord, error) {
	var r SessionRecord
	var started, finished sql.NullString
	var createdRaw, updatedRaw string
	err := row.Scan(
		&r.ID, &r.PackID, &r.PackVersion, &r.PackDir, &r.Profile, &r.Driver, &r.Mode, &r.State,
		&r.DurationSeconds, &r.RemainingSeconds, &r.BreaksUsed, &r.MaxBreaks, &r.BreakRemainingSeconds,
		&r.TopologyJSON, &r.ErrorMessage, &started, &finished, &createdRaw, &updatedRaw, &r.OwnerPID, &r.OwnerStartTime, &r.PackHash,
		&r.ScenarioID, &r.ScenarioVersion,
	)
	r.Mode = NormalizeMode(r.Mode)
	if r.ScenarioID == "" {
		r.ScenarioID = r.PackID
	}
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	r.StartedAt, _ = parseNullTime(started)
	r.FinishedAt, _ = parseNullTime(finished)
	r.CreatedAt, _ = parseTime(createdRaw)
	r.UpdatedAt, _ = parseTime(updatedRaw)
	return &r, nil
}

func collectSessions(rows *sql.Rows) ([]SessionRecord, error) {
	var out []SessionRecord
	for rows.Next() {
		rec, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *rec)
	}
	return out, rows.Err()
}
