package packmgr

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Ranjandas/urumi/internal/store"
)

func commitAll(t *testing.T, repo string) string {
	t.Helper()
	if _, err := os.Stat(filepath.Join(repo, ".git")); err != nil {
		runGit(t, repo, "init", "-q")
	}
	runGit(t, repo, "add", "-A")
	runGit(t, repo, "-c", "user.name=Urumi", "-c", "user.email=ci@urumi.dev", "commit", "-qm", "change")
	cmd := exec.Command("git", "rev-parse", "HEAD")
	cmd.Dir = repo
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(out))
}

func newSafetyManager(t *testing.T) (*Manager, *store.Store, string) {
	t.Helper()
	tmp := t.TempDir()
	st, err := store.Open(filepath.Join(tmp, "urumi.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return New(Config{Store: st, PacksDir: filepath.Join(tmp, "packs"), CurrentVersion: "1.0.0"}), st, tmp
}

func TestGitSourcesNeedEncryption(t *testing.T) {
	for src, ok := range map[string]bool{
		"https://example.com/p.git": true, "ssh://git@example.com/p": true, "git@example.com:o/p.git": true,
		"file:///tmp/p": true, "http://localhost:80/p": true, "http://127.0.0.1/p": true,
		"http://example.com/p": false, "git://example.com/p": false, "ftp://example.com/p": false,
		"--upload-pack=x.git": false, "ext::sh -c x.git": false,
	} {
		if err := checkGitSource(src, ""); (err == nil) != ok {
			t.Errorf("checkGitSource(%q) = %v, want ok = %v", src, err, ok)
		}
	}
	if checkGitSource("https://example.com/p", "--orphan") == nil {
		t.Error("a ref that looks like an option was accepted")
	}
	const remote = "https://example.com/catalog.json"
	for src, ok := range map[string]bool{
		"https://example.com/p.git#v1": true, "git@example.com:o/p.git": true,
		"file:///etc": false, "/home/me/pack": false, "./pack": false, "http://localhost/p": false, "https://127.0.0.1/p": false,
	} {
		if err := checkCatalogEntrySource(remote, src); (err == nil) != ok {
			t.Errorf("remote catalog entry %q = %v, want ok = %v", src, err, ok)
		}
	}
}

func TestCatalogsNeedEncryption(t *testing.T) {
	m, _, _ := newSafetyManager(t)
	if _, err := m.SubscribeCatalog(t.Context(), "http://example.com/catalog.json"); err == nil || !strings.Contains(err.Error(), "refusing") {
		t.Errorf("plain http catalog: %v", err)
	}
	ts := httptest.NewServer(http.RedirectHandler("http://example.com/catalog.json", http.StatusFound))
	defer ts.Close()
	if _, err := m.SubscribeCatalog(t.Context(), ts.URL); err == nil || !strings.Contains(err.Error(), "refusing") {
		t.Errorf("redirect to plain http: %v", err)
	}
}

func TestFailedUpdateKeepsInstalledPack(t *testing.T) {
	ctx := context.Background()
	m, st, tmp := newSafetyManager(t)
	repo := filepath.Join(tmp, "repo")
	writeSamplePack(t, repo, "p", "P", "1.0.0", "1.0.0")
	first := commitAll(t, repo)
	src := "file://" + repo
	rec, _, err := m.Add(ctx, AddOptions{Source: src})
	if err != nil {
		t.Fatal(err)
	}
	if rec.Commit != first {
		t.Errorf("commit = %q, want %q", rec.Commit, first)
	}

	// A version for a newer Urumi, with a field this one does not know.
	manifest := filepath.Join(repo, "urumi.yaml")
	raw, _ := os.ReadFile(manifest)
	next := strings.Replace(string(raw), `minAppVersion: "1.0.0"`, `minAppVersion: "9.0.0"`, 1) + "futureField: true\n"
	if err := os.WriteFile(manifest, []byte(next), 0o644); err != nil {
		t.Fatal(err)
	}
	commitAll(t, repo)

	stillWorks := func(after string) {
		t.Helper()
		got, err := st.GetInstalledPack(ctx, "p")
		if err != nil || got.Version != "1.0.0" || got.Commit != first {
			t.Fatalf("after %s: record = %+v err = %v", after, got, err)
		}
		if _, err := m.checkPack(got.LocalPath); err != nil {
			t.Fatalf("after %s the installed pack is broken: %v", after, err)
		}
		entries, _ := os.ReadDir(filepath.Join(tmp, "packs"))
		if len(entries) != 1 {
			t.Fatalf("after %s the packs folder has leftovers: %v", after, entries)
		}
	}
	var newer *IncompatibleVersionError
	if _, err := m.Update(ctx, UpdateOptions{PackID: "p"}); !errors.As(err, &newer) || newer.Required != "9.0.0" {
		t.Errorf("update error should name the version needed: %v", err)
	}
	stillWorks("update")
	if _, _, err := m.Add(ctx, AddOptions{Source: src}); !errors.As(err, &newer) {
		t.Errorf("add again: %v", err)
	}
	stillWorks("adding it again")

	// A crash between the two renames of an update.
	installed := rec.LocalPath
	if err := os.Rename(installed, installed+backupSuffix); err != nil {
		t.Fatal(err)
	}
	New(Config{Store: st, PacksDir: filepath.Join(tmp, "packs"), CurrentVersion: "1.0.0"})
	stillWorks("a crash")
}

func TestUpdateShowsChangedFilesAndPinsCommits(t *testing.T) {
	ctx := context.Background()
	m, _, tmp := newSafetyManager(t)
	repo := filepath.Join(tmp, "repo")
	writeSamplePack(t, repo, "p", "P", "1.0.0", "1.0.0")
	first := commitAll(t, repo)
	if err := os.WriteFile(filepath.Join(repo, "up.sh"), []byte("echo hi\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "prompts", "q01.md"), []byte("New text"), 0o644); err != nil {
		t.Fatal(err)
	}
	second := commitAll(t, repo)
	src := "file://" + repo

	if rec, _, err := m.Add(ctx, AddOptions{Source: src, Commit: first}); err != nil || rec.Commit != first {
		t.Fatalf("pinned install: %+v %v", rec, err)
	}
	if recs, err := m.Update(ctx, UpdateOptions{PackID: "p"}); err != nil || recs[0].Commit != first {
		t.Fatalf("a pinned pack moved: %+v %v", recs, err)
	}
	if _, _, err := m.Add(ctx, AddOptions{Source: src, Commit: strings.Repeat("0", 40)}); err == nil {
		t.Error("a commit that does not exist was installed")
	}

	if err := m.Remove(ctx, "p"); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "branch", "stable", first)
	if _, _, err := m.Add(ctx, AddOptions{Source: src, Ref: "stable"}); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "branch", "-f", "stable", second)
	var asked []string
	refuse := func(_ store.InstalledPackRecord, commit string, files []string) bool {
		asked = append(files, commit)
		return false
	}
	var changes *ChangesError
	if _, err := m.Update(ctx, UpdateOptions{PackID: "p", Approve: refuse}); !errors.As(err, &changes) {
		t.Fatalf("refused update: %v", err)
	}
	if !slices.Equal(asked, []string{"up.sh", second}) {
		t.Errorf("asked about %q", asked)
	}
	if recs, _ := m.List(ctx); recs[0].Commit != first {
		t.Error("a refused update was applied")
	}
	if recs, err := m.Update(ctx, UpdateOptions{PackID: "p"}); err != nil || recs[0].Commit != second {
		t.Errorf("update = %+v %v", recs, err)
	}
}

func TestPackFromAnotherSourceNeedsConsent(t *testing.T) {
	ctx := context.Background()
	m, _, tmp := newSafetyManager(t)
	first, second := filepath.Join(tmp, "a"), filepath.Join(tmp, "b")
	for _, repo := range []string{first, second} {
		writeSamplePack(t, repo, "p", "P", "1.0.0", "1.0.0")
		commitAll(t, repo)
	}
	old, _, err := m.Add(ctx, AddOptions{Source: "file://" + first})
	if err != nil {
		t.Fatal(err)
	}
	var conflict *SourceConflictError
	if _, _, err := m.Add(ctx, AddOptions{Source: "file://" + second}); !errors.As(err, &conflict) {
		t.Fatalf("replacing without consent: %v", err)
	}
	rec, _, err := m.Add(ctx, AddOptions{Source: "file://" + second, Replace: true})
	if err != nil {
		t.Fatal(err)
	}
	if got := m.SourceOf(ctx, rec.LocalPath); got != "file://"+second {
		t.Errorf("source = %q", got)
	}
	if _, err := os.Stat(old.LocalPath); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the replaced pack's files are still there: %v", err)
	}
}

func TestPackInUseIsNotChanged(t *testing.T) {
	ctx := context.Background()
	m, st, tmp := newSafetyManager(t)
	repo := filepath.Join(tmp, "repo")
	writeSamplePack(t, repo, "p", "P", "1.0.0", "1.0.0")
	commitAll(t, repo)
	rec, _, err := m.Add(ctx, AddOptions{Source: "file://" + repo})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.CreateSession(ctx, &store.SessionRecord{ID: "sess-1", PackID: "p", PackVersion: "1.0.0", PackDir: rec.LocalPath, Profile: "exec", Driver: "exec", Mode: "practice", State: "kept"}); err != nil {
		t.Fatal(err)
	}
	_, updateErr := m.Update(ctx, UpdateOptions{PackID: "p"})
	_, _, addErr := m.Add(ctx, AddOptions{Source: "file://" + repo})
	for what, err := range map[string]error{"update": updateErr, "add": addErr, "remove": m.Remove(ctx, "p")} {
		var inUse *InUseError
		if !errors.As(err, &inUse) || !strings.Contains(err.Error(), "sess-1") {
			t.Errorf("%s: %v", what, err)
		}
	}
	if err := st.UpdateSessionState(ctx, "sess-1", "completed", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := m.Remove(ctx, "p"); err != nil {
		t.Errorf("remove after the session: %v", err)
	}
}
