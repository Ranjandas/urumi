package server

import (
	"context"
	"log/slog"
	"time"

	"github.com/Ranjandas/urumi/internal/applog"
	"github.com/Ranjandas/urumi/internal/packmgr"
)

const (
	// DefaultCatalogURL is the official catalog, which `urumi ui` subscribes new installs to once.
	DefaultCatalogURL  = "https://packs.urumi.dev/catalog.json"
	defaultCatalogName = "Urumi Packs"
	// defaultCatalogKey records in app state that the official catalog was added, so removing it is permanent.
	defaultCatalogKey = "default_catalog_added"

	// catalogStaleAfter is how old a catalog may get before opening the Library syncs it in the background.
	catalogStaleAfter = 6 * time.Hour
	// catalogRetryAfter keeps an offline computer from trying again on every request.
	catalogRetryAfter = 5 * time.Minute
	// firstSyncTimeout bounds the one sync that a request waits for: the first download of the official catalog.
	firstSyncTimeout      = 8 * time.Second
	backgroundSyncTimeout = time.Minute
)

// ensureDefaultCatalog subscribes to the official catalog the first time the Library asks for catalogs, and tries to
// download it at once. Offline, the subscription stays, with the error, and a later sync downloads it.
func (s *Server) ensureDefaultCatalog(ctx context.Context) {
	if s.defaultCatalogURL == "" {
		return
	}
	first, err := s.store.SetAppStateOnce(ctx, defaultCatalogKey, s.defaultCatalogURL)
	if err != nil || !first {
		return
	}
	if err := s.packMgr.AddPendingCatalog(ctx, s.defaultCatalogURL, defaultCatalogName); err != nil {
		slog.Error("the official catalog was not added", "error", err)
		return
	}
	syncCtx, cancel := context.WithTimeout(ctx, firstSyncTimeout)
	defer cancel()
	s.syncOne(syncCtx, s.defaultCatalogURL)
}

// syncOne downloads one catalog and records how it went.
func (s *Server) syncOne(ctx context.Context, url string) {
	_, err := s.packMgr.SubscribeCatalog(ctx, url)
	s.catalogMu.Lock()
	defer s.catalogMu.Unlock()
	if err != nil {
		s.catalogErrs[url] = err.Error()
		slog.Warn("a catalog was not downloaded", "catalog", packmgr.SafeCatalogURL(url), "error", err)
	} else {
		delete(s.catalogErrs, url)
	}
}

// syncStaleCatalogs downloads, in the background, the catalogs that were never downloaded or are older than
// catalogStaleAfter. It runs at most once at a time, and at most every catalogRetryAfter.
func (s *Server) syncStaleCatalogs(catalogs []packmgr.CatalogSummary) {
	if !s.catalogAutoSync {
		return
	}
	var stale []string
	for _, c := range catalogs {
		if c.Pending || time.Since(c.SyncedAt) > catalogStaleAfter {
			stale = append(stale, c.URL)
		}
	}
	if len(stale) == 0 {
		return
	}
	s.catalogMu.Lock()
	if s.catalogSyncing || time.Since(s.catalogTried) < catalogRetryAfter {
		s.catalogMu.Unlock()
		return
	}
	s.catalogSyncing, s.catalogTried = true, time.Now()
	s.catalogMu.Unlock()

	go func() {
		defer applog.Recover("download catalogs")
		defer func() {
			s.catalogMu.Lock()
			s.catalogSyncing = false
			s.catalogMu.Unlock()
		}()
		ctx, cancel := context.WithTimeout(context.Background(), backgroundSyncTimeout)
		defer cancel()
		for _, url := range stale {
			s.syncOne(ctx, url)
		}
	}()
}

// withSyncErrors adds each catalog's last sync error.
func (s *Server) withSyncErrors(catalogs []packmgr.CatalogSummary) []packmgr.CatalogSummary {
	s.catalogMu.Lock()
	defer s.catalogMu.Unlock()
	for i := range catalogs {
		catalogs[i].SyncError = s.catalogErrs[catalogs[i].URL]
	}
	return catalogs
}
