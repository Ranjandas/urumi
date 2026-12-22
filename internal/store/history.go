package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// ErrSessionInUse is returned when a session cannot be deleted because its lab may still exist.
var ErrSessionInUse = errors.New("the session is not finished, or its lab is still there")

// DeleteSession removes a finished session with its answers, report and process records.
func (s *Store) DeleteSession(ctx context.Context, id string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE id = ? AND state IN ('completed', 'abandoned', 'failed')`, id)
	if err != nil {
		return fmt.Errorf("delete session: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		var found int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(1) FROM sessions WHERE id = ?`, id).Scan(&found); err != nil {
			return err
		}
		if found == 0 {
			return ErrNotFound
		}
		return ErrSessionInUse
	}
	// Named one by one, not left to foreign keys: process records have none, because pack test records
	// processes without a session, and answers and notes are private.
	for _, table := range []string{"session_answers", "session_reports", "session_processes"} {
		if _, err := tx.ExecContext(ctx, `DELETE FROM `+table+` WHERE session_id = ?`, id); err != nil {
			return fmt.Errorf("delete from %s: %w", table, err)
		}
		if err := s.editCopy(ctx, `DELETE FROM `+table+` WHERE session_id = ?`, id); err != nil {
			return err
		}
	}
	if err := s.editCopy(ctx, `DELETE FROM sessions WHERE id = ?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

// IsSourceTrusted reports whether the user has agreed to run packs from source.
func (s *Store) IsSourceTrusted(ctx context.Context, source string) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM trusted_sources WHERE source = ?`, source).Scan(&n)
	return n > 0, err
}

// TrustSource remembers that the user agreed to run packs from source.
func (s *Store) TrustSource(ctx context.Context, source string) error {
	_, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO trusted_sources (source, trusted_at) VALUES (?, ?)`, source, formatTime(time.Now()))
	return err
}

// SandboxGrant returns what the person let a profile reach beyond the sandbox's defaults, as the JSON that
// SetSandboxGrant kept, or "" if they haven't been asked.
func (s *Store) SandboxGrant(ctx context.Context, source, packID, profile string) (string, error) {
	var grant string
	err := s.db.QueryRowContext(ctx, `SELECT grant_json FROM sandbox_grants WHERE source = ? AND pack_id = ? AND profile = ?`,
		source, packID, profile).Scan(&grant)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return grant, err
}

// SetSandboxGrant keeps what the person let a profile reach.
func (s *Store) SetSandboxGrant(ctx context.Context, source, packID, profile, grantJSON string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO sandbox_grants (source, pack_id, profile, grant_json, granted_at) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (source, pack_id, profile) DO UPDATE SET grant_json = excluded.grant_json, granted_at = excluded.granted_at`,
		source, packID, profile, grantJSON, formatTime(time.Now()))
	return err
}
