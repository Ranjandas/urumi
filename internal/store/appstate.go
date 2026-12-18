package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// GetAppState returns the value stored under key, and whether there is one.
func (s *Store) GetAppState(ctx context.Context, key string) (string, bool, error) {
	var value string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM app_state WHERE key = ?`, key).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("read app state %q: %w", key, err)
	}
	return value, true, nil
}

// SetAppStateOnce stores value under key unless the key is already set, and reports whether it stored it. Two
// callers at once can't both win.
func (s *Store) SetAppStateOnce(ctx context.Context, key, value string) (bool, error) {
	res, err := s.db.ExecContext(ctx, `INSERT INTO app_state (key, value, updated_at) VALUES (?, ?, ?) ON CONFLICT(key) DO NOTHING`,
		key, value, formatTime(time.Now()))
	if err != nil {
		return false, fmt.Errorf("write app state %q: %w", key, err)
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}
