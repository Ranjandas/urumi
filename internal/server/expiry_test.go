package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestExpiredScenarioIsGradedAndCleanedUp(t *testing.T) {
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
	srv, baseURL, _ := newTestServer(t, []string{dir})
	sid := createActiveSmokeSession(t, baseURL, srv.Token())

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
