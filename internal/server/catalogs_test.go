package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Ranjandas/urumi/internal/packmgr"
)

const officialCatalog = `{
  "apiVersion": "urumi.dev/v1beta1",
  "kind": "Catalog",
  "metadata": { "name": "Urumi Packs" },
  "packs": [
    { "id": "ops-bootcamp", "title": "Ops Bootcamp", "version": "0.1.0", "source": "https://example.com/urumi-packs.git", "ref": "main", "subpath": "ops-bootcamp" }
  ]
}`

// catalogHost serves the catalog while it is online, and fails like an unreachable site while it isn't.
func catalogHost(t *testing.T) (*httptest.Server, *atomic.Bool, *atomic.Int32) {
	t.Helper()
	online, hits := &atomic.Bool{}, &atomic.Int32{}
	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if !online.Load() {
			http.Error(w, "offline", http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte(officialCatalog))
	}))
	t.Cleanup(host.Close)
	return host, online, hits
}

type catalogsResponse struct {
	Catalogs []packmgr.CatalogSummary   `json:"catalogs"`
	Entries  []packmgr.CatalogPackEntry `json:"entries"`
}

func listCatalogs(t *testing.T, srv *Server, baseURL, method, path string) catalogsResponse {
	t.Helper()
	status, raw := apiCall(t, srv.Token(), method, baseURL+path, "{}")
	if status != http.StatusOK {
		t.Fatalf("%s %s: %d %s", method, path, status, raw)
	}
	var out catalogsResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// The official catalog is added once, the first time the Library asks. Offline, it stays with a reason, and a sync
// downloads it later. Removing it is permanent.
func TestTheOfficialCatalogIsAddedOnce(t *testing.T) {
	host, online, hits := catalogHost(t)
	srv, baseURL, _ := newTestServerWith(t, nil, func(c *Config) { c.DefaultCatalogURL = host.URL })

	got := listCatalogs(t, srv, baseURL, http.MethodGet, "/api/catalogs")
	if len(got.Catalogs) != 1 {
		t.Fatalf("catalogs = %+v, want the official one", got.Catalogs)
	}
	c := got.Catalogs[0]
	if c.URL != host.URL || c.Name != "Urumi Packs" || !c.Pending || c.SyncError == "" || len(got.Entries) != 0 {
		t.Errorf("offline: %+v", c)
	}
	if hits.Load() != 1 {
		t.Errorf("hits = %d, want one try", hits.Load())
	}

	// Asking again doesn't add it again, and without background syncs it doesn't try again either.
	again := listCatalogs(t, srv, baseURL, http.MethodGet, "/api/catalogs")
	if len(again.Catalogs) != 1 || hits.Load() != 1 {
		t.Errorf("again: %+v, hits %d", again.Catalogs, hits.Load())
	}

	// Retry, online.
	online.Store(true)
	synced := listCatalogs(t, srv, baseURL, http.MethodPost, "/api/catalogs/sync")
	if len(synced.Catalogs) != 1 || synced.Catalogs[0].Pending || synced.Catalogs[0].SyncError != "" || synced.Catalogs[0].PackCount != 1 || len(synced.Entries) != 1 {
		t.Fatalf("after a retry: %+v", synced)
	}

	if status, raw := apiCall(t, srv.Token(), http.MethodDelete, baseURL+"/api/catalogs?url="+host.URL, ""); status != http.StatusOK {
		t.Fatalf("remove: %d %s", status, raw)
	}
	if after := listCatalogs(t, srv, baseURL, http.MethodGet, "/api/catalogs"); len(after.Catalogs) != 0 {
		t.Errorf("the official catalog came back after it was removed: %+v", after.Catalogs)
	}
}

func TestNoOfficialCatalogWhenTurnedOff(t *testing.T) {
	srv, baseURL, _ := newTestServer(t, nil)
	if got := listCatalogs(t, srv, baseURL, http.MethodGet, "/api/catalogs"); len(got.Catalogs) != 0 {
		t.Errorf("catalogs = %+v", got.Catalogs)
	}
	if _, set, _ := srv.store.GetAppState(t.Context(), defaultCatalogKey); set {
		t.Error("the app state says the official catalog was added")
	}
}

// A sync that fails for one catalog still syncs the others, and says which one failed.
func TestSyncKeepsGoingPastAFailingCatalog(t *testing.T) {
	good, goodOnline, _ := catalogHost(t)
	goodOnline.Store(true)
	bad, _, _ := catalogHost(t)
	srv, baseURL, _ := newTestServer(t, nil)
	if _, err := srv.packMgr.SubscribeCatalog(t.Context(), good.URL); err != nil {
		t.Fatal(err)
	}
	if err := srv.packMgr.AddPendingCatalog(t.Context(), bad.URL, "Bad"); err != nil {
		t.Fatal(err)
	}
	got := listCatalogs(t, srv, baseURL, http.MethodPost, "/api/catalogs/sync")
	byURL := map[string]packmgr.CatalogSummary{}
	for _, c := range got.Catalogs {
		byURL[c.URL] = c
	}
	if c := byURL[good.URL]; c.SyncError != "" || c.Pending || c.PackCount != 1 {
		t.Errorf("good catalog: %+v", c)
	}
	if c := byURL[bad.URL]; c.SyncError == "" || !c.Pending {
		t.Errorf("bad catalog: %+v", c)
	}
}

// With background syncs on, opening the Library downloads a catalog that was never downloaded.
func TestStaleCatalogsSyncInTheBackground(t *testing.T) {
	host, online, _ := catalogHost(t)
	online.Store(true)
	srv, baseURL, _ := newTestServerWith(t, nil, func(c *Config) { c.CatalogAutoSync = true })
	if err := srv.packMgr.AddPendingCatalog(t.Context(), host.URL, "Pending"); err != nil {
		t.Fatal(err)
	}
	first := listCatalogs(t, srv, baseURL, http.MethodGet, "/api/catalogs")
	if len(first.Catalogs) != 1 || !first.Catalogs[0].Pending {
		t.Fatalf("first: %+v", first.Catalogs)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		got := listCatalogs(t, srv, baseURL, http.MethodGet, "/api/catalogs")
		if !got.Catalogs[0].Pending {
			if got.Catalogs[0].PackCount != 1 || len(got.Entries) != 1 {
				t.Errorf("synced: %+v", got)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the catalog was never synced in the background")
		}
		time.Sleep(50 * time.Millisecond)
	}
}
