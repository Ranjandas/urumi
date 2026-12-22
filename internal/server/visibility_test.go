package server

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/Ranjandas/urumi/internal/store"
)

func TestPackVisibilityAndCollectionProgress(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "ops")
	writePackManifest(t, root, "ops", "Ops")
	for _, id := range []string{"first", "second"} {
		copySmokeAs(t, filepath.Join(root, "scenarios", id), id)
	}
	writeCollection(t, filepath.Join(root, "collections", "path"), `apiVersion: urumi.dev/v1beta1
kind: Collection
metadata: { id: path, title: The Path, version: 0.1.0 }
progression: { unlock: sequential, requirePass: true, countModes: [strict] }
scenarios: [{ id: first }, { id: second }]
`)

	srv, baseURL, _ := newTestServer(t, []string{dir})
	tok := srv.Token()

	// Record a passed attempt for "first" so the collection has progress (1 of 2 passed).
	now := time.Now().UTC()
	if err := srv.store.CreateSession(t.Context(), &store.SessionRecord{
		ID: "s1", PackID: "ops", ScenarioID: "first", PackVersion: "0.1.0", ScenarioVersion: "0.1.0",
		PackDir: filepath.Join(root, "scenarios", "first"), Profile: "exec", Driver: "exec",
		Mode: "strict", State: "completed", DurationSeconds: 60, RemainingSeconds: 0,
		StartedAt: &now, FinishedAt: &now, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if err := srv.store.SaveReport(t.Context(), &store.ReportRecord{
		SessionID: "s1", SchemaVersion: "report.v1", Passed: true, Score: 100, MaxScore: 100, Percentage: 100,
		ReportJSON: `{}`, CreatedAt: now,
	}); err != nil {
		t.Fatalf("SaveReport: %v", err)
	}

	setVisibility := func(packID string, body map[string]any, wantStatus int) {
		t.Helper()
		rawBody, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		status, respBody := apiCall(t, tok, http.MethodPut, baseURL+"/api/packs/"+packID+"/visibility", string(rawBody))
		if status != wantStatus {
			t.Fatalf("PUT visibility status = %d (%s), want %d", status, string(respBody), wantStatus)
		}
	}

	// Unknown pack / scenario returns 404 when hiding.
	setVisibility("missing-pack", map[string]any{"hidden": true}, http.StatusNotFound)
	setVisibility("ops", map[string]any{"scenarioId": "missing-scenario", "hidden": true}, http.StatusNotFound)

	// 1. Hide single scenario "first".
	setVisibility("ops", map[string]any{"scenarioId": "first", "hidden": true}, http.StatusOK)

	got := getPacks(t, baseURL, tok)
	byID := map[string]packSummary{}
	for _, p := range got.Packs {
		byID[p.ID] = p
	}
	if !byID["first"].Hidden || byID["first"].PackHidden {
		t.Fatalf("first = %+v, want Hidden=true PackHidden=false", byID["first"])
	}
	if byID["second"].Hidden || byID["second"].PackHidden {
		t.Fatalf("second = %+v, want Hidden=false PackHidden=false", byID["second"])
	}
	if len(got.Collections) != 1 || got.Collections[0].Passed != 1 || got.Collections[0].Total != 2 {
		t.Fatalf("collection progress should be preserved when hidden, got %+v", got.Collections)
	}

	// 2. Hide the whole pack "ops".
	setVisibility("ops", map[string]any{"hidden": true}, http.StatusOK)
	got = getPacks(t, baseURL, tok)
	for _, p := range got.Packs {
		if !p.Hidden || !p.PackHidden {
			t.Fatalf("scenario %s = %+v, want Hidden=true PackHidden=true", p.ID, p)
		}
	}
	if len(got.Collections) != 1 || got.Collections[0].Passed != 1 || got.Collections[0].Total != 2 {
		t.Fatalf("collection progress should be preserved when pack hidden, got %+v", got.Collections)
	}

	// 3. Show the whole pack again: "second" becomes visible, "first" remains individually hidden.
	setVisibility("ops", map[string]any{"hidden": false}, http.StatusOK)
	got = getPacks(t, baseURL, tok)
	byID = map[string]packSummary{}
	for _, p := range got.Packs {
		byID[p.ID] = p
	}
	if !byID["first"].Hidden || byID["first"].PackHidden {
		t.Fatalf("first after pack unhide = %+v, want Hidden=true PackHidden=false", byID["first"])
	}
	if byID["second"].Hidden || byID["second"].PackHidden {
		t.Fatalf("second after pack unhide = %+v, want Hidden=false PackHidden=false", byID["second"])
	}

	// 4. Show "first" again: both visible.
	setVisibility("ops", map[string]any{"scenarioId": "first", "hidden": false}, http.StatusOK)
	got = getPacks(t, baseURL, tok)
	for _, p := range got.Packs {
		if p.Hidden || p.PackHidden {
			t.Fatalf("scenario %s should be visible, got %+v", p.ID, p)
		}
	}
}
