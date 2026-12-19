package packmgr

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// newPacksRepo makes a Git repository on the main branch with two packs, and returns its folder.
func newPacksRepo(t *testing.T, tmp string) string {
	t.Helper()
	repo := filepath.Join(tmp, "urumi-packs")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "init", "-q", "-b", "main")
	writeOnePack(t, filepath.Join(repo, "openbao"), "openbao", "OpenBao", "0.1.0", "0.1.0")
	writeSamplePack(t, filepath.Join(repo, "openbao", "second"), "unseal", "Unseal", "1.0.0", "0.1.0")
	writeOnePack(t, filepath.Join(repo, "opentofu"), "opentofu", "OpenTofu", "0.1.0", "0.1.0")
	commitAll(t, repo)
	return repo
}

func TestBuildCatalogFromARepositoryOfPacks(t *testing.T) {
	ctx := context.Background()
	repo := newPacksRepo(t, t.TempDir())
	runGit(t, repo, "remote", "add", "origin", "https://example.com/urumi-packs.git")
	runGit(t, repo, "tag", "v0.1.0")
	head := commitAllHead(t, repo)

	cat, err := BuildCatalog(ctx, BuildOptions{Dir: repo})
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if cat.Kind != "Catalog" || cat.APIVersion != "urumi.dev/v1beta1" || cat.Metadata.Name != "urumi-packs" || cat.Metadata.UpdatedAt == "" {
		t.Errorf("catalog = %+v", cat)
	}
	if len(cat.Packs) != 2 {
		t.Fatalf("packs = %+v, want openbao and opentofu", cat.Packs)
	}
	bao := cat.Packs[0]
	if bao.ID != "openbao" || bao.Subpath != "openbao" || bao.Source != "https://example.com/urumi-packs.git" || bao.Ref != "v0.1.0" || bao.Commit != head || bao.Version != "0.1.0" {
		t.Errorf("openbao = %+v", bao)
	}
	var ids []string
	for _, item := range bao.Contents {
		if item.Kind != "Scenario" || item.Title == "" || item.Duration != "10m" {
			t.Errorf("item = %+v", item)
		}
		ids = append(ids, item.ID)
	}
	if strings.Join(ids, ",") != "openbao-scenario,unseal" {
		t.Errorf("contents = %v", ids)
	}

	// Building again gives the same file.
	again, _ := BuildCatalog(ctx, BuildOptions{Dir: repo})
	a, _ := json.Marshal(cat)
	b, _ := json.Marshal(again)
	if string(a) != string(b) {
		t.Errorf("two builds differ:\n%s\n%s", a, b)
	}

	// Without a tag on HEAD, updates follow the branch. A pack root builds a catalog of one, named after it.
	writeSamplePack(t, filepath.Join(repo, "opentofu", "state"), "state", "State", "1.0.0", "0.1.0")
	commitAll(t, repo)
	one, err := BuildCatalog(ctx, BuildOptions{Dir: filepath.Join(repo, "opentofu"), Name: "", Description: "Tofu labs"})
	if err != nil {
		t.Fatal(err)
	}
	if len(one.Packs) != 1 || one.Packs[0].Ref != "main" || one.Packs[0].Subpath != "opentofu" || one.Metadata.Name != "OpenTofu" || one.Metadata.Description != "Tofu labs" {
		t.Errorf("catalog of one pack = %+v", one)
	}
}

func commitAllHead(t *testing.T, repo string) string {
	t.Helper()
	out, err := git(context.Background(), repo, "", "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestBuildCatalogRefuses(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	repo := newPacksRepo(t, tmp)

	for _, tc := range []struct {
		name  string
		setup func()
		opts  BuildOptions
		want  string
	}{
		{name: "no origin", opts: BuildOptions{Dir: repo}, want: "no origin remote"},
		{name: "local source", opts: BuildOptions{Dir: repo, Source: "file://" + repo}, want: "is on this computer"},
		{name: "a folder outside Git", opts: BuildOptions{Dir: t.TempDir(), Source: "https://example.com/x.git"}, want: "not in a Git repository"},
		{name: "uncommitted changes",
			setup: func() { _ = os.WriteFile(filepath.Join(repo, "openbao", "NOTES.md"), []byte("x"), 0o644) },
			opts:  BuildOptions{Dir: repo, Source: "https://example.com/x.git"}, want: "aren't committed",
		},
		{name: "a scenario in no pack",
			setup: func() {
				_ = os.Remove(filepath.Join(repo, "openbao", "NOTES.md"))
				writeSamplePack(t, filepath.Join(repo, "loose"), "loose", "Loose", "1.0.0", "0.1.0")
				commitAll(t, repo)
			},
			opts: BuildOptions{Dir: repo, Source: "https://example.com/x.git"}, want: "these scenarios are in no pack: loose",
		},
		{name: "a broken scenario",
			setup: func() {
				_ = os.RemoveAll(filepath.Join(repo, "loose"))
				_ = os.Remove(filepath.Join(repo, "opentofu", "scenario", "prompts", "q01.md"))
				commitAll(t, repo)
			},
			opts: BuildOptions{Dir: repo, Source: "https://example.com/x.git"}, want: "opentofu: scenario/questions[0]",
		},
		{name: "two packs with one ID",
			setup: func() {
				_ = os.WriteFile(filepath.Join(repo, "opentofu", "scenario", "prompts", "q01.md"), []byte("Q"), 0o644)
				raw, _ := os.ReadFile(filepath.Join(repo, "opentofu", "urumi.yaml"))
				_ = os.WriteFile(filepath.Join(repo, "opentofu", "urumi.yaml"), []byte(strings.Replace(string(raw), "id: opentofu", "id: openbao", 1)), 0o644)
				commitAll(t, repo)
			},
			opts: BuildOptions{Dir: repo, Source: "https://example.com/x.git"}, want: `the pack ID "openbao" is also used by openbao`,
		},
	} {
		if tc.setup != nil {
			tc.setup()
		}
		if _, err := BuildCatalog(ctx, tc.opts); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", tc.name, err, tc.want)
		}
	}
}

// A pack installed from a catalog follows the catalog's tag: when the catalog moves to a new tag, updating the pack
// fetches that tag's commit and keeps following the new tag.
func TestCatalogBuildInstallAndUpdateFollowTheRef(t *testing.T) {
	ctx := context.Background()
	m, _, tmp := newSafetyManager(t)
	repo := newPacksRepo(t, tmp)
	runGit(t, repo, "tag", "v0.1.0")
	catFile := filepath.Join(tmp, "catalog.json")
	build := func() string {
		cat, err := BuildCatalog(ctx, BuildOptions{Dir: repo, Source: "file://" + repo, AllowLocal: true})
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(cat)
		if err := os.WriteFile(catFile, raw, 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := m.SubscribeCatalog(ctx, catFile); err != nil {
			t.Fatalf("subscribe: %v", err)
		}
		return cat.Packs[0].Commit
	}
	first := build()

	_, entries, err := m.ListCatalogs(ctx)
	if err != nil || len(entries) != 2 || len(entries[0].Contents) != 2 {
		t.Fatalf("entries = %+v, %v", entries, err)
	}
	rec, err := m.Add(ctx, AddOptions{Source: "openbao"})
	if err != nil {
		t.Fatalf("add from the catalog: %v", err)
	}
	if rec.ID != "openbao" || rec.Commit != first || !strings.HasSuffix(rec.SourceURL, "#v0.1.0") {
		t.Errorf("installed %+v, want openbao at %s following v0.1.0", rec, first)
	}

	// A new version under a new tag.
	writeOnePack(t, filepath.Join(repo, "openbao"), "openbao", "OpenBao", "0.2.0", "0.1.0")
	commitAll(t, repo)
	runGit(t, repo, "tag", "v0.2.0")
	second := build()
	if second == first {
		t.Fatal("the catalog didn't move")
	}
	updated, err := m.Update(ctx, UpdateOptions{PackID: "openbao"})
	if err != nil || len(updated) != 1 {
		t.Fatalf("update: %+v, %v", updated, err)
	}
	if got := updated[0]; got.Version != "0.2.0" || got.Commit != second || !strings.HasSuffix(got.SourceURL, "#v0.2.0") {
		t.Errorf("updated to %+v, want 0.2.0 at %s following v0.2.0", got, second)
	}
}

func TestOldCatalogsSayHowToMove(t *testing.T) {
	_, err := ParseCatalog([]byte(`{"schemaVersion":"catalog.v1","name":"Old","packs":[]}`))
	if err == nil || !strings.Contains(err.Error(), "urumi catalog build") {
		t.Errorf("old catalog: %v", err)
	}
}

// A pack's collections are listed with its scenarios, so the Catalog tab can show them before anything is installed.
func TestCatalogListsCollections(t *testing.T) {
	repo := newPacksRepo(t, t.TempDir())
	dir := filepath.Join(repo, "openbao", "paths", "first")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := "apiVersion: urumi.dev/v1beta1\nkind: Collection\nmetadata:\n  id: first\n  title: First Path\n  version: 0.1.0\n  difficulty: foundational\n  tags: [secrets]\nprogression: { unlock: sequential }\nscenarios: [{ id: unseal }, { id: openbao-scenario }]\n"
	if err := os.WriteFile(filepath.Join(dir, "urumi.yaml"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	commitAll(t, repo)
	cat, err := BuildCatalog(context.Background(), BuildOptions{Dir: repo, Source: "https://example.com/urumi-packs.git"})
	if err != nil {
		t.Fatal(err)
	}
	items := cat.Packs[0].Contents
	if len(items) != 3 {
		t.Fatalf("contents = %+v", items)
	}
	c := items[0]
	if c.Kind != "Collection" || c.ID != "first" || c.Title != "First Path" || c.ScenarioCount != 2 || c.Difficulty != "foundational" || c.Tags[0] != "secrets" {
		t.Errorf("collection = %+v", c)
	}
	raw, _ := json.Marshal(cat)
	if _, err := ParseCatalog(raw); err != nil {
		t.Errorf("the catalog doesn't parse: %v", err)
	}

	// A broken collection stops the build, like a broken scenario.
	if err := os.WriteFile(filepath.Join(dir, "urumi.yaml"), []byte(strings.Replace(manifest, "id: unseal", "id: nope", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	commitAll(t, repo)
	if _, err := BuildCatalog(context.Background(), BuildOptions{Dir: repo, Source: "https://example.com/urumi-packs.git"}); err == nil || !strings.Contains(err.Error(), `no scenario with the ID "nope"`) {
		t.Errorf("a broken collection: %v", err)
	}
}

// A scenario's tools are listed in the catalog, and the catalog says it needs Urumi 0.4.0 to read them.
func TestCatalogListsToolsAndTheVersionThatReadsThem(t *testing.T) {
	ctx := context.Background()
	repo := newPacksRepo(t, t.TempDir())
	runGit(t, repo, "remote", "add", "origin", "https://example.com/urumi-packs.git")
	manifest := filepath.Join(repo, "openbao", "second", "urumi.yaml")
	raw, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	sha := strings.Repeat("a", 64)
	withTools := strings.Replace(string(raw), "      driver: exec\n", "      driver: exec\n"+
		"      tools:\n        - name: tofu\n          version: \"1.11.2\"\n          files:\n"+
		"            darwin/arm64: { url: \"https://example.com/tofu_darwin_arm64.tar.gz\", sha256: "+sha+", size: 31892527, path: tofu }\n", 1)
	withTools = strings.Replace(withTools, `minAppVersion: "0.1.0"`, `minAppVersion: "0.4.0"`, 1)
	if err := os.WriteFile(manifest, []byte(withTools), 0o644); err != nil {
		t.Fatal(err)
	}
	commitAll(t, repo)

	cat, err := BuildCatalog(ctx, BuildOptions{Dir: repo})
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if cat.Metadata.MinAppVersion != "0.4.0" {
		t.Errorf("catalog minAppVersion = %q, want 0.4.0", cat.Metadata.MinAppVersion)
	}
	var tools []string
	for _, item := range cat.Packs[0].Contents {
		for _, tool := range item.Tools {
			f := tool.Files["darwin/arm64"]
			tools = append(tools, item.ID+":"+tool.Name+" "+tool.Version+" "+f.URL)
			if f.Size != 31892527 {
				t.Errorf("size = %d", f.Size)
			}
		}
	}
	if strings.Join(tools, ",") != "unseal:tofu 1.11.2 https://example.com/tofu_darwin_arm64.tar.gz" {
		t.Errorf("tools = %v", tools)
	}

	// An older Urumi says to upgrade, instead of naming the fields it doesn't know.
	out, err := json.Marshal(cat)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "catalog.json")
	if err := os.WriteFile(file, out, 0o644); err != nil {
		t.Fatal(err)
	}
	old := New(Config{Store: nil, PacksDir: t.TempDir(), CurrentVersion: "0.3.0"})
	if _, _, err := old.fetchAndValidateCatalog(ctx, file); err == nil || !strings.Contains(err.Error(), "needs Urumi 0.4.0 or newer") {
		t.Errorf("0.3.0 reading the catalog: %v", err)
	}
	current := New(Config{Store: nil, PacksDir: t.TempDir(), CurrentVersion: "0.4.0"})
	if _, _, err := current.fetchAndValidateCatalog(ctx, file); err != nil {
		t.Errorf("0.4.0 reading the catalog: %v", err)
	}
}
