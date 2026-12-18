package packmgr

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func findIn(t *testing.T, m *Manager, source string) map[string]FoundPack {
	t.Helper()
	found, _ := listIn(t, m, source)
	byPath := map[string]FoundPack{}
	for _, p := range found.Packs {
		byPath[p.Subpath] = p
	}
	return byPath
}

func listIn(t *testing.T, m *Manager, source string) (*SeveralPacksError, error) {
	t.Helper()
	_, err := m.Add(context.Background(), AddOptions{Source: source})
	var several *SeveralPacksError
	if !errors.As(err, &several) {
		t.Fatalf("Add(%s) = %v, want a list of scenarios", source, err)
	}
	return several, err
}

func TestSeveralScenariosFromOneRepository(t *testing.T) {
	ctx := context.Background()
	m, _, tmp := newSafetyManager(t)
	repo := filepath.Join(tmp, "repo")
	for _, id := range []string{"one", "two"} {
		writeSamplePack(t, filepath.Join(repo, "packs", id), id, "Scenario "+id, "1.0.0", "1.0.0")
	}
	listed := commitAll(t, repo)
	src := "file://" + repo

	several, _ := listIn(t, m, src)
	if several.Commit != listed || len(several.Packs) != 2 || several.Packs[0].Title != "Scenario one" || several.Packs[0].Problem != "" {
		t.Fatalf("list = %+v", several)
	}
	if recs, _ := m.List(ctx); len(recs) != 0 {
		t.Fatalf("listing installed something: %v", recs)
	}

	// The repository changes after the user saw the list.
	for _, id := range []string{"one", "two"} {
		writeSamplePack(t, filepath.Join(repo, "packs", id), id, "Scenario "+id, "2.0.0", "1.0.0")
	}
	latest := commitAll(t, repo)

	added, err := m.AddSeveral(ctx, several.Source, several.Commit, []string{"packs/one", "packs/missing", "packs/two"})
	if err != nil {
		t.Fatal(err)
	}
	if added[1].Err == nil {
		t.Error("adding a missing folder worked")
	}
	for _, i := range []int{0, 2} {
		if added[i].Err != nil {
			t.Fatalf("%s: %v", added[i].Subpath, added[i].Err)
		}
		if rec := added[i].Record; rec.Version != "1.0.0" || rec.Commit != listed || rec.SourceURL != src {
			t.Errorf("installed %+v, want the listed commit without a pin", rec)
		}
	}
	if one, two := added[0].Record.LocalPath, added[2].Record.LocalPath; m.SourceOf(ctx, one) != m.SourceOf(ctx, two) {
		t.Error("the scenarios have different sources, so each would ask for trust")
	}
	if got := findIn(t, m, src)["packs/one"]; !got.Installed || got.Problem != "" {
		t.Errorf("listed again: %+v", got)
	}

	// Each scenario is updated and removed alone, and updates follow the branch.
	if _, err := m.Update(ctx, UpdateOptions{PackID: "one"}); err != nil {
		t.Fatal(err)
	}
	recs, _ := m.List(ctx)
	for _, rec := range recs {
		want, commit := "1.0.0", listed
		if rec.ID == "one" {
			want, commit = "2.0.0", latest
		}
		if rec.Version != want || rec.Commit != commit {
			t.Errorf("%s is at %s (%s), want %s", rec.ID, rec.Version, rec.Commit, want)
		}
	}
	if err := m.Remove(ctx, "one"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(added[2].Record.LocalPath, "urumi.yaml")); err != nil {
		t.Errorf("removing one scenario broke the other: %v", err)
	}
	leftovers, _ := filepath.Glob(filepath.Join(tmp, "packs", fetchPrefix+"*"))
	if len(leftovers) > 0 {
		t.Errorf("left behind: %v", leftovers)
	}
}

func TestFoundScenariosShowTheirProblems(t *testing.T) {
	ctx := context.Background()
	m, _, tmp := newSafetyManager(t)
	root := filepath.Join(tmp, "folder")
	writeSamplePack(t, filepath.Join(root, "good"), "good", "Good", "1.0.0", "1.0.0")
	writeSamplePack(t, filepath.Join(root, "newer"), "newer", "Newer", "1.0.0", "9.0.0")
	writeSamplePack(t, filepath.Join(root, "same"), "good", "Same ID", "1.0.0", "1.0.0")
	writeSamplePack(t, filepath.Join(root, "taken"), "taken", "Taken", "1.0.0", "1.0.0")
	writeSamplePack(t, filepath.Join(root, "broken"), "broken", "Broken", "1.0.0", "1.0.0")
	if err := os.Remove(filepath.Join(root, "broken", "prompts", "q01.md")); err != nil {
		t.Fatal(err)
	}
	elsewhere := filepath.Join(tmp, "elsewhere")
	writeSamplePack(t, elsewhere, "taken", "Taken", "1.0.0", "1.0.0")
	if _, err := m.Add(ctx, AddOptions{Source: elsewhere}); err != nil {
		t.Fatal(err)
	}

	found := findIn(t, m, root)
	for path, want := range map[string]string{"good": "", "newer": "9.0.0", "same": "same ID as the scenario in good", "taken": elsewhere, "broken": "q01.md"} {
		p, ok := found[path]
		if !ok || (want == "") != (p.Problem == "") || !strings.Contains(p.Problem, want) {
			t.Errorf("%s: %+v, want a problem with %q", path, p, want)
		}
	}
	if found["broken"].Title != "Broken" {
		t.Errorf("a broken scenario lost its title: %+v", found["broken"])
	}
	added, err := m.AddSeveral(ctx, root, "", []string{"good"})
	if err != nil || added[0].Err != nil || added[0].Record.LocalPath != filepath.Join(root, "good") {
		t.Errorf("add from a folder: %+v, %v", added, err)
	}
}

func TestSearchForScenariosHasLimits(t *testing.T) {
	m, _, tmp := newSafetyManager(t)
	root, outside := filepath.Join(tmp, "root"), filepath.Join(tmp, "outside")
	writeSamplePack(t, filepath.Join(root, "a", "b", "c"), "deep", "Deep", "1.0.0", "1.0.0")
	writeSamplePack(t, filepath.Join(root, "a", "b", "d", "e"), "deeper", "Deeper", "1.0.0", "1.0.0")
	writeSamplePack(t, filepath.Join(root, ".hidden"), "hidden", "Hidden", "1.0.0", "1.0.0")
	writeSamplePack(t, outside, "outside", "Outside", "1.0.0", "1.0.0")
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Skipf("no links here: %v", err)
	}
	if found := findIn(t, m, root); len(found) != 1 || found["a/b/c"].ID != "deep" {
		t.Errorf("found %+v", found)
	}

	empty := t.TempDir()
	if _, err := m.Add(context.Background(), AddOptions{Source: empty}); err == nil || !strings.Contains(err.Error(), "there is no urumi.yaml") {
		t.Errorf("empty folder: %v", err)
	}
	if _, err := m.AddSeveral(context.Background(), root, "", []string{"../outside"}); err != nil {
		t.Fatal(err)
	} else if added, _ := m.AddSeveral(context.Background(), root, "", []string{"../outside"}); added[0].Err == nil {
		t.Error("added a folder outside the source")
	}
}

func TestUnlistedScenarios(t *testing.T) {
	ctx := context.Background()
	m, _, tmp := newSafetyManager(t)
	root := filepath.Join(tmp, "root")
	for _, id := range []string{"normal", "example", "broken"} {
		writeSamplePack(t, filepath.Join(root, id), id, id, "1.0.0", "1.0.0")
	}
	for _, id := range []string{"example", "broken"} {
		file := filepath.Join(root, id, "urumi.yaml")
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(strings.Replace(string(raw), "metadata:\n", "metadata:\n  unlisted: true\n", 1)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Remove(filepath.Join(root, "broken", "prompts", "q01.md")); err != nil {
		t.Fatal(err)
	}

	if found := findIn(t, m, root); len(found) != 1 || found["normal"].ID != "normal" {
		t.Errorf("found %+v, want only the normal scenario", found)
	}
	if rec, err := m.Add(ctx, AddOptions{Source: root, Subpath: "example"}); err != nil || rec.ID != "example" {
		t.Errorf("adding an unlisted scenario by its folder: %+v, %v", rec, err)
	}

	if err := os.RemoveAll(filepath.Join(root, "normal")); err != nil {
		t.Fatal(err)
	}
	_, err := m.Add(ctx, AddOptions{Source: root})
	if err == nil || !strings.Contains(err.Error(), "unlisted") || !strings.Contains(err.Error(), "broken, example") {
		t.Errorf("only unlisted scenarios: %v", err)
	}
}

func writePackRoot(t *testing.T, dir, id, title string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	body := "apiVersion: urumi.dev/v1beta1\nkind: Pack\nmetadata:\n  id: " + id + "\n  title: " + title + "\n  version: 0.1.0\n"
	if err := os.WriteFile(filepath.Join(dir, "urumi.yaml"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// A folder whose urumi.yaml is a Pack is installed whole, with every scenario in it, even two levels down.
func TestAPackIsInstalledWhole(t *testing.T) {
	ctx := context.Background()
	m, _, tmp := newSafetyManager(t)
	root := filepath.Join(tmp, "bundle")
	writePackRoot(t, root, "bundle", "Bundle")
	writeSamplePack(t, filepath.Join(root, "scenarios", "one"), "one", "One", "1.0.0", "0.1.0")
	writeSamplePack(t, filepath.Join(root, "scenarios", "two"), "two", "Two", "1.0.0", "0.1.0")

	rec, err := m.Add(ctx, AddOptions{Source: root})
	if err != nil {
		t.Fatalf("add a pack: %v", err)
	}
	if rec.ID != "bundle" || rec.Title != "Bundle" || rec.Version != "0.1.0" || rec.LocalPath != root {
		t.Errorf("record = %+v, want the pack bundle at its folder", rec)
	}
	if !strings.Contains(rec.ManifestJSON, `"kind":"Pack"`) {
		t.Errorf("manifest = %s, want the pack's", rec.ManifestJSON)
	}

	// Trusting the pack's source covers each scenario in it.
	if got := m.SourceOf(ctx, filepath.Join(root, "scenarios", "two")); got != root {
		t.Errorf("source of a scenario in the pack = %q, want the pack's folder %q", got, root)
	}
	if other := filepath.Join(tmp, "bundle-other"); m.SourceOf(ctx, other) != other {
		t.Errorf("a folder next to the pack is counted as part of it")
	}

	// One broken scenario keeps the whole pack out, and says which.
	broken := filepath.Join(tmp, "broken")
	writePackRoot(t, broken, "broken", "Broken")
	writeSamplePack(t, filepath.Join(broken, "good"), "good", "Good", "1.0.0", "0.1.0")
	old := filepath.Join(broken, "old")
	if err := os.MkdirAll(old, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(old, "exam.yaml"), []byte("apiVersion: urumi.dev/v1\nkind: ExamPack\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var invalid *ValidationError
	if _, err := m.Add(ctx, AddOptions{Source: broken}); !errors.As(err, &invalid) || !strings.Contains(err.Error(), "Rename it to urumi.yaml") {
		t.Errorf("a pack with an old folder: %v, want a validation error with the rename message", err)
	}

	// A pack that needs a newer Urumi says so before anything else.
	newer := filepath.Join(tmp, "newer")
	writePackRoot(t, newer, "newer", "Newer")
	raw, _ := os.ReadFile(filepath.Join(newer, "urumi.yaml"))
	if err := os.WriteFile(filepath.Join(newer, "urumi.yaml"), []byte(strings.Replace(string(raw), "version: 0.1.0\n", "version: 0.1.0\n  minAppVersion: 9.0.0\n", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	writeSamplePack(t, filepath.Join(newer, "one"), "n-one", "One", "1.0.0", "0.1.0")
	var tooOld *IncompatibleVersionError
	if _, err := m.Add(ctx, AddOptions{Source: newer}); !errors.As(err, &tooOld) {
		t.Errorf("a pack for a newer Urumi: %v", err)
	}
}

// A source with several packs lists each pack once, and the scenarios that are in no pack.
func TestASourceWithSeveralPacksListsThePacks(t *testing.T) {
	ctx := context.Background()
	m, _, tmp := newSafetyManager(t)
	repo := filepath.Join(tmp, "repo")
	writePackRoot(t, filepath.Join(repo, "openbao"), "openbao", "OpenBao")
	writeSamplePack(t, filepath.Join(repo, "openbao", "scenarios", "seal"), "seal", "Seal", "1.0.0", "0.1.0")
	writeSamplePack(t, filepath.Join(repo, "openbao", "scenarios", "policies"), "policies", "Policies", "1.0.0", "0.1.0")
	writePackRoot(t, filepath.Join(repo, "opentofu"), "opentofu", "OpenTofu")
	writeSamplePack(t, filepath.Join(repo, "opentofu", "state"), "state", "State", "1.0.0", "0.1.0")
	writeSamplePack(t, filepath.Join(repo, "loose"), "loose", "Loose", "1.0.0", "0.1.0")
	// Same ID as a pack in this source.
	writeSamplePack(t, filepath.Join(repo, "zz", "openbao"), "openbao", "Clash", "1.0.0", "0.1.0")

	found := findIn(t, m, repo)
	if len(found) != 4 {
		t.Fatalf("found = %+v, want two packs and two loose scenarios", found)
	}
	if p := found["openbao"]; p.Kind != "Pack" || p.Scenarios != 2 || p.ID != "openbao" || p.Title != "OpenBao" || p.Problem != "" {
		t.Errorf("openbao = %+v, want a pack with 2 scenarios", p)
	}
	if p := found["opentofu"]; p.Kind != "Pack" || p.Scenarios != 1 {
		t.Errorf("opentofu = %+v, want a pack with 1 scenario", p)
	}
	if p := found["loose"]; p.Kind != "Scenario" || p.Problem != "" {
		t.Errorf("loose = %+v, want an installable scenario", p)
	}
	if p := found["zz/openbao"]; !strings.Contains(p.Problem, "same ID as the pack in openbao") {
		t.Errorf("clash = %+v, want the same-ID problem", p)
	}
	if _, ok := found["openbao/scenarios/seal"]; ok {
		t.Error("a scenario inside a pack is listed on its own")
	}

	results, err := m.AddSeveral(ctx, repo, "", []string{"openbao", "loose"})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range results {
		if r.Err != nil {
			t.Errorf("add %s: %v", r.Subpath, r.Err)
		}
	}
	if results[0].Record.ID != "openbao" || results[1].Record.ID != "loose" {
		t.Errorf("records = %+v, %+v", results[0].Record, results[1].Record)
	}
	if p := findIn(t, m, repo)["openbao"]; !p.Installed {
		t.Errorf("openbao = %+v, want it marked installed", p)
	}
}

// Adding a folder that has only the old exam.yaml says how to fix it, instead of "there is no urumi.yaml".
func TestAddingAnOldFolderExplainsTheRename(t *testing.T) {
	m, _, tmp := newSafetyManager(t)
	old := filepath.Join(tmp, "old")
	if err := os.MkdirAll(old, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(old, "exam.yaml"), []byte("apiVersion: urumi.dev/v1\nkind: ExamPack\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := m.Add(context.Background(), AddOptions{Source: old})
	if err == nil || !strings.Contains(err.Error(), "Rename it to urumi.yaml") {
		t.Fatalf("Add(old folder) = %v, want the rename message", err)
	}
}

// A collection on its own can't be added: it only makes sense in its pack.
func TestAddingACollectionFolderIsRefused(t *testing.T) {
	m, _, tmp := newSafetyManager(t)
	dir := filepath.Join(tmp, "bootcamp")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "urumi.yaml"), []byte("apiVersion: urumi.dev/v1beta1\nkind: Collection\nmetadata:\n  id: bootcamp\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := m.Add(context.Background(), AddOptions{Source: dir})
	if err == nil || !strings.Contains(err.Error(), "collection") {
		t.Fatalf("Add(collection folder) = %v, want a refusal that names the collection", err)
	}
}
