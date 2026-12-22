package store

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const endlessQuery = "WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x+1 FROM c) SELECT count(*) FROM c"

func countRows(t *testing.T, st *Store, table string) (n int) {
	t.Helper()
	if err := st.db.QueryRow("SELECT COUNT(1) FROM " + table).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// addFinished adds a finished session with an answer and a report.
func addFinished(t *testing.T, st *Store, id string) {
	t.Helper()
	ctx := context.Background()
	if err := st.CreateSession(ctx, &SessionRecord{ID: id, PackID: "p", State: "completed", Mode: "practice"}); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertAnswer(ctx, &AnswerRecord{SessionID: id, QuestionID: "q", Notes: "private"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveReport(ctx, &ReportRecord{SessionID: id, ReportJSON: "{}"}); err != nil {
		t.Fatal(err)
	}
}

func TestSettingsSurviveCancelledQueries(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "urumi.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	// A setting that only this connection has shows when database/sql has opened another one.
	if _, err := st.db.Exec("PRAGMA cache_size = 1234"); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		if _, err := st.db.ExecContext(ctx, endlessQuery); err == nil {
			t.Error("the endless query ended")
		}
		cancel()
	}
	want := map[string]string{"foreign_keys": "1", "busy_timeout": "5000", "synchronous": "1", "journal_mode": "wal"}
	for name, value := range want {
		var got string
		if err := st.db.QueryRow("PRAGMA " + name).Scan(&got); err != nil || got != value {
			t.Errorf("%s = %q, %v; want %s", name, got, err, value)
		}
	}
	var cache int
	if err := st.db.QueryRow("PRAGMA cache_size").Scan(&cache); err != nil || cache == 1234 {
		t.Errorf("cache_size = %d, %v: the connection was never replaced, so this test shows nothing", cache, err)
	}
}

func TestDeleteSessionLeavesNothingWithoutForeignKeys(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "urumi.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	addFinished(t, st, "a")
	if _, err := st.db.Exec("PRAGMA foreign_keys = OFF"); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteSession(context.Background(), "a"); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"sessions", "session_answers", "session_reports"} {
		if n := countRows(t, st, table); n != 0 {
			t.Errorf("%s has %d rows left", table, n)
		}
	}
}

func TestUpgradeRemovesWhatDeletedSessionsLeft(t *testing.T) {
	path := filepath.Join(t.TempDir(), "urumi.db")
	all := migrations
	defer func() { migrations = all }()
	cleanup := slices.IndexFunc(all, func(m string) bool { return strings.Contains(m, "DELETE FROM session_answers") })
	if cleanup < 0 {
		t.Fatal("no migration removes leftover answers")
	}
	migrations = all[:cleanup]
	old, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	addFinished(t, old, "deleted")
	addFinished(t, old, "kept")
	if _, err := old.db.Exec("PRAGMA foreign_keys = OFF; DELETE FROM sessions WHERE id = 'deleted'"); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, old, "session_answers"); n != 2 {
		t.Fatalf("%d answers before the upgrade, want 2", n)
	}
	old.Close()

	migrations = all
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for _, table := range []string{"session_answers", "session_reports"} {
		var id string
		if err := st.db.QueryRow("SELECT group_concat(session_id) FROM " + table).Scan(&id); err != nil || id != "kept" {
			t.Errorf("%s is left for %q, %v; want only kept", table, id, err)
		}
	}
}

func TestOpenRefusesAPathWithAQuestionMark(t *testing.T) {
	if st, err := Open(filepath.Join(t.TempDir(), "a?b", "urumi.db")); err == nil {
		st.Close()
		t.Error("opened a path that the driver would cut short")
	}
}
