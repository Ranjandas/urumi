package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Ranjandas/urumi/pkg/version"
	_ "modernc.org/sqlite"
)

// Store wraps a pure-Go SQLite connection for Urumi local state persistence.
type Store struct {
	db *sql.DB
}

var migrations = []string{
	`CREATE TABLE IF NOT EXISTS schema_migrations (
		version INTEGER PRIMARY KEY,
		applied_at TEXT NOT NULL
	);`,
	`CREATE TABLE IF NOT EXISTS sessions (
		id TEXT PRIMARY KEY,
		pack_id TEXT NOT NULL,
		pack_version TEXT NOT NULL,
		pack_dir TEXT NOT NULL,
		profile TEXT NOT NULL,
		driver TEXT NOT NULL,
		mode TEXT NOT NULL,
		state TEXT NOT NULL,
		duration_seconds INTEGER NOT NULL,
		remaining_seconds INTEGER NOT NULL,
		breaks_used INTEGER NOT NULL DEFAULT 0,
		max_breaks INTEGER NOT NULL DEFAULT 0,
		break_remaining_seconds INTEGER NOT NULL DEFAULT 0,
		topology_json TEXT NOT NULL DEFAULT '{}',
		error_message TEXT NOT NULL DEFAULT '',
		started_at TEXT,
		finished_at TEXT,
		created_at TEXT NOT NULL,
		updated_at TEXT NOT NULL
	);
	CREATE INDEX IF NOT EXISTS idx_sessions_state ON sessions(state);`,
	`CREATE TABLE IF NOT EXISTS session_answers (
		session_id TEXT NOT NULL,
		question_id TEXT NOT NULL,
		selected_json TEXT NOT NULL DEFAULT '[]',
		text_answer TEXT NOT NULL DEFAULT '',
		flagged INTEGER NOT NULL DEFAULT 0,
		notes TEXT NOT NULL DEFAULT '',
		steps_json TEXT NOT NULL DEFAULT '[]',
		time_spent_seconds INTEGER NOT NULL DEFAULT 0,
		updated_at TEXT NOT NULL,
		PRIMARY KEY (session_id, question_id),
		FOREIGN KEY (session_id) REFERENCES sessions(id) ON DELETE CASCADE
	);`,
	`CREATE TABLE IF NOT EXISTS session_reports (
		session_id TEXT PRIMARY KEY,
		schema_version TEXT NOT NULL,
		passed INTEGER NOT NULL,
		score REAL NOT NULL,
		max_score REAL NOT NULL,
		percentage REAL NOT NULL,
		report_json TEXT NOT NULL,
		created_at TEXT NOT NULL,
		FOREIGN KEY (session_id) REFERENCES sessions(id) ON DELETE CASCADE
	);`,
	`CREATE TABLE IF NOT EXISTS installed_packs (
		id TEXT PRIMARY KEY,
		title TEXT NOT NULL,
		version TEXT NOT NULL,
		source_type TEXT NOT NULL,
		source_url TEXT NOT NULL DEFAULT '',
		local_path TEXT NOT NULL,
		manifest_json TEXT NOT NULL DEFAULT '{}',
		installed_at TEXT NOT NULL,
		updated_at TEXT NOT NULL
	);`,
	`CREATE TABLE IF NOT EXISTS catalog_sources (
		url TEXT PRIMARY KEY,
		name TEXT NOT NULL,
		etag TEXT NOT NULL DEFAULT '',
		index_json TEXT NOT NULL DEFAULT '{}',
		synced_at TEXT NOT NULL
	);`,
	`CREATE TABLE IF NOT EXISTS session_processes (
		session_id TEXT NOT NULL,
		name TEXT NOT NULL,
		role TEXT NOT NULL DEFAULT 'process',
		pid INTEGER NOT NULL,
		pgid INTEGER NOT NULL,
		start_time TEXT NOT NULL,
		command TEXT NOT NULL DEFAULT '',
		log_path TEXT NOT NULL DEFAULT '',
		state TEXT NOT NULL,
		exit_code INTEGER,
		error_message TEXT NOT NULL DEFAULT '',
		created_at TEXT NOT NULL,
		updated_at TEXT NOT NULL,
		PRIMARY KEY (session_id, name)
	);
	CREATE INDEX IF NOT EXISTS idx_session_processes_state ON session_processes(state);`,
	// The process that runs a session, so that cleanup can tell a live scenario from an abandoned one.
	`ALTER TABLE sessions ADD COLUMN owner_pid INTEGER NOT NULL DEFAULT 0;
	ALTER TABLE sessions ADD COLUMN owner_start_time TEXT NOT NULL DEFAULT '';`,
	`ALTER TABLE schema_migrations ADD COLUMN app_version TEXT NOT NULL DEFAULT '';
	ALTER TABLE installed_packs ADD COLUMN commit_sha TEXT NOT NULL DEFAULT '';
	ALTER TABLE sessions ADD COLUMN pack_hash TEXT NOT NULL DEFAULT '';
	CREATE TABLE trusted_sources (
		source TEXT PRIMARY KEY,
		trusted_at TEXT NOT NULL
	);`,
	// What the person let each profile reach beyond the sandbox's defaults, so that Urumi asks again
	// when an update asks for more.
	`CREATE TABLE sandbox_grants (
		source TEXT NOT NULL,
		pack_id TEXT NOT NULL,
		profile TEXT NOT NULL,
		grant_json TEXT NOT NULL,
		granted_at TEXT NOT NULL,
		PRIMARY KEY (source, pack_id, profile)
	);`,
	// A scenario is known by its pack and its own ID together. Until now each installed pack was one scenario,
	// so an old session's scenario is its pack_id, and its pack_version was the scenario's version.
	`ALTER TABLE sessions ADD COLUMN scenario_id TEXT NOT NULL DEFAULT '';
	ALTER TABLE sessions ADD COLUMN scenario_version TEXT NOT NULL DEFAULT '';
	UPDATE sessions SET scenario_id = pack_id, scenario_version = pack_version;`,
	// Facts about this computer's Urumi that happen once, such as that the official catalog was added.
	`CREATE TABLE app_state (
		key TEXT PRIMARY KEY,
		value TEXT NOT NULL,
		updated_at TEXT NOT NULL
	);`,
	// Deleting a session could leave its answers, notes and report behind, because a cancelled request turned
	// foreign keys off.
	`DELETE FROM session_answers WHERE session_id NOT IN (SELECT id FROM sessions);
	DELETE FROM session_reports WHERE session_id NOT IN (SELECT id FROM sessions);`,
}

// connectionSettings are SQLite settings that belong to a connection, not to the database file. They are part
// of the address, so that every connection gets them: database/sql opens a new one when a query is cancelled,
// which happens each time someone leaves a page while it loads.
const connectionSettings = "_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_pragma=synchronous(normal)"

// appVersionMigration is the first migration that records which Urumi version applied it.
const appVersionMigration = 8

// NewerDatabaseError reports a database that a newer Urumi has already changed.
type NewerDatabaseError struct {
	Path string
	// AppVersion is the Urumi version that changed the database, if known.
	AppVersion string
}

func (e *NewerDatabaseError) Error() string {
	need := "a newer version of Urumi"
	if e.AppVersion != "" {
		need = "Urumi " + e.AppVersion + " or newer"
	}
	return fmt.Sprintf("the database %s needs %s (this is %s). Upgrade Urumi, or use another database with --db", e.Path, need, version.Version)
}

// checkNotNewer refuses a database with migrations this version does not know. It only reads.
func checkNotNewer(db *sql.DB, path string) error {
	var latest sql.NullInt64
	if err := db.QueryRow("SELECT MAX(version) FROM schema_migrations").Scan(&latest); err != nil {
		if strings.Contains(err.Error(), "no such table") {
			return nil
		}
		return fmt.Errorf("read the database version: %w", err)
	}
	if latest.Int64 < int64(len(migrations)) {
		return nil
	}
	newer := &NewerDatabaseError{Path: path}
	_ = db.QueryRow("SELECT app_version FROM schema_migrations WHERE version = ?", latest.Int64).Scan(&newer.AppVersion)
	return newer
}

func isSharedBaseDir(dir string) bool {
	cleaned := filepath.Clean(dir)
	if cleaned == filepath.Clean(string(filepath.Separator)) || cleaned == "." {
		return true
	}
	if cleaned == filepath.Clean(os.TempDir()) {
		return true
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" && cleaned == filepath.Clean(home) {
		return true
	}
	return false
}

func tightenSQLiteFiles(path string) error {
	for _, candidate := range []string{path, path + "-wal", path + "-shm"} {
		if err := os.Chmod(candidate, 0o600); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("chmod store file %s: %w", candidate, err)
		}
	}
	return nil
}

// Open opens (or creates) the SQLite database at path, configures WAL + foreign keys, and applies migrations.
func Open(path string) (*Store, error) {
	isFileDB := path != ":memory:" && !strings.HasPrefix(path, "file:")
	sep := "?"
	if isFileDB {
		// The driver takes what follows a ? as settings, and would open another file.
		if strings.Contains(path, "?") {
			return nil, fmt.Errorf("the database path %s has a ? in it, which isn't supported. Use another path", path)
		}
		dir := filepath.Dir(path)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, fmt.Errorf("create store dir: %w", err)
		}
		if !isSharedBaseDir(dir) {
			if err := os.Chmod(dir, 0o700); err != nil {
				return nil, fmt.Errorf("chmod store dir: %w", err)
			}
		}
		f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
		if err != nil {
			return nil, fmt.Errorf("create store file: %w", err)
		}
		_ = f.Close()
		if err := tightenSQLiteFiles(path); err != nil {
			return nil, err
		}
	}

	if strings.Contains(path, "?") {
		sep = "&"
	}
	db, err := sql.Open("sqlite", path+sep+connectionSettings)
	if err != nil {
		return nil, fmt.Errorf("open sqlite %q: %w", path, err)
	}
	// Single connection pool avoids SQLITE_BUSY across concurrent goroutines in pure-Go sqlite.
	db.SetMaxOpenConns(1)

	if err := checkNotNewer(db, path); err != nil {
		_ = db.Close()
		return nil, err
	}

	// Kept in the database file, so once is enough.
	if _, err := db.Exec("PRAGMA journal_mode = WAL;"); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("turn on WAL: %w", err)
	}

	s := &Store{db: db}
	if err := s.migrate(context.Background()); err != nil {
		_ = db.Close()
		return nil, err
	}
	if isFileDB {
		if err := tightenSQLiteFiles(path); err != nil {
			_ = db.Close()
			return nil, err
		}
	}
	return s, nil
}

// Close closes the underlying database connection.
func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

// JournalMode returns the active SQLite journal_mode pragma (e.g., "wal").
func (s *Store) JournalMode(ctx context.Context) (string, error) {
	var mode string
	if err := s.db.QueryRowContext(ctx, "PRAGMA journal_mode;").Scan(&mode); err != nil {
		return "", err
	}
	return mode, nil
}

func (s *Store) migrate(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, migrations[0]); err != nil {
		return fmt.Errorf("init schema_migrations: %w", err)
	}
	for i := 1; i < len(migrations); i++ {
		var count int
		if err := s.db.QueryRowContext(ctx, "SELECT COUNT(1) FROM schema_migrations WHERE version = ?", i).Scan(&count); err != nil {
			return fmt.Errorf("check migration %d: %w", i, err)
		}
		if count > 0 {
			continue
		}
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return fmt.Errorf("begin migration %d: %w", i, err)
		}
		if _, err := tx.ExecContext(ctx, migrations[i]); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("apply migration %d: %w", i, err)
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO schema_migrations (version, applied_at) VALUES (?, datetime('now'))", i); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("record migration %d: %w", i, err)
		}
		if i >= appVersionMigration {
			if _, err := tx.ExecContext(ctx, "UPDATE schema_migrations SET app_version = ? WHERE version = ?", version.Version, i); err != nil {
				_ = tx.Rollback()
				return fmt.Errorf("record migration %d: %w", i, err)
			}
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("commit migration %d: %w", i, err)
		}
	}
	return nil
}
