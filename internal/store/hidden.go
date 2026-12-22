package store

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// SetPackItemHidden marks a pack (when itemID is "") or a single scenario inside it as hidden or visible.
func (s *Store) SetPackItemHidden(ctx context.Context, packID, itemID string, hidden bool) error {
	packID = strings.TrimSpace(packID)
	itemID = strings.TrimSpace(itemID)
	if packID == "" {
		return fmt.Errorf("pack ID is required")
	}
	if hidden {
		now := time.Now().UTC().Format(time.RFC3339Nano)
		_, err := s.db.ExecContext(ctx,
			`INSERT INTO pack_hidden_items (pack_id, item_id, hidden_at)
			 VALUES (?, ?, ?)
			 ON CONFLICT(pack_id, item_id) DO UPDATE SET hidden_at = excluded.hidden_at`,
			packID, itemID, now,
		)
		return err
	}
	_, err := s.db.ExecContext(ctx,
		`DELETE FROM pack_hidden_items WHERE pack_id = ? AND item_id = ?`,
		packID, itemID,
	)
	return err
}

// ListHiddenItems returns hidden visibility overrides keyed by pack ID -> item ID (where "" means the whole pack).
func (s *Store) ListHiddenItems(ctx context.Context) (map[string]map[string]bool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT pack_id, item_id FROM pack_hidden_items`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make(map[string]map[string]bool)
	for rows.Next() {
		var packID, itemID string
		if err := rows.Scan(&packID, &itemID); err != nil {
			return nil, err
		}
		if out[packID] == nil {
			out[packID] = make(map[string]bool)
		}
		out[packID][itemID] = true
	}
	return out, rows.Err()
}

// ClearPackHiddenItems removes all hidden visibility entries for packID.
func (s *Store) ClearPackHiddenItems(ctx context.Context, packID string) error {
	packID = strings.TrimSpace(packID)
	if packID == "" {
		return nil
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM pack_hidden_items WHERE pack_id = ?`, packID)
	return err
}
