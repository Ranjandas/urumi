package store

import (
	"context"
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
	// Answers and reports go with the session. Process records have no foreign key, because
	// pack test records processes without a session.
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
	if _, err := tx.ExecContext(ctx, `DELETE FROM session_processes WHERE session_id = ?`, id); err != nil {
		return fmt.Errorf("delete session processes: %w", err)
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
