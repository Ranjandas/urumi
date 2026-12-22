package packmgr

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSourcesWithSignInDetailsAreRefused(t *testing.T) {
	m, st, _ := newSafetyManager(t)
	for _, src := range []string{
		"https://me:s3cret@example.com/p.git", "https://s3cret@example.com/p.git#v1", "http://me:s3cret@localhost/p",
		"ssh://git:s3cret@example.com/p", "https://me:s3#cret@example.com/p.git", "https://me:s3cret%@example.com/p.git",
		"https://me:s3cret/x@example.com/p.git",
	} {
		_, err := m.Add(t.Context(), AddOptions{Source: src})
		if err == nil || strings.Contains(err.Error(), "s3") {
			t.Errorf("Add(%q) = %v; want it refused without repeating the secret", src, err)
		}
		if _, err := m.AddSeveral(t.Context(), src, "", []string{"a"}); err == nil || strings.Contains(err.Error(), "s3") {
			t.Errorf("AddSeveral(%q) = %v", src, err)
		}
	}
	if recs, _ := st.ListInstalledPacks(t.Context()); len(recs) != 0 {
		t.Errorf("stored %+v", recs)
	}
	for _, src := range []string{"https://example.com/@me/p.git", "ssh://git@example.com/p", "git@example.com:o/p.git", "file:///tmp/a@b", "/tmp/a@b", "https://example.com/p#v@1"} {
		if err := checkNoSignIn(src); err != nil {
			t.Errorf("checkNoSignIn(%q) = %v", src, err)
		}
	}
}

func TestStoredSignInDetailsAreRemoved(t *testing.T) {
	ctx := context.Background()
	m, st, tmp := newSafetyManager(t)
	repo := filepath.Join(tmp, "repo")
	writeSamplePack(t, repo, "p", "P", "1.0.0", "1.0.0")
	commitAll(t, repo)
	rec, err := m.Add(ctx, AddOptions{Source: "file://" + repo})
	if err != nil {
		t.Fatal(err)
	}
	// As an earlier version left it.
	const old = "https://me:s3cret@example.com/p.git"
	rec.SourceURL = old + "#v1"
	if err := st.UpsertInstalledPack(ctx, rec); err != nil {
		t.Fatal(err)
	}
	runGit(t, rec.LocalPath, "remote", "set-url", "origin", old)

	New(Config{Store: st, PacksDir: filepath.Join(tmp, "packs"), CurrentVersion: "1.0.0"})
	got, err := st.GetInstalledPack(ctx, "p")
	if err != nil || got.SourceURL != "https://example.com/p.git#v1" || got.Commit != rec.Commit {
		t.Errorf("record = %+v, %v", got, err)
	}
	if conf, err := os.ReadFile(filepath.Join(rec.LocalPath, ".git", "config")); err != nil || strings.Contains(string(conf), "s3cret") || !strings.Contains(string(conf), "https://example.com/p.git") {
		t.Errorf("git config = %s, %v", conf, err)
	}
}
