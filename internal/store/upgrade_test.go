package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

// released lists how many migrations each release had, and a hash of them. A released migration must never
// change, because databases that have it don't get it again. Add a line for each release that adds migrations.
var released = []struct {
	version    string
	migrations int
	sha256     string
}{
	{"0.1.0", 11, "d07aab949750c8443cfb06e3af65639fcff7a8b6876359a1279a42805406b7c9"},
	{"0.2.0 to 0.5.0", 12, "97c2be906c513eb7212b581f1fe9fea6cca1ea7f67755e3235b82382dc39bbcf"},
	{"0.6.0 to 0.7.0", 13, "94c3eff8644a9f09cfc3283589ddbbf0c5bc78b583bc1dc09df700f3308401fe"},
	{"0.8.0 to 0.10.0", 14, "56c5622bcd1c8780e52d0695df118619cccb0f43caf4903ed1b89b521cc69f97"},
}

// openAt opens the database at path with only the first n migrations.
func openAt(t *testing.T, path string, n int) *Store {
	t.Helper()
	all := migrations
	migrations = all[:n]
	defer func() { migrations = all }()
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

// oldDatabase makes a database from before the last upgrade, with one finished attempt.
func oldDatabase(t *testing.T, n int) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "urumi.db")
	st := openAt(t, path, n)
	defer st.Close()
	for _, q := range []string{
		`INSERT INTO sessions (id, pack_id, pack_version, pack_dir, profile, driver, mode, state, duration_seconds, remaining_seconds, created_at, updated_at)
			VALUES ('s1', 'p', '1', '/p', 'd', 'exec', 'exam', 'completed', 60, 0, '2026-12-18T00:00:00Z', '2026-12-18T00:00:00Z')`,
		`INSERT INTO session_answers (session_id, question_id, notes, updated_at) VALUES ('s1', 'q', 'private-note', '2026-12-18T00:00:00Z')`,
		`INSERT INTO session_reports (session_id, schema_version, passed, score, max_score, percentage, report_json, created_at)
			VALUES ('s1', 'v1', 1, 1, 1, 100, '{}', '2026-12-18T00:00:00Z')`,
		`INSERT INTO installed_packs (id, title, version, source_type, source_url, local_path, installed_at, updated_at)
			VALUES ('p', 'P', '1', 'git', 'https://me:hunter2@example.com/p', '/p', '2026-12-18T00:00:00Z', '2026-12-18T00:00:00Z')`,
	} {
		if _, err := st.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

func TestUpgradeFromEveryRelease(t *testing.T) {
	for _, r := range released {
		t.Run(r.version, func(t *testing.T) {
			sum := sha256.Sum256([]byte(strings.Join(migrations[:r.migrations], "--")))
			if got := hex.EncodeToString(sum[:]); got != r.sha256 {
				t.Fatalf("the migrations of a release changed: sha256 = %s", got)
			}
			path := oldDatabase(t, r.migrations)
			st, err := Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			rec, err := st.GetSession(t.Context(), "s1")
			if err != nil || rec.ScenarioID != "p" {
				t.Errorf("session = %+v, %v", rec, err)
			}
			if _, err := st.GetReport(t.Context(), "s1"); err != nil {
				t.Error(err)
			}
			if n := countRows(t, st, "schema_migrations"); n != len(migrations)-1 {
				t.Errorf("%d migrations recorded, want %d", n, len(migrations)-1)
			}

			if r.migrations == len(migrations) {
				return // nothing to upgrade, so no copy
			}

			// The copy works with the old version.
			copied := path + CopySuffix
			if info, err := os.Stat(copied); err != nil {
				t.Fatal(err)
			} else if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
				t.Errorf("the copy's mode is %v", info.Mode())
			}
			old := openAt(t, copied, r.migrations)
			defer old.Close()
			if n := countRows(t, old, "schema_migrations"); n != r.migrations-1 {
				t.Errorf("the copy has %d migrations, want %d", n, r.migrations-1)
			}
			if n := countRows(t, old, "session_answers"); n != 1 {
				t.Errorf("the copy has %d answers, want 1", n)
			}
		})
	}
}

func TestNoCopyWithoutAnUpgrade(t *testing.T) {
	path := filepath.Join(t.TempDir(), "urumi.db")
	for range 2 {
		st, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		st.Close()
	}
	if found, _ := filepath.Glob(path + CopySuffix + "*"); len(found) > 0 {
		t.Errorf("found %v", found)
	}
}

func TestOpenAtTheSameTime(t *testing.T) {
	for name, start := range map[string]func(t *testing.T) string{
		"new": func(t *testing.T) string { return filepath.Join(t.TempDir(), "urumi.db") },
		"old": func(t *testing.T) string { return oldDatabase(t, released[0].migrations) },
	} {
		t.Run(name, func(t *testing.T) {
			for range 10 {
				path := start(t)
				var wg sync.WaitGroup
				for range 8 {
					wg.Go(func() {
						st, err := Open(path)
						if err != nil {
							t.Error(err)
							return
						}
						defer st.Close()
						if n := countRows(t, st, "schema_migrations"); n != len(migrations)-1 {
							t.Errorf("%d migrations recorded, want %d", n, len(migrations)-1)
						}
					})
				}
				wg.Wait()
				if name == "old" {
					old := openAt(t, path+CopySuffix, released[0].migrations)
					if n := countRows(t, old, "schema_migrations"); n != released[0].migrations-1 {
						t.Errorf("the copy was made after the upgrade: it has %d migrations", n)
					}
					old.Close()
				}
			}
		})
	}
}

func TestFailedUpgradeChangesNothing(t *testing.T) {
	path := oldDatabase(t, released[0].migrations)
	all := migrations
	defer func() { migrations = all }()
	migrations = append(all[:len(all):len(all)], "CREATE TABLE half (id TEXT); SELECT nonsense")
	if st, err := Open(path); err == nil {
		st.Close()
		t.Fatal("a broken migration was applied")
	}
	st := openAt(t, path, released[0].migrations)
	defer st.Close()
	if n := countRows(t, st, "schema_migrations"); n != released[0].migrations-1 {
		t.Errorf("%d migrations are left, want %d", n, released[0].migrations-1)
	}
}

func TestNoUpgradeWithoutACopy(t *testing.T) {
	path := oldDatabase(t, released[0].migrations)
	// A folder in the way that can't be replaced.
	if err := os.MkdirAll(filepath.Join(path+CopySuffix, "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	if st, err := Open(path); err == nil {
		st.Close()
		t.Fatal("upgraded without a copy")
	} else if !strings.Contains(err.Error(), "was not upgraded") {
		t.Error(err)
	}
	openAt(t, path, released[0].migrations).Close()
}

func TestDeletedThingsLeaveTheCopyToo(t *testing.T) {
	path := oldDatabase(t, released[0].migrations)
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	copyHas := func(text string) bool {
		raw, err := os.ReadFile(path + CopySuffix)
		if err != nil {
			t.Fatal(err)
		}
		return bytes.Contains(raw, []byte(text))
	}
	if !copyHas("private-note") || !copyHas("hunter2") {
		t.Fatal("the copy doesn't have what the test removes")
	}
	if err := st.DeleteSession(context.Background(), "s1"); err != nil {
		t.Fatal(err)
	}
	if err := st.ReplacePackAddress(context.Background(), "p", "https://example.com/p"); err != nil {
		t.Fatal(err)
	}
	if copyHas("private-note") || copyHas("hunter2") {
		t.Error("the copy still has a deleted note or sign-in")
	}
	if packs, err := st.ListInstalledPacks(context.Background()); err != nil || packs[0].SourceURL != "https://example.com/p" {
		t.Errorf("packs = %+v, %v", packs, err)
	}

	if err := os.Remove(path + CopySuffix); err != nil {
		t.Fatal(err)
	}
	if err := st.ReplacePackAddress(context.Background(), "p", "x"); err != nil {
		t.Errorf("without a copy: %v", err)
	}
	if _, err := os.Stat(path + CopySuffix); !errors.Is(err, os.ErrNotExist) {
		t.Error("changing the copy made an empty one")
	}
}
