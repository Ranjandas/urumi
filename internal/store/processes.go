package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

// SessionProcessRecord tracks a supervised lab process or its supervisor daemon.
type SessionProcessRecord struct {
	SessionID    string    `json:"sessionId"`
	Name         string    `json:"name"`
	Role         string    `json:"role"`
	PID          int       `json:"pid"`
	PGID         int       `json:"pgid"`
	StartTime    string    `json:"startTime"`
	Command      string    `json:"command,omitempty"`
	LogPath      string    `json:"logPath,omitempty"`
	State        string    `json:"state"`
	ExitCode     *int      `json:"exitCode,omitempty"`
	ErrorMessage string    `json:"errorMessage,omitempty"`
	CreatedAt    time.Time `json:"createdAt"`
	UpdatedAt    time.Time `json:"updatedAt"`
}

func formatNullInt(v *int) sql.NullInt64 {
	if v == nil {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: int64(*v), Valid: true}
}

func parseNullInt(ni sql.NullInt64) *int {
	if !ni.Valid {
		return nil
	}
	v := int(ni.Int64)
	return &v
}

// UpsertSessionProcess inserts or updates a supervised process record.
func (s *Store) UpsertSessionProcess(ctx context.Context, rec *SessionProcessRecord) error {
	now := time.Now().UTC()
	if rec.CreatedAt.IsZero() {
		rec.CreatedAt = now
	}
	rec.UpdatedAt = now
	role := rec.Role
	if role == "" {
		role = "process"
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO session_processes (
			session_id, name, role, pid, pgid, start_time, command, log_path,
			state, exit_code, error_message, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(session_id, name) DO UPDATE SET
			role = excluded.role,
			pid = excluded.pid,
			pgid = excluded.pgid,
			start_time = excluded.start_time,
			command = excluded.command,
			log_path = excluded.log_path,
			state = excluded.state,
			exit_code = excluded.exit_code,
			error_message = excluded.error_message,
			updated_at = excluded.updated_at`,
		rec.SessionID, rec.Name, role, rec.PID, rec.PGID, rec.StartTime, rec.Command, rec.LogPath,
		rec.State, formatNullInt(rec.ExitCode), rec.ErrorMessage,
		formatTime(rec.CreatedAt), formatTime(rec.UpdatedAt),
	)
	if err != nil {
		return fmt.Errorf("upsert session process (%s/%s): %w", rec.SessionID, rec.Name, err)
	}
	return nil
}

// UpdateSessionProcessState updates the state, optional exit code, and optional error message for a process.
func (s *Store) UpdateSessionProcessState(ctx context.Context, sessionID, name, state string, exitCode *int, errMsg string) error {
	now := formatTime(time.Now().UTC())
	var res sql.Result
	var err error
	if exitCode != nil {
		res, err = s.db.ExecContext(ctx, `
			UPDATE session_processes
			SET state = ?, exit_code = ?, error_message = ?, updated_at = ?
			WHERE session_id = ? AND name = ?`,
			state, int64(*exitCode), errMsg, now, sessionID, name,
		)
	} else {
		res, err = s.db.ExecContext(ctx, `
			UPDATE session_processes
			SET state = ?, error_message = ?, updated_at = ?
			WHERE session_id = ? AND name = ?`,
			state, errMsg, now, sessionID, name,
		)
	}
	if err != nil {
		return fmt.Errorf("update session process (%s/%s): %w", sessionID, name, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ListSessionProcesses lists all recorded processes for a session in creation order.
func (s *Store) ListSessionProcesses(ctx context.Context, sessionID string) ([]SessionProcessRecord, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT session_id, name, role, pid, pgid, start_time, command, log_path,
		       state, exit_code, error_message, created_at, updated_at
		FROM session_processes
		WHERE session_id = ?
		ORDER BY created_at ASC, name ASC`,
		sessionID,
	)
	if err != nil {
		return nil, fmt.Errorf("list session processes %q: %w", sessionID, err)
	}
	defer rows.Close()
	return scanSessionProcessRows(rows)
}

// ListActiveSessionProcesses lists all process records currently in state 'running'.
func (s *Store) ListActiveSessionProcesses(ctx context.Context) ([]SessionProcessRecord, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT session_id, name, role, pid, pgid, start_time, command, log_path,
		       state, exit_code, error_message, created_at, updated_at
		FROM session_processes
		WHERE state = 'running'
		ORDER BY session_id ASC, created_at ASC, name ASC`,
	)
	if err != nil {
		return nil, fmt.Errorf("list active session processes: %w", err)
	}
	defer rows.Close()
	return scanSessionProcessRows(rows)
}

func scanSessionProcessRows(rows *sql.Rows) ([]SessionProcessRecord, error) {
	var out []SessionProcessRecord
	for rows.Next() {
		var rec SessionProcessRecord
		var exitCode sql.NullInt64
		var createdRaw, updatedRaw string
		if err := rows.Scan(
			&rec.SessionID, &rec.Name, &rec.Role, &rec.PID, &rec.PGID, &rec.StartTime,
			&rec.Command, &rec.LogPath, &rec.State, &exitCode, &rec.ErrorMessage,
			&createdRaw, &updatedRaw,
		); err != nil {
			return nil, fmt.Errorf("scan session process row: %w", err)
		}
		rec.ExitCode = parseNullInt(exitCode)
		if t, err := parseTime(createdRaw); err == nil {
			rec.CreatedAt = t
		}
		if t, err := parseTime(updatedRaw); err == nil {
			rec.UpdatedAt = t
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}
