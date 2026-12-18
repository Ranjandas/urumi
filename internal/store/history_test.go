package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNewerDatabaseIsRefusedWithoutWrites(t *testing.T) {
	path := filepath.Join(t.TempDir(), "urumi.db")
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`INSERT INTO schema_migrations (version, applied_at, app_version) VALUES (?, 'now', '9.9.9')`, len(migrations)); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(path)
	_, err = Open(path)
	var newer *NewerDatabaseError
	if !errors.As(err, &newer) || !strings.Contains(err.Error(), "Urumi 9.9.9 or newer") {
		t.Fatalf("err = %v", err)
	}
	if after, _ := os.ReadFile(path); string(after) != string(before) {
		t.Error("the newer database was changed")
	}
}

func TestDeleteSession(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "urumi.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for id, state := range map[string]string{"done": "completed", "kept": "kept", "lost": "orphaned", "live": "active"} {
		if err := st.CreateSession(ctx, &SessionRecord{ID: id, PackID: "p", PackVersion: "1", Profile: "d", Driver: "exec", Mode: "strict", State: state, PackHash: "sha256:x"}); err != nil {
			t.Fatal(err)
		}
		if err := st.UpsertAnswer(ctx, &AnswerRecord{SessionID: id, QuestionID: "q"}); err != nil {
			t.Fatal(err)
		}
		if err := st.SaveReport(ctx, &ReportRecord{SessionID: id, ReportJSON: "{}"}); err != nil {
			t.Fatal(err)
		}
		if err := st.UpsertSessionProcess(ctx, &SessionProcessRecord{SessionID: id, Name: "web", State: "exited"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.DeleteSession(ctx, "done"); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"session_answers", "session_reports", "session_processes"} {
		var n int
		if err := st.db.QueryRow(`SELECT COUNT(1) FROM ` + table + ` WHERE session_id = 'done'`).Scan(&n); err != nil || n != 0 {
			t.Errorf("%s has %d rows left, err = %v", table, n, err)
		}
	}
	for _, id := range []string{"kept", "lost", "live"} {
		if err := st.DeleteSession(ctx, id); !errors.Is(err, ErrSessionInUse) {
			t.Errorf("delete %s: %v", id, err)
		}
		if rec, err := st.GetSession(ctx, id); err != nil || rec.PackHash != "sha256:x" {
			t.Errorf("%s: %+v %v", id, rec, err)
		}
	}
	if err := st.DeleteSession(ctx, "none"); !errors.Is(err, ErrNotFound) {
		t.Errorf("delete unknown: %v", err)
	}
}
