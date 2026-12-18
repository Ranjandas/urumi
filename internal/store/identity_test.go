package store

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A session saved before scenarios had their own ID reads with its pack's ID and version as the scenario's, because
// until then each installed pack was one scenario.
func TestOldSessionsGetTheirScenarioFromThePack(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "urumi.db")

	all := migrations
	identity := slices.IndexFunc(all, func(m string) bool { return strings.Contains(m, "ADD COLUMN scenario_id") })
	if identity < 0 {
		t.Fatal("no migration adds scenario_id")
	}
	migrations = all[:identity]
	old, err := Open(path)
	if err != nil {
		migrations = all
		t.Fatal(err)
	}
	_, err = old.db.ExecContext(ctx, `INSERT INTO sessions (id, pack_id, pack_version, pack_dir, profile, driver, mode, state,
		duration_seconds, remaining_seconds, topology_json, created_at, updated_at)
		VALUES ('old', 'linux-ops-mini', '1.2.0', '/packs/linux', 'docker', 'docker-compose', 'exam', 'completed', 60, 0, '{}',
		'2026-12-01T10:00:00Z', '2026-12-01T10:00:00Z')`)
	old.Close()
	migrations = all
	if err != nil {
		t.Fatal(err)
	}

	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	rec, err := s.GetSession(ctx, "old")
	if err != nil {
		t.Fatal(err)
	}
	if rec.PackID != "linux-ops-mini" || rec.ScenarioID != "linux-ops-mini" || rec.ScenarioVersion != "1.2.0" || rec.Mode != ModeStrict {
		t.Errorf("old session = %+v", rec)
	}
}

func TestSessionsKeepPackAndScenarioApart(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "urumi.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, rec := range []SessionRecord{
		{ID: "a", PackID: "team-labs", PackVersion: "0.3.0", ScenarioID: "linux-basics", ScenarioVersion: "1.0.0", State: "completed", Mode: ModePractice},
		{ID: "b", PackID: "other-labs", PackVersion: "2.0.0", ScenarioID: "linux-basics", ScenarioVersion: "4.1.0", State: "completed", Mode: ModeStrict},
	} {
		if err := s.CreateSession(ctx, &rec); err != nil {
			t.Fatal(err)
		}
	}
	list, err := s.ListSessions(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]SessionRecord{}
	for _, r := range list {
		got[r.ID] = r
	}
	if a := got["a"]; a.PackID != "team-labs" || a.PackVersion != "0.3.0" || a.ScenarioID != "linux-basics" || a.ScenarioVersion != "1.0.0" {
		t.Errorf("a = %+v", a)
	}
	if b := got["b"]; b.PackID != "other-labs" || b.ScenarioID != "linux-basics" || b.ScenarioVersion != "4.1.0" {
		t.Errorf("b = %+v", b)
	}
}
