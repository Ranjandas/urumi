package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/Ranjandas/urumi/pkg/version"
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// CopySuffix ends the name of the copy that an upgrade makes of the database before it changes it. Only the last
// copy is kept.
const CopySuffix = ".before-upgrade"

// openPatience is how long Open waits for another Urumi that is upgrading the same database. An upgrade copies
// the whole file, so this is longer than the wait for a single query.
var openPatience = time.Minute

// querier is a database, a connection or a transaction.
type querier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func isBusy(err error) bool {
	var sqliteErr *sqlite.Error
	return errors.As(err, &sqliteErr) && sqliteErr.Code()&0xff == sqlite3.SQLITE_BUSY
}

// prepare turns on WAL and applies the migrations that the database doesn't have. Another Urumi may be doing the
// same. SQLite doesn't wait in every such case, so a step that finds the database locked runs again.
func (s *Store) prepare(ctx context.Context, path string) error {
	deadline := time.Now().Add(openPatience)
	for _, step := range []func() error{
		func() error { return checkNotNewer(ctx, s.db, path) },
		func() error { return s.turnOnWAL(ctx) },
		func() error { return s.migrate(ctx, path) },
	} {
		err := step()
		for isBusy(err) && time.Now().Before(deadline) {
			time.Sleep(20 * time.Millisecond)
			err = step()
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// turnOnWAL is needed once, because the database file keeps the setting.
func (s *Store) turnOnWAL(ctx context.Context) error {
	if mode, err := s.JournalMode(ctx); err == nil && mode == "wal" {
		return nil
	}
	if _, err := s.db.ExecContext(ctx, "PRAGMA journal_mode = WAL"); err != nil {
		return fmt.Errorf("turn on WAL: %w", err)
	}
	return nil
}

// pendingMigrations returns the migrations that the database doesn't have, and whether it has any at all.
func pendingMigrations(ctx context.Context, db querier) (pending []int, isNew bool, err error) {
	applied := map[int]bool{}
	rows, err := db.QueryContext(ctx, "SELECT version FROM schema_migrations")
	if err != nil && !strings.Contains(err.Error(), "no such table") {
		return nil, false, fmt.Errorf("read the applied migrations: %w", err)
	}
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var v int
			if err := rows.Scan(&v); err != nil {
				return nil, false, fmt.Errorf("read the applied migrations: %w", err)
			}
			applied[v] = true
		}
		if err := rows.Err(); err != nil {
			return nil, false, fmt.Errorf("read the applied migrations: %w", err)
		}
	}
	for i := 1; i < len(migrations); i++ {
		if !applied[i] {
			pending = append(pending, i)
		}
	}
	return pending, len(applied) == 0, nil
}

// migrate applies every missing migration in one transaction, so an upgrade happens completely or not at all. It
// takes the write lock before it looks, so that two programs can't apply the same one.
func (s *Store) migrate(ctx context.Context, path string) error {
	if pending, _, err := pendingMigrations(ctx, s.db); err != nil || len(pending) == 0 {
		return err
	}
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("upgrade the database: %w", err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return fmt.Errorf("lock the database to upgrade it: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = conn.ExecContext(ctx, "ROLLBACK")
		}
	}()

	// Another Urumi may have upgraded it while this one waited for the lock.
	if err := checkNotNewer(ctx, conn, path); err != nil {
		return err
	}
	pending, isNew, err := pendingMigrations(ctx, conn)
	if err != nil || len(pending) == 0 {
		return err
	}
	if !isNew && s.copyPath != "" {
		if err := copyDatabase(ctx, path, s.copyPath); err != nil {
			return fmt.Errorf("the database %s was not upgraded, because Urumi couldn't copy it first: %w", path, err)
		}
	}

	if _, err := conn.ExecContext(ctx, migrations[0]); err != nil {
		return fmt.Errorf("init schema_migrations: %w", err)
	}
	for _, i := range pending {
		if _, err := conn.ExecContext(ctx, migrations[i]); err != nil {
			return fmt.Errorf("apply migration %d: %w", i, err)
		}
		if _, err := conn.ExecContext(ctx, "INSERT INTO schema_migrations (version, applied_at) VALUES (?, datetime('now'))", i); err != nil {
			return fmt.Errorf("record migration %d: %w", i, err)
		}
		if i >= appVersionMigration {
			if _, err := conn.ExecContext(ctx, "UPDATE schema_migrations SET app_version = ? WHERE version = ?", version.Version, i); err != nil {
				return fmt.Errorf("record migration %d: %w", i, err)
			}
		}
	}
	if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
		return fmt.Errorf("finish the upgrade: %w", err)
	}
	committed = true
	return nil
}

// copyDatabase writes the last committed state of the database at from to to. The caller holds the write lock, so
// that nothing changes meanwhile and only one program writes the copy.
func copyDatabase(ctx context.Context, from, to string) error {
	partial := to + ".tmp"
	if err := os.Remove(partial); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	defer os.Remove(partial)
	// Created first, because SQLite would let other people on this computer read it.
	f, err := os.OpenFile(partial, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()

	db, err := sql.Open("sqlite", from+"?"+connectionSettings)
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, "VACUUM INTO ?", partial)
	if err := errors.Join(err, db.Close()); err != nil {
		return err
	}
	if err := errors.Join(f.Sync(), f.Close()); err != nil {
		return err
	}
	return os.Rename(partial, to)
}

// editCopy runs a statement on the copy from before the last upgrade, if there is one. What people delete must not
// stay behind in it.
func (s *Store) editCopy(ctx context.Context, query string, args ...any) error {
	if s.copyPath == "" {
		return nil
	}
	if _, err := os.Stat(s.copyPath); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	db, err := sql.Open("sqlite", s.copyPath+"?_pragma=busy_timeout(5000)&_pragma=secure_delete(1)")
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, query, args...)
	if err := errors.Join(err, db.Close()); err != nil {
		return fmt.Errorf("change the copy %s: %w", s.copyPath, err)
	}
	return nil
}
