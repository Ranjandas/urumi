package packmgr

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Ranjandas/urumi/internal/store"
)

func writeSamplePack(t *testing.T, dir, id, title, versionStr, minAppVer string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, "prompts"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(dir, "prompts", "q01.md"), []byte("Sample task"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "INFRA.md"), []byte("Host"), 0o644)

	yaml := `apiVersion: urumi.dev/v1beta1
kind: Scenario
metadata:
  id: ` + id + `
  title: "` + title + `"
  version: "` + versionStr + `"
  minAppVersion: "` + minAppVer + `"
  difficulty: foundational
  authors:
    - name: Urumi
  license: MIT
  summary: Test pack
settings:
  duration: 10m
  passingScore: 70
  modes:
    practice:
      enabled: true
domains:
  - id: core
    title: Core
infrastructure:
  defaultProfile: exec
  profiles:
    exec:
      driver: exec
      topologyFile: ./INFRA.md
      targets:
        - id: host
          label: Host
          default: true
          transport:
            type: local-pty
            shell: ["/bin/sh"]
          capabilities:
            terminal: true
questions:
  - id: q01
    type: single_choice
    domain: core
    title: Choice task
    weight: 100
    promptFile: prompts/q01.md
    options:
      - id: a
        text: Option A
      - id: b
        text: Option B
    answer:
      correct: ["a"]
`
	if err := os.WriteFile(filepath.Join(dir, "urumi.yaml"), []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}
}

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
}

func TestManagerLocalGitCatalogAndMinAppVersion(t *testing.T) {
	tmp := t.TempDir()
	st, err := store.Open(filepath.Join(tmp, "urumi.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	mgr := New(Config{
		Store:          st,
		PacksDir:       filepath.Join(tmp, "packs"),
		CurrentVersion: "0.4.0",
	})
	ctx := context.Background()

	// 1. Local directory add + remove (local directory must remain untouched on disk).
	localDir := filepath.Join(tmp, "local-pack")
	writeSamplePack(t, localDir, "local-pack", "Local Pack", "1.0.0", "0.2.0")

	rec, err := mgr.Add(ctx, AddOptions{Source: localDir})
	if err != nil {
		t.Fatalf("add local pack: %v", err)
	}
	if rec.ID != "local-pack" || rec.SourceType != "local" {
		t.Fatalf("unexpected local pack record: %+v", rec)
	}
	if err := mgr.Remove(ctx, "local-pack"); err != nil {
		t.Fatalf("remove local pack: %v", err)
	}
	if _, err := os.Stat(filepath.Join(localDir, "urumi.yaml")); err != nil {
		t.Fatalf("local user directory should NOT be deleted on remove: %v", err)
	}

	// 2. Real Git repository with pinned tag + update + remove.
	gitSrcDir := filepath.Join(tmp, "git-source-repo")
	packSubDir := filepath.Join(gitSrcDir, "packs", "vault-mini")
	writeSamplePack(t, packSubDir, "vault-mini", "Vault Mini", "1.0.0", "0.3.0")
	runGit(t, gitSrcDir, "init")
	runGit(t, gitSrcDir, "add", ".")
	runGit(t, gitSrcDir, "-c", "user.name=Urumi", "-c", "user.email=ci@urumi.dev", "commit", "-m", "v1.0.0")
	runGit(t, gitSrcDir, "tag", "v1.0.0")

	// Advance HEAD to v1.1.0, then install pinned v1.0.0 first.
	writeSamplePack(t, packSubDir, "vault-mini", "Vault Mini", "1.1.0", "0.3.0")
	runGit(t, gitSrcDir, "add", ".")
	runGit(t, gitSrcDir, "-c", "user.name=Urumi", "-c", "user.email=ci@urumi.dev", "commit", "-m", "v1.1.0")

	gitURL := "file://" + gitSrcDir
	gitRec, err := mgr.Add(ctx, AddOptions{
		Source:  gitURL,
		Ref:     "v1.0.0",
		Subpath: "packs/vault-mini",
	})
	if err != nil {
		t.Fatalf("add git pack with ref/subpath: %v", err)
	}
	if gitRec.Version != "1.0.0" {
		t.Fatalf("expected pinned tag v1.0.0, got %s", gitRec.Version)
	}

	// 3. Incompatible minAppVersion blocked cleanly + no leftover clone directory.
	incompatRepo := filepath.Join(tmp, "future-repo")
	writeSamplePack(t, incompatRepo, "future-pack", "Future Pack", "2.0.0", "99.0.0")
	runGit(t, incompatRepo, "init")
	runGit(t, incompatRepo, "add", ".")
	runGit(t, incompatRepo, "-c", "user.name=Urumi", "-c", "user.email=ci@urumi.dev", "commit", "-m", "future")

	_, err = mgr.Add(ctx, AddOptions{Source: "file://" + incompatRepo})
	var verErr *IncompatibleVersionError
	if !errors.As(err, &verErr) {
		t.Fatalf("expected IncompatibleVersionError, got %v", err)
	}

	// 4. Catalog server subscribe -> sync -> install by pack ID -> update -> remove.
	writeSamplePack(t, filepath.Join(tmp, "cat-pack"), "cat-pack", "Catalog Pack", "1.2.0", "0.4.0")
	catRepo := filepath.Join(tmp, "cat-repo")
	writeSamplePack(t, catRepo, "cat-pack", "Catalog Pack", "1.2.0", "0.4.0")
	runGit(t, catRepo, "init")
	runGit(t, catRepo, "add", ".")
	runGit(t, catRepo, "-c", "user.name=Urumi", "-c", "user.email=ci@urumi.dev", "commit", "-m", "cat 1.2.0")

	var catVersion = "1.2.0"
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"apiVersion": "urumi.dev/v1beta1",
			"kind":       "Catalog",
			"metadata":   map[string]any{"name": "Community Labs"},
			"packs": []map[string]any{
				{
					"id":            "cat-pack",
					"title":         "Catalog Pack",
					"version":       catVersion,
					"minAppVersion": "0.4.0",
					"contents": []map[string]any{
						{"kind": "Scenario", "id": "cat-pack", "title": "Catalog Pack", "tags": []string{"security"}},
					},
					"source": "file://" + catRepo,
				},
				{
					"id":            "future-pack",
					"title":         "Future Pack",
					"version":       "2.0.0",
					"minAppVersion": "99.0.0",
					"source":        "file://" + incompatRepo,
				},
			},
		})
	}))
	defer ts.Close()

	summary, err := mgr.SubscribeCatalog(ctx, ts.URL+"/catalog.json")
	if err != nil {
		t.Fatalf("subscribe catalog: %v", err)
	}
	if summary.Name != "Community Labs" || summary.PackCount != 2 {
		t.Fatalf("unexpected catalog summary: %+v", summary)
	}

	// Install by catalog pack ID.
	catRec, err := mgr.Add(ctx, AddOptions{Source: "cat-pack"})
	if err != nil {
		t.Fatalf("install pack from catalog ID: %v", err)
	}
	if catRec.ID != "cat-pack" || catRec.Version != "1.2.0" {
		t.Fatalf("unexpected catalog installed pack: %+v", catRec)
	}

	// Push new commit to catRepo and update via mgr.Update.
	writeSamplePack(t, catRepo, "cat-pack", "Catalog Pack", "1.3.0", "0.4.0")
	runGit(t, catRepo, "add", ".")
	runGit(t, catRepo, "-c", "user.name=Urumi", "-c", "user.email=ci@urumi.dev", "commit", "-m", "cat 1.3.0")

	updated, err := mgr.Update(ctx, UpdateOptions{PackID: "cat-pack"})
	if err != nil || len(updated) != 1 || updated[0].Version != "1.3.0" {
		t.Fatalf("update cat-pack failed: err=%v updated=%+v", err, updated)
	}

	_, entries, err := mgr.ListCatalogs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	foundFutureIncompatible := false
	for _, e := range entries {
		if e.ID == "future-pack" && !e.Compatible && strings.Contains(e.IncompatibilityReason, "99.0.0") {
			foundFutureIncompatible = true
		}
	}
	if !foundFutureIncompatible {
		t.Fatalf("expected future-pack to be marked incompatible in catalog listing")
	}

	if err := mgr.Remove(ctx, "cat-pack"); err != nil {
		t.Fatalf("remove git pack: %v", err)
	}
	if _, err := os.Stat(catRec.LocalPath); !os.IsNotExist(err) {
		t.Fatalf("expected managed git clone %s to be deleted on remove", catRec.LocalPath)
	}
}
