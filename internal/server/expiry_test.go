package server

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Ranjandas/urumi/internal/grader"
)

// shortSmokePack copies the smoke-local pack with a 2 second clock, and returns the folder holding it.
func shortSmokePack(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.CopyFS(filepath.Join(dir, "smoke-local"), os.DirFS(filepath.Join("..", "..", "packs", "smoke-local"))); err != nil {
		t.Fatal(err)
	}
	manifest := filepath.Join(dir, "smoke-local", "urumi.yaml")
	raw, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	short := strings.Replace(string(raw), `duration: "15m"`, `duration: "2s"`, 1)
	if err := os.WriteFile(manifest, []byte(short), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestExpiredScenarioIsGradedAndCleanedUp(t *testing.T) {
	srv, baseURL, _ := newTestServer(t, []string{shortSmokePack(t)})
	sid := createSmokeSessionInMode(t, baseURL, srv.Token(), "strict")

	deadline := time.Now().Add(15 * time.Second)
	for {
		rec, err := srv.store.GetSession(t.Context(), sid)
		if err != nil {
			t.Fatal(err)
		}
		if rec.State == "completed" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("session still %q 13s after the scenario expired", rec.State)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if _, err := srv.store.GetReport(t.Context(), sid); err != nil {
		t.Fatalf("no score report after expiry: %v", err)
	}
}

func TestPracticeRunGoesOverTimeWithoutSubmitting(t *testing.T) {
	srv, baseURL, _ := newTestServer(t, []string{shortSmokePack(t)})
	sid := createSmokeSessionInMode(t, baseURL, srv.Token(), "practice")

	deadline := time.Now().Add(15 * time.Second)
	for {
		rec, err := srv.store.GetSession(t.Context(), sid)
		if err != nil {
			t.Fatal(err)
		}
		if rec.State != "active" && rec.State != "provisioning" && rec.State != "preflight" {
			t.Fatalf("practice session moved to %q after its time ran out", rec.State)
		}
		if rec.State == "active" && rec.RemainingSeconds <= -2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("practice clock did not run over: state %q, remaining %d", rec.State, rec.RemainingSeconds)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if _, err := srv.store.GetReport(t.Context(), sid); err == nil {
		t.Fatal("a practice run that went over time was graded without being submitted")
	}
	if status, raw := apiCall(t, srv.Token(), http.MethodPost, baseURL+"/api/sessions/"+sid+"/submit", "{}"); status != http.StatusOK {
		t.Fatalf("submit: %d %s", status, raw)
	}
	rec, err := srv.store.GetReport(t.Context(), sid)
	if err != nil {
		t.Fatalf("no report after submitting: %v", err)
	}
	var report grader.Report
	if err := json.Unmarshal([]byte(rec.ReportJSON), &report); err != nil {
		t.Fatal(err)
	}
	if report.DurationSec != 2 || report.TimeTakenSec < 4 {
		t.Fatalf("report time: duration %d, taken %d", report.DurationSec, report.TimeTakenSec)
	}
}
