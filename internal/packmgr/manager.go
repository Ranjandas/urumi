package packmgr

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Ranjandas/urumi/internal/pack"
	"github.com/Ranjandas/urumi/internal/store"
	"github.com/Ranjandas/urumi/pkg/schema"
	"github.com/Ranjandas/urumi/pkg/version"
	"github.com/santhosh-tekuri/jsonschema/v6"
	"gopkg.in/yaml.v3"
)

var nonSlugChars = regexp.MustCompile(`[^a-zA-Z0-9._-]+`)

// IncompatibleVersionError indicates a pack requires a newer Urumi binary.
type IncompatibleVersionError struct {
	Required string
	Current  string
}

func (e *IncompatibleVersionError) Error() string {
	return fmt.Sprintf("pack requires Urumi >= %s (current %s); upgrade Urumi to install or launch this pack", e.Required, e.Current)
}

// ValidationError carries structured urumi.dev/v1 validation issues.
type ValidationError struct {
	Issues []pack.Issue
}

func (e *ValidationError) Error() string {
	if len(e.Issues) == 0 {
		return "pack manifest failed validation"
	}
	return fmt.Sprintf("pack manifest failed validation (%d issue(s)): %s %s",
		len(e.Issues), e.Issues[0].Path, e.Issues[0].Message)
}

// AddOptions specifies how to install a pack from local path, Git URL, or Catalog ID.
type AddOptions struct {
	Source  string `json:"source"`
	Ref     string `json:"ref,omitempty"`
	Subpath string `json:"subpath,omitempty"`
	// Commit installs exactly this commit.
	Commit string `json:"commit,omitempty"`
	// Replace allows replacing a pack with the same ID from another source.
	Replace bool `json:"replace,omitempty"`
}

// CatalogSummary describes a subscribed catalog.
type CatalogSummary struct {
	URL         string    `json:"url"`
	Name        string    `json:"name"`
	Description string    `json:"description,omitempty"`
	PackCount   int       `json:"packCount"`
	SyncedAt    time.Time `json:"syncedAt"`
	// Pending marks a subscription whose catalog hasn't been downloaded yet, or was saved in an older format. The
	// next sync downloads it.
	Pending bool `json:"pending,omitempty"`
	// SyncError says why the last sync of this catalog failed, such as being offline.
	SyncError string `json:"syncError,omitempty"`
}

// CatalogPackEntry represents an indexed catalog pack enriched with install and compatibility status.
type CatalogPackEntry struct {
	schema.CatalogPack
	CatalogURL            string `json:"catalogUrl"`
	CatalogName           string `json:"catalogName"`
	Installed             bool   `json:"installed"`
	Compatible            bool   `json:"compatible"`
	IncompatibilityReason string `json:"incompatibilityReason,omitempty"`
}

// Manager handles multi-source pack installation, updates, removals, catalog subscriptions, and minAppVersion checks.
type Manager struct {
	store          *store.Store
	packsDir       string
	currentVersion string
	httpClient     *http.Client
}

// Config configures a Pack Manager.
type Config struct {
	Store          *store.Store
	PacksDir       string
	CurrentVersion string
	HTTPClient     *http.Client
}

// New constructs a Pack Manager.
func New(cfg Config) *Manager {
	curVer := strings.TrimSpace(cfg.CurrentVersion)
	if curVer == "" {
		curVer = version.Version
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	packsDir := strings.TrimSpace(cfg.PacksDir)
	if packsDir == "" {
		home, _ := os.UserHomeDir()
		if home != "" {
			packsDir = filepath.Join(home, ".urumi", "packs")
		} else {
			packsDir = filepath.Join(os.TempDir(), "urumi-packs")
		}
	}
	// Redirects must not lead to an unencrypted address either.
	checked := *client
	checked.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New("too many redirects")
		}
		return checkCatalogURL(req.URL)
	}
	m := &Manager{
		store:          cfg.Store,
		packsDir:       packsDir,
		currentVersion: curVer,
		httpClient:     &checked,
	}
	m.recoverInterrupted()
	m.removeStoredSignIns()
	return m
}

// removeStoredSignIns removes the sign-in details that earlier versions kept with a pack's address, in the
// database and in the pack's clone. Updates then sign in the way git does.
func (m *Manager) removeStoredSignIns() {
	if m.store == nil {
		return
	}
	ctx := context.Background()
	installed, err := m.store.ListInstalledPacks(ctx)
	if err != nil {
		return
	}
	for _, rec := range installed {
		secret := signIn(rec.SourceURL)
		if rec.SourceType != "git" || secret == "" {
			continue
		}
		rec.SourceURL = strings.Replace(rec.SourceURL, secret, "", 1)
		_ = m.store.ReplacePackAddress(ctx, rec.ID, rec.SourceURL)
		// Named in full, or git would look for a repository in the folders above.
		if gitDir := filepath.Join(m.managedRoot(&rec), ".git"); filepath.IsAbs(gitDir) && isDir(gitDir) {
			base, _ := splitSourceRef(rec.SourceURL)
			_, _ = git(ctx, "", "", "--git-dir="+gitDir, "remote", "set-url", "origin", base)
		}
	}
}

// CheckMinAppVersion validates whether the current Urumi version satisfies a pack's minAppVersion.
func (m *Manager) CheckMinAppVersion(minAppVersion string) error {
	minReq := strings.TrimSpace(minAppVersion)
	if minReq == "" {
		return nil
	}
	cur := m.currentVersion
	if version.IsSourceBuild(cur) {
		return nil
	}
	if _, err := version.ParseSemVer(cur); err != nil {
		// Unreleased commit/dev ldflags tags pass cleanly.
		return nil
	}
	ok, err := version.SatisfiesMin(cur, minReq)
	if err != nil {
		return &IncompatibleVersionError{Required: minReq, Current: cur}
	}
	if !ok {
		return &IncompatibleVersionError{Required: minReq, Current: cur}
	}
	return nil
}

// SourceConflictError reports that another source already provides a pack with this ID.
type SourceConflictError struct {
	ID      string
	Current string
	New     string
}

func (e *SourceConflictError) Error() string {
	return fmt.Sprintf("pack %q is already installed from %s. Adding it from %s would replace it", e.ID, e.Current, e.New)
}

// InUseError reports that the labs of some sessions still need a pack's files.
type InUseError struct {
	ID       string
	Sessions []string
}

func (e *InUseError) Error() string {
	return fmt.Sprintf("pack %q is in use by %s. Finish the session or remove its lab first", e.ID, strings.Join(e.Sessions, ", "))
}

// ChangesError reports an update that the user has not approved yet.
type ChangesError struct {
	ID     string
	Commit string
	Files  []string
}

func (e *ChangesError) Error() string {
	return fmt.Sprintf("the update of pack %q changes files that can run commands on your computer: %s", e.ID, strings.Join(e.Files, ", "))
}

// checkEarlyMinAppVersion reads minAppVersion before anything else, because a newer manifest may use fields that
// this version does not know.
func (m *Manager) checkEarlyMinAppVersion(dir string) error {
	var early struct {
		Metadata struct {
			MinAppVersion string `yaml:"minAppVersion"`
		} `yaml:"metadata"`
	}
	if raw, err := os.ReadFile(filepath.Join(dir, pack.ManifestFileName)); err == nil {
		if yaml.Unmarshal(raw, &early) == nil {
			return m.CheckMinAppVersion(early.Metadata.MinAppVersion)
		}
	}
	return nil
}

// installable is what can be installed from a folder: one scenario, or a pack with its scenarios.
type installable struct {
	ID, Title, Version string
	// Manifest is the scenario or the pack, kept with the installed record.
	Manifest any
}

// checkFolder validates a folder that is a scenario or a pack. A pack is checked with every scenario in it. A folder
// with no manifest is a pack without one, called implicitID, if that is set.
func (m *Manager) checkFolder(dir, implicitID string) (*installable, error) {
	if _, err := pack.ReadHeader(dir); errors.Is(err, pack.ErrNoManifest) && implicitID != "" && isDir(dir) {
		return m.checkImplicitPack(dir, implicitID)
	}
	if !pack.IsPack(dir) {
		p, err := m.checkPack(dir)
		if err != nil {
			return nil, err
		}
		return &installable{ID: p.Metadata.ID, Title: p.Metadata.Title, Version: p.Metadata.Version, Manifest: p}, nil
	}
	if err := m.checkEarlyMinAppVersion(dir); err != nil {
		return nil, err
	}
	rep, err := pack.ValidatePack(dir)
	if err != nil {
		return nil, fmt.Errorf("validate pack: %w", err)
	}
	if !rep.Valid {
		return nil, &ValidationError{Issues: rep.Issues}
	}
	pk, err := pack.LoadPack(dir)
	if err != nil {
		return nil, err
	}
	return &installable{ID: pk.Metadata.ID, Title: pk.Metadata.Title, Version: pk.Metadata.Version, Manifest: pk}, nil
}

// implicitPack is kept as the manifest of a pack that has none.
type implicitPack struct {
	Kind      string   `json:"kind"`
	ID        string   `json:"id"`
	Implicit  bool     `json:"implicit"`
	Scenarios []string `json:"scenarios"`
}

// checkImplicitPack validates every scenario in a folder that has no Pack manifest, as one pack called id.
func (m *Manager) checkImplicitPack(dir, id string) (*installable, error) {
	res := pack.FindScenarios(dir)
	var issues []pack.Issue
	for _, prob := range res.Problems {
		issues = append(issues, pack.Issue{Path: filepath.ToSlash(prob.Subpath), Message: prob.Err.Error()})
	}
	seen := map[string]string{}
	var ids []string
	for _, sub := range res.Scenarios {
		p, err := m.checkPack(filepath.Join(dir, sub))
		var invalid *ValidationError
		switch {
		case errors.As(err, &invalid):
			for _, is := range invalid.Issues {
				is.Path = filepath.ToSlash(filepath.Join(sub, is.Path))
				issues = append(issues, is)
			}
			continue
		case err != nil:
			return nil, fmt.Errorf("%s: %w", filepath.ToSlash(sub), err)
		}
		if first, dup := seen[p.Metadata.ID]; dup {
			issues = append(issues, pack.Issue{Path: filepath.ToSlash(sub), Message: fmt.Sprintf("the scenario ID %q is also used by %s. Scenario IDs must be unique within a pack", p.Metadata.ID, first)})
			continue
		}
		seen[p.Metadata.ID] = filepath.ToSlash(sub)
		ids = append(ids, p.Metadata.ID)
	}
	if len(issues) > 0 {
		return nil, &ValidationError{Issues: issues}
	}
	if len(ids) == 0 {
		return nil, fmt.Errorf("there is no %s in this folder, or in its subfolders up to %d levels down", pack.ManifestFileName, pack.MaxSearchDepth)
	}
	found := &installable{ID: id, Title: id}
	if len(ids) == 1 {
		// One scenario: the pack is the scenario.
		if p, err := pack.Load(filepath.Join(dir, res.Scenarios[0])); err == nil {
			found.Title, found.Version = p.Metadata.Title, p.Metadata.Version
		}
	}
	found.Manifest = implicitPack{Kind: pack.KindPack, ID: id, Implicit: true, Scenarios: ids}
	return found, nil
}

// checkPack validates a scenario's files.
func (m *Manager) checkPack(packDir string) (*schema.Scenario, error) {
	if err := m.checkEarlyMinAppVersion(packDir); err != nil {
		return nil, err
	}
	valRep, err := pack.Validate(packDir)
	if err != nil {
		return nil, fmt.Errorf("validate pack: %w", err)
	}
	if !valRep.Valid {
		return nil, &ValidationError{Issues: valRep.Issues}
	}
	return pack.Load(packDir)
}

// checkNotInUse refuses to change an installed pack while a lab may still need its files.
func (m *Manager) checkNotInUse(ctx context.Context, rec *store.InstalledPackRecord) error {
	root := m.managedRoot(rec)
	if root == "" {
		root = rec.LocalPath
	}
	sessions, err := m.store.ListActiveOrOrphanedSessions(ctx)
	if err != nil {
		return err
	}
	inUse := &InUseError{ID: rec.ID}
	for _, sess := range sessions {
		if rel, err := filepath.Rel(root, sess.PackDir); err == nil && filepath.IsLocal(rel) {
			inUse.Sessions = append(inUse.Sessions, sess.ID)
		}
	}
	if len(inUse.Sessions) > 0 {
		return inUse
	}
	return nil
}

// managedRoot returns the folder in PacksDir that holds a pack fetched with Git, or "" for a folder
// that belongs to the user.
func (m *Manager) managedRoot(rec *store.InstalledPackRecord) string {
	if rec.SourceType != "git" {
		return ""
	}
	packsDir, _ := filepath.Abs(m.packsDir)
	local, _ := filepath.Abs(rec.LocalPath)
	rel, err := filepath.Rel(packsDir, local)
	if err != nil || rel == "." || !filepath.IsLocal(rel) {
		return ""
	}
	return filepath.Join(packsDir, strings.Split(rel, string(filepath.Separator))[0])
}

func recordSource(rec *store.InstalledPackRecord) string {
	if rec.SourceType == "git" {
		return sourceKey(rec.SourceURL)
	}
	return rec.LocalPath
}

// SourceOf names the source of the scenario in packDir: the Git address or folder of the installed pack that holds
// it, or the folder itself. Trusting a pack's source covers every scenario in the pack.
func (m *Manager) SourceOf(ctx context.Context, packDir string) string {
	if abs, err := filepath.Abs(packDir); err == nil {
		packDir = abs
	}
	if installed, err := m.store.ListInstalledPacks(ctx); err == nil {
		best := -1
		for i := range installed {
			rel, err := filepath.Rel(installed[i].LocalPath, packDir)
			if err != nil || !filepath.IsLocal(rel) {
				continue
			}
			// The closest installed folder wins, for a scenario installed from inside a pack that is installed too.
			if best < 0 || len(installed[i].LocalPath) > len(installed[best].LocalPath) {
				best = i
			}
		}
		if best >= 0 {
			return recordSource(&installed[best])
		}
	}
	return packDir
}

// source is where a pack comes from, after looking up a catalog ID.
type source struct {
	base string // folder or Git address, without the ref
	ref  string // what to fetch: a branch, tag or commit
	// follow is the branch or tag that updates follow, when ref is a commit chosen from a catalog.
	follow  string
	subpath string
}

// recorded is the source kept with an installed pack, with the ref that updates follow.
func (s source) recorded() string {
	ref := s.follow
	if ref == "" {
		ref = s.ref
	}
	if ref == "" {
		return s.base
	}
	return s.base + "#" + ref
}

func (s source) withRef() string {
	if s.ref == "" {
		return s.base
	}
	return s.base + "#" + s.ref
}

func (m *Manager) resolveSource(ctx context.Context, opts AddOptions) (source, error) {
	rawSrc := strings.TrimSpace(opts.Source)
	if rawSrc == "" {
		return source{}, errors.New("source is required")
	}
	ref := strings.TrimSpace(opts.Ref)
	subpath := strings.TrimSpace(opts.Subpath)
	commit := strings.TrimSpace(opts.Commit)
	follow := ""

	// Allow shorthand catalog pack ID when not a filesystem path or URL.
	if _, err := os.Stat(rawSrc); err != nil && !IsGitSource(rawSrc) {
		if entry, found := m.findCatalogEntry(ctx, rawSrc); found {
			if err := checkCatalogEntrySource(entry.CatalogURL, entry.Source); err != nil {
				return source{}, err
			}
			rawSrc = entry.Source
			if ref == "" {
				ref = entry.Ref
				if commit == "" {
					commit = entry.Commit
					// Updates follow the catalog's tag or branch, not the commit it pins today.
					follow = entry.Ref
				}
			}
			if subpath == "" {
				subpath = entry.Subpath
			}
		}
	}

	if err := checkNoSignIn(rawSrc); err != nil {
		return source{}, err
	}
	baseSrc, hashRef := splitSourceRef(rawSrc)
	if ref == "" {
		ref = hashRef
	}
	if commit != "" {
		if !commitFormat.MatchString(commit) {
			return source{}, fmt.Errorf("commit %q is not a full commit ID", commit)
		}
		ref = commit
	}
	if !isDir(baseSrc) && !IsGitSource(baseSrc) {
		return source{}, fmt.Errorf("pack source %q is neither an existing directory, Git URL, nor catalog pack ID", rawSrc)
	}
	return source{base: baseSrc, ref: ref, follow: follow, subpath: subpath}, nil
}

// Add installs a pack from a local directory, Git repository URL (with optional #ref/Subpath), or
// subscribed catalog ID. The folder may be a scenario or a whole pack. If it is neither, but its subfolders hold
// packs or scenarios, it installs nothing and returns a SeveralPacksError that lists them.
func (m *Manager) Add(ctx context.Context, opts AddOptions) (*store.InstalledPackRecord, error) {
	src, err := m.resolveSource(ctx, opts)
	if err != nil {
		return nil, err
	}
	var root, commit string
	if isDir(src.base) {
		if root, err = filepath.Abs(src.base); err != nil {
			return nil, err
		}
	} else {
		parent, dir, head, err := m.fetch(ctx, src.base, src.ref)
		if err != nil {
			return nil, err
		}
		defer os.RemoveAll(parent)
		root, commit = dir, head
	}
	implicitID, err := m.checkForSeveral(ctx, src, root, commit)
	if err != nil {
		return nil, err
	}
	return m.addFrom(ctx, src, root, commit, implicitID, opts.Replace)
}

// addFrom installs the pack at src.subpath in root. For a Git source, root is a fetched repository at
// commit, and becomes the pack's own folder. For a local source, commit is empty and root stays in place.
// implicitID is the ID of a folder of scenarios that has no Pack manifest, or "".
func (m *Manager) addFrom(ctx context.Context, src source, root, commit, implicitID string, replace bool) (*store.InstalledPackRecord, error) {
	checkDir, err := resolveSubpath(root, src.subpath)
	if err != nil {
		return nil, err
	}
	rec := &store.InstalledPackRecord{SourceType: "local", LocalPath: checkDir}
	repoDir := ""
	if commit != "" {
		repoDir = filepath.Join(m.packsDir, SlugFromGitSource(src.base, src.subpath))
		if rec.LocalPath, err = resolveSubpath(repoDir, src.subpath); err != nil {
			return nil, err
		}
		rec.SourceType = "git"
		rec.SourceURL = src.recorded()
		rec.Commit = commit
	}

	found, err := m.checkFolder(checkDir, implicitID)
	if err != nil {
		return nil, err
	}
	fillFromManifest(rec, found)

	// What this pack replaces: the pack with the same ID, and one that had this folder.
	installed, err := m.store.ListInstalledPacks(ctx)
	if err != nil {
		return nil, err
	}
	var replaced []store.InstalledPackRecord
	for _, old := range installed {
		if old.ID != rec.ID && (repoDir == "" || m.managedRoot(&old) == "" || old.LocalPath != rec.LocalPath) {
			continue
		}
		if old.ID == rec.ID && !replace && recordSource(&old) != recordSource(rec) {
			return nil, &SourceConflictError{ID: rec.ID, Current: recordSource(&old), New: recordSource(rec)}
		}
		if err := m.checkNotInUse(ctx, &old); err != nil {
			return nil, err
		}
		replaced = append(replaced, old)
	}

	if repoDir == "" {
		err = m.store.UpsertInstalledPack(ctx, rec)
	} else {
		err = m.install(ctx, root, repoDir, rec)
	}
	if err != nil {
		return nil, err
	}
	for _, old := range replaced {
		if old.ID != rec.ID {
			_ = m.store.DeleteInstalledPack(ctx, old.ID)
		}
		if oldRoot := m.managedRoot(&old); oldRoot != "" && oldRoot != m.managedRoot(rec) {
			_ = os.RemoveAll(oldRoot)
		}
	}
	return rec, nil
}

func fillFromManifest(rec *store.InstalledPackRecord, found *installable) {
	rawManifest, _ := json.Marshal(found.Manifest)
	rec.ID = found.ID
	rec.Title = found.Title
	rec.Version = found.Version
	rec.ManifestJSON = string(rawManifest)
}

// List returns all installed pack records from the store.
func (m *Manager) List(ctx context.Context) ([]store.InstalledPackRecord, error) {
	return m.store.ListInstalledPacks(ctx)
}

// UpdateOptions selects the packs to update.
type UpdateOptions struct {
	// PackID selects one pack. Empty means all installed packs.
	PackID string
	// Approve is asked before an update that changes files other than text and pictures. Without it,
	// such updates are applied.
	Approve func(rec store.InstalledPackRecord, commit string, files []string) bool
}

// Update refreshes installed packs. If one fails, it keeps its current version and the others are
// still updated.
func (m *Manager) Update(ctx context.Context, opts UpdateOptions) ([]store.InstalledPackRecord, error) {
	var targets []store.InstalledPackRecord
	if id := strings.TrimSpace(opts.PackID); id != "" {
		rec, err := m.store.GetInstalledPack(ctx, id)
		if err != nil {
			return nil, err
		}
		targets = []store.InstalledPackRecord{*rec}
	} else {
		all, err := m.store.ListInstalledPacks(ctx)
		if err != nil {
			return nil, err
		}
		targets = all
	}

	updated := make([]store.InstalledPackRecord, 0, len(targets))
	var errs []error
	for _, rec := range targets {
		if err := m.updateOne(ctx, &rec, opts.Approve); err != nil {
			errs = append(errs, fmt.Errorf("update %q: %w", rec.ID, err))
			continue
		}
		updated = append(updated, rec)
	}
	return updated, errors.Join(errs...)
}

func (m *Manager) updateOne(ctx context.Context, rec *store.InstalledPackRecord, approve func(store.InstalledPackRecord, string, []string) bool) error {
	if err := m.checkNotInUse(ctx, rec); err != nil {
		return err
	}
	if rec.SourceType != "git" {
		found, err := m.checkFolder(rec.LocalPath, rec.ID)
		if err != nil {
			return err
		}
		if found.ID != rec.ID {
			return fmt.Errorf("the pack's ID is now %q. Remove it and add it again", found.ID)
		}
		fillFromManifest(rec, found)
		return m.store.UpsertInstalledPack(ctx, rec)
	}

	repoDir := m.managedRoot(rec)
	if repoDir == "" {
		return fmt.Errorf("%s is not in the packs folder %s", rec.LocalPath, m.packsDir)
	}
	subpath, err := filepath.Rel(repoDir, rec.LocalPath)
	if err != nil {
		return err
	}
	src, ref := splitSourceRef(rec.SourceURL)
	fetchRef := ref
	// A catalog may have moved the pack to another tag or branch, and pins it to a commit.
	if entry, found := m.findCatalogEntry(ctx, rec.ID); found && sourceKey(entry.Source) == sourceKey(src) {
		if entry.Ref != "" {
			ref = entry.Ref
		}
		fetchRef = ref
		if entry.Commit != "" {
			fetchRef = entry.Commit
		}
	}
	parent, fetched, commit, err := m.fetch(ctx, src, fetchRef)
	if err != nil {
		return err
	}
	defer os.RemoveAll(parent)
	newDir := filepath.Join(fetched, subpath)
	found, err := m.checkFolder(newDir, rec.ID)
	if err != nil {
		return err
	}
	if found.ID != rec.ID {
		return fmt.Errorf("the pack's ID is now %q. Remove it and add it again", found.ID)
	}
	if approve != nil && isDir(rec.LocalPath) {
		changed, err := pack.ChangedFiles(rec.LocalPath, newDir)
		if err != nil {
			return err
		}
		changed = slices.DeleteFunc(changed, isPassiveFile)
		if len(changed) > 0 && !approve(*rec, commit, changed) {
			return &ChangesError{ID: rec.ID, Commit: commit, Files: changed}
		}
	}

	next := *rec
	fillFromManifest(&next, found)
	next.Commit = commit
	next.SourceURL = src
	if ref != "" {
		next.SourceURL += "#" + ref
	}
	if err := m.install(ctx, fetched, repoDir, &next); err != nil {
		return err
	}
	*rec = next
	return nil
}

// isPassiveFile reports whether a pack file is only shown, so that it cannot run commands.
func isPassiveFile(name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".md", ".png", ".jpg", ".jpeg", ".gif", ".webp", ".svg":
		return true
	}
	return strings.EqualFold(path.Base(name), "LICENSE")
}

// Remove deletes an installed pack entry and removes its managed clone inside PacksDir (never user-owned directories).
func (m *Manager) Remove(ctx context.Context, packID string) error {
	rec, err := m.store.GetInstalledPack(ctx, packID)
	if err != nil {
		return err
	}
	if err := m.checkNotInUse(ctx, rec); err != nil {
		return err
	}
	if err := m.store.DeleteInstalledPack(ctx, packID); err != nil {
		return err
	}
	if root := m.managedRoot(rec); root != "" {
		_ = os.RemoveAll(root)
	}
	return nil
}

// SubscribeCatalog fetches, validates and stores a catalog subscription.
func (m *Manager) SubscribeCatalog(ctx context.Context, rawURL string) (*CatalogSummary, error) {
	cleaned := strings.TrimSpace(rawURL)
	if cleaned == "" {
		return nil, errors.New("catalog URL or path is required")
	}
	if err := checkCatalogNoSignIn(cleaned); err != nil {
		return nil, err
	}
	idx, rawBytes, err := m.fetchAndValidateCatalog(ctx, cleaned)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	if err := m.store.UpsertCatalogSource(ctx, &store.CatalogSourceRecord{
		URL:       cleaned,
		Name:      idx.Metadata.Name,
		IndexJSON: string(rawBytes),
		SyncedAt:  now,
	}); err != nil {
		return nil, err
	}
	return &CatalogSummary{
		URL:         cleaned,
		Name:        idx.Metadata.Name,
		Description: idx.Metadata.Description,
		PackCount:   len(idx.Packs),
		SyncedAt:    now,
	}, nil
}

// AddPendingCatalog subscribes to a catalog without downloading it, unless it is already subscribed. The next sync
// downloads it, so a subscription made offline still works later.
func (m *Manager) AddPendingCatalog(ctx context.Context, rawURL, name string) error {
	cleaned := strings.TrimSpace(rawURL)
	if cleaned == "" {
		return errors.New("catalog URL or path is required")
	}
	if err := checkCatalogNoSignIn(cleaned); err != nil {
		return err
	}
	sources, err := m.store.ListCatalogSources(ctx)
	if err != nil {
		return err
	}
	for _, src := range sources {
		if src.URL == cleaned {
			return nil
		}
	}
	return m.store.UpsertCatalogSource(ctx, &store.CatalogSourceRecord{URL: cleaned, Name: name, IndexJSON: "{}", SyncedAt: time.Unix(0, 0).UTC()})
}

// SyncCatalogs re-fetches and validates every subscribed catalog source. A catalog that fails doesn't stop the
// others: the error names each one that failed.
func (m *Manager) SyncCatalogs(ctx context.Context) ([]CatalogSummary, error) {
	sources, err := m.store.ListCatalogSources(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]CatalogSummary, 0, len(sources))
	var errs []error
	for _, src := range sources {
		summary, err := m.SubscribeCatalog(ctx, src.URL)
		if err != nil {
			errs = append(errs, fmt.Errorf("sync catalog %q: %w", SafeCatalogURL(src.URL), err))
			continue
		}
		out = append(out, *summary)
	}
	return out, errors.Join(errs...)
}

// ListCatalogs returns subscribed catalogs and all indexed entries enriched with compatibility and install state.
func (m *Manager) ListCatalogs(ctx context.Context) ([]CatalogSummary, []CatalogPackEntry, error) {
	sources, err := m.store.ListCatalogSources(ctx)
	if err != nil {
		return nil, nil, err
	}
	installedList, _ := m.store.ListInstalledPacks(ctx)
	installedMap := make(map[string]struct{}, len(installedList))
	for _, p := range installedList {
		installedMap[p.ID] = struct{}{}
	}

	summaries := make([]CatalogSummary, 0, len(sources))
	var entries []CatalogPackEntry

	for _, src := range sources {
		var idx schema.Catalog
		if err := json.Unmarshal([]byte(src.IndexJSON), &idx); err != nil || idx.Kind != schema.CatalogKind {
			// Not downloaded yet, or saved by an older version in an older format. The next sync replaces it.
			summaries = append(summaries, CatalogSummary{URL: src.URL, Name: src.Name, SyncedAt: src.SyncedAt, Pending: true})
			continue
		}
		summaries = append(summaries, CatalogSummary{
			URL:         src.URL,
			Name:        idx.Metadata.Name,
			Description: idx.Metadata.Description,
			PackCount:   len(idx.Packs),
			SyncedAt:    src.SyncedAt,
		})
		for _, entry := range idx.Packs {
			_, isInstalled := installedMap[entry.ID]
			compat := true
			reason := ""
			if err := m.CheckMinAppVersion(entry.MinAppVersion); err != nil {
				compat = false
				reason = err.Error()
			}
			if err := checkCatalogEntrySource(src.URL, entry.Source); err != nil {
				compat = false
				reason = err.Error()
			}
			entries = append(entries, CatalogPackEntry{
				CatalogPack:           entry,
				CatalogURL:            src.URL,
				CatalogName:           idx.Metadata.Name,
				Installed:             isInstalled,
				Compatible:            compat,
				IncompatibilityReason: reason,
			})
		}
	}
	return summaries, entries, nil
}

// UnsubscribeCatalog removes a catalog subscription by URL.
func (m *Manager) UnsubscribeCatalog(ctx context.Context, rawURL string) error {
	return m.store.DeleteCatalogSource(ctx, strings.TrimSpace(rawURL))
}

func (m *Manager) findCatalogEntry(ctx context.Context, id string) (CatalogPackEntry, bool) {
	_, entries, err := m.ListCatalogs(ctx)
	if err != nil {
		return CatalogPackEntry{}, false
	}
	for _, e := range entries {
		if e.ID == id {
			return e, true
		}
	}
	return CatalogPackEntry{}, false
}

func (m *Manager) fetchAndValidateCatalog(ctx context.Context, source string) (*schema.Catalog, []byte, error) {
	if err := checkCatalogNoSignIn(source); err != nil {
		return nil, nil, err
	}
	safeSource := SafeCatalogURL(source)
	var raw []byte
	var err error

	if strings.HasPrefix(source, "http://") || strings.HasPrefix(source, "https://") {
		req, reqErr := http.NewRequestWithContext(ctx, http.MethodGet, source, nil)
		if reqErr != nil {
			return nil, nil, fmt.Errorf("invalid catalog address %q", safeSource)
		}
		if err := checkCatalogURL(req.URL); err != nil {
			return nil, nil, err
		}
		if req.URL.Scheme == "https" && req.Header.Get("Authorization") == "" {
			if user, pass, ok := lookupNetrc(req.URL.Hostname()); ok {
				req.SetBasicAuth(user, pass)
			}
		}
		resp, doErr := m.httpClient.Do(req)
		if doErr != nil {
			var ue *url.Error
			if errors.As(doErr, &ue) {
				doErr = ue.Err
			}
			return nil, nil, fmt.Errorf("fetch catalog %q: %w", safeSource, doErr)
		}
		defer resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, nil, fmt.Errorf("fetch catalog %q returned HTTP %d", safeSource, resp.StatusCode)
		}
		raw, err = io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		if err != nil {
			return nil, nil, fmt.Errorf("read catalog %q: %w", safeSource, err)
		}
	} else {
		path := source
		if strings.HasPrefix(source, "file://") {
			u, parseErr := url.Parse(source)
			if parseErr != nil {
				return nil, nil, parseErr
			}
			path = u.Path
		}
		raw, err = os.ReadFile(path)
		if err != nil {
			return nil, nil, fmt.Errorf("read catalog file %q: %w", source, err)
		}
	}

	if err := m.checkCatalogFormat(raw); err != nil {
		return nil, nil, err
	}
	idx, err := ParseCatalog(raw)
	if err != nil {
		return nil, nil, err
	}
	return idx, raw, nil
}

// checkCatalogFormat says to upgrade Urumi when the catalog needs a newer one to read it, instead of
// reporting the fields this version doesn't know.
func (m *Manager) checkCatalogFormat(raw []byte) error {
	var head struct {
		Metadata struct {
			MinAppVersion string `json:"minAppVersion"`
		} `json:"metadata"`
	}
	if json.Unmarshal(raw, &head) != nil || head.Metadata.MinAppVersion == "" {
		return nil
	}
	ok, err := version.SatisfiesMin(m.currentVersion, head.Metadata.MinAppVersion)
	if err != nil || ok {
		return nil
	}
	return fmt.Errorf("this catalog needs Urumi %s or newer, and this is %s. Upgrade Urumi to use it", head.Metadata.MinAppVersion, m.currentVersion)
}

// ParseCatalog validates a catalog file against the catalog schema and reads it.
func ParseCatalog(raw []byte) (*schema.Catalog, error) {
	var head struct {
		APIVersion    string `json:"apiVersion"`
		Kind          string `json:"kind"`
		SchemaVersion string `json:"schemaVersion"`
	}
	if json.Unmarshal(raw, &head) == nil && head.Kind == "" && head.SchemaVersion != "" {
		return nil, errors.New("this catalog is in the old catalog.v1 format. Its author can write the new one with urumi catalog build")
	}
	if err := validateCatalogJSON(raw); err != nil {
		return nil, err
	}
	var idx schema.Catalog
	if err := json.Unmarshal(raw, &idx); err != nil {
		return nil, fmt.Errorf("decode catalog JSON: %w", err)
	}
	return &idx, nil
}

func validateCatalogJSON(raw []byte) error {
	instance, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return fmt.Errorf("invalid catalog JSON: %w", err)
	}
	schemaDoc, err := jsonschema.UnmarshalJSON(bytes.NewReader(schema.CatalogV1beta1SchemaJSON))
	if err != nil {
		return fmt.Errorf("internal catalog schema error: %w", err)
	}
	compiler := jsonschema.NewCompiler()
	if err := compiler.AddResource("catalog.v1beta1.schema.json", schemaDoc); err != nil {
		return err
	}
	compiled, err := compiler.Compile("catalog.v1beta1.schema.json")
	if err != nil {
		return err
	}
	if err := compiled.Validate(instance); err != nil {
		return fmt.Errorf("the catalog doesn't match the catalog schema: %w", err)
	}
	return nil
}

// IsGitSource reports whether src looks like a supported Git remote URL.
func IsGitSource(src string) bool {
	base, _ := splitSourceRef(src)
	return strings.HasPrefix(base, "https://") ||
		strings.HasPrefix(base, "http://") ||
		strings.HasPrefix(base, "ssh://") ||
		strings.HasPrefix(base, "git://") ||
		strings.HasPrefix(base, "file://") ||
		strings.HasPrefix(base, "git@") ||
		scpSource.MatchString(base) ||
		strings.HasSuffix(base, ".git")
}

// SlugFromGitSource produces a filesystem-safe unique directory name for a cloned Git pack.
func SlugFromGitSource(src, subpath string) string {
	trimmed := strings.TrimSuffix(strings.TrimSuffix(src, "/"), ".git")
	base := path.Base(trimmed)
	slug := nonSlugChars.ReplaceAllString(base, "-")
	slug = strings.Trim(slug, "-")
	if slug == "" {
		slug = "pack"
	}
	sum := sha256.Sum256([]byte(src + "::" + subpath))
	return fmt.Sprintf("%s-%s", slug, hex.EncodeToString(sum[:4]))
}

func splitSourceRef(raw string) (string, string) {
	if idx := strings.LastIndexByte(raw, '#'); idx > 0 {
		return raw[:idx], raw[idx+1:]
	}
	return raw, ""
}

func resolveSubpath(root, subpath string) (string, error) {
	if subpath == "" {
		return root, nil
	}
	clean := filepath.Clean(subpath)
	if filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("invalid subpath %q", subpath)
	}
	return filepath.Join(root, clean), nil
}
