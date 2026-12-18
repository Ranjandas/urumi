package server

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Ranjandas/urumi/internal/pack"
	"github.com/Ranjandas/urumi/internal/store"
)

func writeCollection(t *testing.T, dir, body string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, pack.ManifestFileName), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

const pathCollection = `apiVersion: urumi.dev/v1beta1
kind: Collection
metadata: { id: path, title: The Path, version: 0.1.0 }
progression: { unlock: sequential, requirePass: true, countModes: [strict] }
scenarios: [{ id: first }, { id: second }, { id: third }, { id: gone }]
`

// A collection's steps unlock as the person passes them, and a locked scenario can't be started.
func TestCollectionsUnlockAsYouPass(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "ops")
	writePackManifest(t, root, "ops", "Ops")
	for _, id := range []string{"first", "second", "third"} {
		copySmokeAs(t, filepath.Join(root, "scenarios", id), id)
	}
	writeCollection(t, filepath.Join(root, "collections", "path"), pathCollection)
	// third is also in a collection without unlocks, so it can always be started.
	writeCollection(t, filepath.Join(root, "collections", "extras"), strings.NewReplacer(
		"id: path, title: The Path", "id: extras, title: Extras",
		"unlock: sequential", "unlock: none",
		"[{ id: first }, { id: second }, { id: third }, { id: gone }]", "[{ id: third }]",
	).Replace(pathCollection))
	// A collection outside a pack is left out.
	copySmokeAs(t, filepath.Join(dir, "loose", "first"), "first")
	writeCollection(t, filepath.Join(dir, "loose", "path"), pathCollection)

	srv, baseURL, _ := newTestServer(t, []string{dir})
	tok := srv.Token()

	got := getPacks(t, baseURL, tok)
	if len(got.Collections) != 2 {
		t.Fatalf("collections = %+v, want path and extras in ops", got.Collections)
	}
	var path collectionSummary
	for _, c := range got.Collections {
		if c.ID == "path" {
			path = c
		}
	}
	if path.PackID != "ops" || path.PackTitle != "Ops" || path.Title != "The Path" || path.Total != 4 || path.Passed != 0 {
		t.Errorf("path = %+v", path)
	}
	var states []string
	for _, st := range path.Steps {
		states = append(states, st.ScenarioID+"="+st.State)
	}
	if strings.Join(states, " ") != "first=open second=locked third=locked gone=locked" {
		t.Errorf("steps = %v", states)
	}
	if !path.Steps[3].Missing || path.Steps[0].Missing || path.Steps[0].Title == "" || path.Steps[3].Title != "gone" {
		t.Errorf("steps = %+v", path.Steps)
	}
	locked := map[string]string{}
	for _, p := range got.Packs {
		locked[p.PackID+"/"+p.ID] = p.LockedReason
	}
	if !strings.HasPrefix(locked["ops/second"], "Pass “") || locked["ops/first"] != "" || locked["ops/third"] != "" || locked["first/first"] != "" {
		t.Errorf("locked reasons = %v", locked)
	}

	start := `{"packId":"ops","scenarioId":"second","profile":"exec","mode":"practice","trustSource":true}`
	status, raw := apiCall(t, tok, http.MethodPost, baseURL+"/api/sessions", start)
	if status != http.StatusConflict || !strings.Contains(string(raw), `"code":"locked"`) || !strings.Contains(string(raw), "This scenario is locked. Pass") {
		t.Fatalf("start a locked scenario: %d %s", status, raw)
	}

	// A practice pass doesn't count here, and neither does an abandoned strict one.
	now := time.Now()
	for i, s := range []struct{ mode, state string }{{"practice", "completed"}, {"strict", "abandoned"}, {"strict", "completed"}} {
		id := "sess-" + s.mode + "-" + s.state
		if err := srv.store.CreateSession(t.Context(), &store.SessionRecord{
			ID: id, PackID: "ops", PackVersion: "0.2.0", ScenarioID: "first", Profile: "exec", Driver: "exec",
			Mode: s.mode, State: s.state, DurationSeconds: 60, StartedAt: &now, FinishedAt: &now,
		}); err != nil {
			t.Fatal(err)
		}
		if err := srv.store.SaveReport(t.Context(), &store.ReportRecord{SessionID: id, SchemaVersion: "1", Passed: true, Score: 1, MaxScore: 1, Percentage: float64(90 + i), CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
		got = getPacks(t, baseURL, tok)
		for _, c := range got.Collections {
			if c.ID != "path" {
				continue
			}
			wantPassed := 0
			if i == 2 {
				wantPassed = 1
			}
			if c.Passed != wantPassed || (c.Steps[1].State == "open") != (i == 2) {
				t.Errorf("after a %s %s pass: %+v", s.state, s.mode, c)
			}
			if i == 2 && (c.Steps[0].Best == nil || c.Steps[0].Best.Percentage != 92) {
				t.Errorf("best = %+v", c.Steps[0].Best)
			}
		}
	}

	status, raw = apiCall(t, tok, http.MethodPost, baseURL+"/api/sessions", start)
	if status != http.StatusCreated {
		t.Fatalf("start second after passing first: %d %s", status, raw)
	}
}
