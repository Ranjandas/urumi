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
	_, _, err := m.Add(context.Background(), AddOptions{Source: source})
	var several *SeveralPacksError
	if !errors.As(err, &several) {
		t.Fatalf("Add(%s) = %v, want a list of exams", source, err)
	}
	return several, err
}

func TestSeveralExamsFromOneRepository(t *testing.T) {
	ctx := context.Background()
	m, _, tmp := newSafetyManager(t)
	repo := filepath.Join(tmp, "repo")
	for _, id := range []string{"one", "two"} {
		writeSamplePack(t, filepath.Join(repo, "packs", id), id, "Exam "+id, "1.0.0", "1.0.0")
	}
	listed := commitAll(t, repo)
	src := "file://" + repo

	several, _ := listIn(t, m, src)
	if several.Commit != listed || len(several.Packs) != 2 || several.Packs[0].Title != "Exam one" || several.Packs[0].Problem != "" {
		t.Fatalf("list = %+v", several)
	}
	if recs, _ := m.List(ctx); len(recs) != 0 {
		t.Fatalf("listing installed something: %v", recs)
	}

	// The repository changes after the user saw the list.
	for _, id := range []string{"one", "two"} {
		writeSamplePack(t, filepath.Join(repo, "packs", id), id, "Exam "+id, "2.0.0", "1.0.0")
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
		t.Error("the exams have different sources, so each would ask for trust")
	}
	if got := findIn(t, m, src)["packs/one"]; !got.Installed || got.Problem != "" {
		t.Errorf("listed again: %+v", got)
	}

	// Each exam is updated and removed alone, and updates follow the branch.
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
	if _, err := os.Stat(filepath.Join(added[2].Record.LocalPath, "exam.yaml")); err != nil {
		t.Errorf("removing one exam broke the other: %v", err)
	}
	leftovers, _ := filepath.Glob(filepath.Join(tmp, "packs", fetchPrefix+"*"))
	if len(leftovers) > 0 {
		t.Errorf("left behind: %v", leftovers)
	}
}

func TestFoundExamsShowTheirProblems(t *testing.T) {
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
	if _, _, err := m.Add(ctx, AddOptions{Source: elsewhere}); err != nil {
		t.Fatal(err)
	}

	found := findIn(t, m, root)
	for path, want := range map[string]string{"good": "", "newer": "9.0.0", "same": "same ID as the exam in good", "taken": elsewhere, "broken": "q01.md"} {
		p, ok := found[path]
		if !ok || (want == "") != (p.Problem == "") || !strings.Contains(p.Problem, want) {
			t.Errorf("%s: %+v, want a problem with %q", path, p, want)
		}
	}
	if found["broken"].Title != "Broken" {
		t.Errorf("a broken exam lost its title: %+v", found["broken"])
	}
	added, err := m.AddSeveral(ctx, root, "", []string{"good"})
	if err != nil || added[0].Err != nil || added[0].Record.LocalPath != filepath.Join(root, "good") {
		t.Errorf("add from a folder: %+v, %v", added, err)
	}
}

func TestSearchForExamsHasLimits(t *testing.T) {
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
	if _, _, err := m.Add(context.Background(), AddOptions{Source: empty}); err == nil || !strings.Contains(err.Error(), "there is no exam.yaml") {
		t.Errorf("empty folder: %v", err)
	}
	if _, err := m.AddSeveral(context.Background(), root, "", []string{"../outside"}); err != nil {
		t.Fatal(err)
	} else if added, _ := m.AddSeveral(context.Background(), root, "", []string{"../outside"}); added[0].Err == nil {
		t.Error("added a folder outside the source")
	}
}

func TestUnlistedExams(t *testing.T) {
	ctx := context.Background()
	m, _, tmp := newSafetyManager(t)
	root := filepath.Join(tmp, "root")
	for _, id := range []string{"normal", "example", "broken"} {
		writeSamplePack(t, filepath.Join(root, id), id, id, "1.0.0", "1.0.0")
	}
	for _, id := range []string{"example", "broken"} {
		file := filepath.Join(root, id, "exam.yaml")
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
		t.Errorf("found %+v, want only the normal exam", found)
	}
	if rec, _, err := m.Add(ctx, AddOptions{Source: root, Subpath: "example"}); err != nil || rec.ID != "example" {
		t.Errorf("adding an unlisted exam by its folder: %+v, %v", rec, err)
	}

	if err := os.RemoveAll(filepath.Join(root, "normal")); err != nil {
		t.Fatal(err)
	}
	_, _, err := m.Add(ctx, AddOptions{Source: root})
	if err == nil || !strings.Contains(err.Error(), "unlisted") || !strings.Contains(err.Error(), "broken, example") {
		t.Errorf("only unlisted exams: %v", err)
	}
}
