package packmgr

import (
	"context"
	"net/http"
	"net/http/httptest"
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

func TestCatalogsWithSignInOrSecretQueryAreRefused(t *testing.T) {
	m, st, _ := newSafetyManager(t)
	for _, raw := range []string{
		"https://me:s3cret@example.com/catalog.json",
		"https://s3cret@example.com/catalog.json",
		"http://me:s3cret@127.0.0.1:8080/catalog.json",
		"https://me:s3#cret@example.com/catalog.json",
		"https://example.com/catalog.json?token=s3cret",
		"https://example.com/catalog.json?api_key=s3cret",
		"https://example.com/catalog.json?X-Amz-Signature=s3cret",
		"https://example.com/catalog.json?v=1&access_token=s3cret",
	} {
		if _, err := m.SubscribeCatalog(t.Context(), raw); err == nil || strings.Contains(err.Error(), "s3") {
			t.Errorf("SubscribeCatalog(%q) = %v; want refusal without repeating secret", raw, err)
		}
		if err := m.AddPendingCatalog(t.Context(), raw, "Test"); err == nil || strings.Contains(err.Error(), "s3") {
			t.Errorf("AddPendingCatalog(%q) = %v; want refusal without repeating secret", raw, err)
		}
	}
	if srcs, _ := st.ListCatalogSources(t.Context()); len(srcs) != 0 {
		t.Errorf("stored catalog sources = %+v, want none", srcs)
	}
	// Non-secret query parameters and local paths with @ are still allowed.
	for _, okURL := range []string{
		"https://example.com/catalog.json",
		"https://example.com/catalog.json?channel=stable",
		"https://example.com/@org/catalog.json",
		"/tmp/user@host/catalog.json",
	} {
		if err := checkCatalogNoSignIn(okURL); err != nil {
			t.Errorf("checkCatalogNoSignIn(%q) = %v, want nil", okURL, err)
		}
	}
}

func TestCatalogAuthenticatesWithNetrc(t *testing.T) {
	const catalogJSON = `{
		"apiVersion": "urumi.dev/v1beta1",
		"kind": "Catalog",
		"metadata": { "name": "Private Packs" },
		"packs": []
	}`
	var gotUser, gotPass string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, p, ok := r.BasicAuth()
		gotUser, gotPass = u, p
		if !ok || u != "alice" || p != "top secret!" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(catalogJSON))
	}))
	t.Cleanup(srv.Close)

	netrcFile := filepath.Join(t.TempDir(), ".netrc")
	netrcBody := "# private catalog credentials\nmachine 127.0.0.1 login alice password \"top secret!\"\n"
	if err := os.WriteFile(netrcFile, []byte(netrcBody), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NETRC", netrcFile)

	_, st, tmp := newSafetyManager(t)
	m := New(Config{
		Store:          st,
		PacksDir:       filepath.Join(tmp, "packs"),
		CurrentVersion: "1.0.0",
		HTTPClient:     srv.Client(),
	})

	catalogURL := srv.URL + "/catalog.json"
	sum, err := m.SubscribeCatalog(t.Context(), catalogURL)
	if err != nil {
		t.Fatalf("SubscribeCatalog via netrc: %v", err)
	}
	if sum.Name != "Private Packs" || gotUser != "alice" || gotPass != "top secret!" {
		t.Fatalf("unexpected result: sum=%+v user=%q pass=%q", sum, gotUser, gotPass)
	}
	srcs, err := st.ListCatalogSources(t.Context())
	if err != nil || len(srcs) != 1 || srcs[0].URL != catalogURL {
		t.Fatalf("stored sources = %+v err=%v", srcs, err)
	}
	if strings.Contains(srcs[0].URL, "top secret") || strings.Contains(srcs[0].URL, "alice") {
		t.Fatalf("credentials leaked into stored URL: %q", srcs[0].URL)
	}
}

func TestNetrcParserAndSafeCatalogURL(t *testing.T) {
	entries := parseNetrc(`
# comment
machine example.com
  login bob
  password "pass with spaces"
  macdef init
    ignored line inside macro

default login fallback password defpass
`)
	if u, p, ok := matchNetrc(entries, "EXAMPLE.COM"); !ok || u != "bob" || p != "pass with spaces" {
		t.Fatalf("matchNetrc(example.com) = (%q, %q, %v)", u, p, ok)
	}
	if u, p, ok := matchNetrc(entries, "other.test"); !ok || u != "fallback" || p != "defpass" {
		t.Fatalf("matchNetrc(other.test) = (%q, %q, %v)", u, p, ok)
	}
	if got := SafeCatalogURL("https://me:s3cret@example.com/catalog.json?token=abc#frag"); got != "https://example.com/catalog.json" {
		t.Fatalf("SafeCatalogURL = %q", got)
	}
}
