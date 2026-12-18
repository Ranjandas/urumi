package server

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Ranjandas/urumi/internal/pack"
	"github.com/Ranjandas/urumi/internal/store"
)

type packsResponse struct {
	Packs       []packSummary       `json:"packs"`
	Problems    []packProblem       `json:"problems"`
	Collections []collectionSummary `json:"collections"`
}

func getPacks(t *testing.T, baseURL, token string) packsResponse {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, baseURL+"/api/packs", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/packs: status %d", resp.StatusCode)
	}
	var out packsResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	return out
}

// A pack that fails to load must show up with a reason, not vanish from the Library.
func TestListPacksReportsPacksThatFailToLoad(t *testing.T) {
	dir := t.TempDir()
	if err := os.CopyFS(filepath.Join(dir, "smoke-local"), os.DirFS(filepath.Join("..", "..", "packs", "smoke-local"))); err != nil {
		t.Fatal(err)
	}
	broken := filepath.Join(dir, "broken")
	if err := os.MkdirAll(broken, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(broken, pack.ManifestFileName), []byte("metadata: [not: valid"), 0o644); err != nil {
		t.Fatal(err)
	}

	srv, baseURL, _ := newTestServer(t, []string{dir})

	// An installed pack whose folder was deleted.
	missing := filepath.Join(t.TempDir(), "gone")
	now := time.Now().UTC()
	if err := srv.store.UpsertInstalledPack(t.Context(), &store.InstalledPackRecord{
		ID: "gone-pack", Title: "Gone Pack", Version: "1.0.0", SourceType: "local",
		LocalPath: missing, InstalledAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}

	got := getPacks(t, baseURL, srv.Token())
	if len(got.Packs) != 1 || got.Packs[0].ID != "smoke-local" {
		t.Fatalf("packs = %+v, want only smoke-local", got.Packs)
	}
	if len(got.Problems) != 2 {
		t.Fatalf("problems = %+v, want 2", got.Problems)
	}
	byPath := map[string]packProblem{}
	for _, p := range got.Problems {
		byPath[p.Path] = p
	}

	absBroken, _ := filepath.Abs(broken)
	b, ok := byPath[absBroken]
	if !ok {
		t.Fatalf("no problem for the broken folder in %+v", got.Problems)
	}
	if b.Installed || b.ID != "" || b.SourceType != "local" || !strings.HasPrefix(b.Reason, "parse "+pack.ManifestFileName+":") {
		t.Fatalf("broken folder problem = %+v", b)
	}

	m, ok := byPath[missing]
	if !ok {
		t.Fatalf("no problem for the missing installed pack in %+v", got.Problems)
	}
	if !m.Installed || m.ID != "gone-pack" || m.Title != "Gone Pack" || !strings.Contains(m.Reason, "missing") {
		t.Fatalf("missing pack problem = %+v", m)
	}

	// Remove works on a pack that fails to load, and the problem goes away.
	req, _ := http.NewRequest(http.MethodDelete, baseURL+"/api/packs/gone-pack", nil)
	req.Header.Set("Authorization", "Bearer "+srv.Token())
	req.Header.Set("Origin", baseURL)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("DELETE /api/packs/gone-pack: status %d", resp.StatusCode)
	}
	if got := getPacks(t, baseURL, srv.Token()); len(got.Problems) != 1 {
		t.Fatalf("after remove, problems = %+v, want only the broken folder", got.Problems)
	}
}

// The list always has a problems array, so the web app never has to guess.
func TestListPacksHasEmptyProblems(t *testing.T) {
	srv, baseURL, _ := newTestServer(t, []string{filepath.Join("..", "..", "packs", "smoke-local")})
	req, _ := http.NewRequest(http.MethodGet, baseURL+"/api/packs", nil)
	req.Header.Set("Authorization", "Bearer "+srv.Token())
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var raw map[string]json.RawMessage
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		t.Fatal(err)
	}
	if string(raw["problems"]) != "[]" {
		t.Fatalf(`problems = %s, want []`, raw["problems"])
	}
}

// --pack-dir finds scenarios inside a pack two levels down, and reports a folder that still has the old exam.yaml.
func TestPackDirFindsNestedScenariosAndOldFolders(t *testing.T) {
	dir := t.TempDir()
	bundle := filepath.Join(dir, "bundle")
	if err := os.MkdirAll(bundle, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bundle, pack.ManifestFileName), []byte("apiVersion: urumi.dev/v1beta1\nkind: Pack\nmetadata:\n  id: bundle\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(filepath.Join(bundle, "scenarios", "smoke-local"), os.DirFS(filepath.Join("..", "..", "packs", "smoke-local"))); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(dir, "old")
	if err := os.MkdirAll(old, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(old, pack.LegacyManifestFileName), []byte("kind: ExamPack\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	srv, baseURL, _ := newTestServer(t, []string{dir})
	got := getPacks(t, baseURL, srv.Token())
	if len(got.Packs) != 1 || got.Packs[0].ID != "smoke-local" {
		t.Fatalf("packs = %+v, want smoke-local from inside the pack", got.Packs)
	}
	if len(got.Problems) != 1 || got.Problems[0].Path != old || !strings.Contains(got.Problems[0].Reason, "Rename it to urumi.yaml") {
		t.Fatalf("problems = %+v, want the old folder with the rename message", got.Problems)
	}
}
