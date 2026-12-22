package packmgr

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/Ranjandas/urumi/internal/pack"
	"github.com/Ranjandas/urumi/pkg/schema"
)

// BuildOptions says what urumi catalog build reads and where the packs come from.
type BuildOptions struct {
	// Dir is a pack, or a folder with packs below it, in a Git repository.
	Dir string
	// Source is the Git address people install from. It defaults to the repository's origin.
	Source string
	// Ref is the tag or branch that updates follow. It defaults to a tag on HEAD, else the current branch.
	Ref string
	// Name and Description describe the catalog. Name defaults to the pack's title, or the repository's name.
	Name        string
	Description string
	// AllowLocal accepts a source on this computer, for trying a catalog out. Remote catalogs can't use one.
	AllowLocal bool
}

// BuildCatalog reads the packs in a Git repository, validates each with its scenarios, and returns a catalog that
// points to the repository's HEAD commit.
func BuildCatalog(ctx context.Context, opts BuildOptions) (*schema.Catalog, error) {
	dir, err := filepath.Abs(opts.Dir)
	if err != nil {
		return nil, err
	}
	top, err := git(ctx, dir, "", "rev-parse", "--show-toplevel")
	if err != nil {
		return nil, fmt.Errorf("%s is not in a Git repository. A catalog points to a commit, so the packs must be committed", dir)
	}
	if resolved, err := filepath.EvalSymlinks(top); err == nil {
		top = resolved
	}
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		dir = resolved
	}
	if dirty, _ := git(ctx, dir, "", "status", "--porcelain", "--untracked-files=normal", "--", "."); dirty != "" {
		return nil, fmt.Errorf("this folder has changes that aren't committed. Commit them first: the catalog points to HEAD, which doesn't have them")
	}
	commit, err := git(ctx, dir, "", "rev-parse", "HEAD")
	if err != nil {
		return nil, fmt.Errorf("this repository has no commits yet: %w", err)
	}

	source := strings.TrimSpace(opts.Source)
	if source == "" {
		if source, err = git(ctx, dir, "", "remote", "get-url", "origin"); err != nil || source == "" {
			return nil, fmt.Errorf("this repository has no origin remote. Give the address people install from with --source")
		}
	}
	if err := checkNoSignIn(source); err != nil {
		return nil, err
	}
	if !opts.AllowLocal && (!IsGitSource(source) || strings.HasPrefix(source, "file://")) {
		return nil, fmt.Errorf("the source %q is on this computer, so nobody else can install from it. Give a Git address with --source", source)
	}
	ref := strings.TrimSpace(opts.Ref)
	if ref == "" {
		if ref, _ = git(ctx, dir, "", "describe", "--tags", "--exact-match", "HEAD"); ref == "" {
			ref, _ = git(ctx, dir, "", "symbolic-ref", "--short", "-q", "HEAD")
		}
	}

	packDirs, err := packFolders(dir)
	if err != nil {
		return nil, err
	}
	cat := &schema.Catalog{APIVersion: pack.APIVersion, Kind: schema.CatalogKind}
	seen := map[string]string{}
	var problems []string
	for _, packDir := range packDirs {
		entry, errs := catalogEntry(packDir, top)
		if len(errs) > 0 {
			problems = append(problems, errs...)
			continue
		}
		if first, dup := seen[entry.ID]; dup {
			problems = append(problems, fmt.Sprintf("%s: the pack ID %q is also used by %s", displayDir(entry.Subpath), entry.ID, displayDir(first)))
			continue
		}
		seen[entry.ID] = entry.Subpath
		entry.Source, entry.Ref, entry.Commit = source, ref, commit
		cat.Packs = append(cat.Packs, entry)
	}
	if len(problems) > 0 {
		return nil, fmt.Errorf("the catalog wasn't written, because:\n  %s", strings.Join(problems, "\n  "))
	}

	cat.Metadata.Name = strings.TrimSpace(opts.Name)
	if cat.Metadata.Name == "" {
		if len(cat.Packs) == 1 {
			cat.Metadata.Name = cat.Packs[0].Title
		} else {
			cat.Metadata.Name = filepath.Base(top)
		}
	}
	cat.Metadata.Description = strings.TrimSpace(opts.Description)
	// The commit's time, not the clock's, so that building twice gives the same file.
	if when, err := git(ctx, dir, "", "log", "-1", "--format=%cI", "HEAD"); err == nil {
		if t, err := time.Parse(time.RFC3339, when); err == nil {
			cat.Metadata.UpdatedAt = t.UTC().Format(time.RFC3339)
		}
	}

	cat.Metadata.MinAppVersion = catalogFormatVersion(cat)

	raw, err := json.Marshal(cat)
	if err != nil {
		return nil, err
	}
	if _, err := ParseCatalog(raw); err != nil {
		return nil, fmt.Errorf("the catalog doesn't match its own schema, which is a bug in Urumi: %w", err)
	}
	return cat, nil
}

// packFolders returns dir if it is a pack, else the packs below it. Scenarios that are in no pack are an error: a
// catalog lists packs, and a folder of scenarios has no ID or version of its own.
func packFolders(dir string) ([]string, error) {
	if pack.IsPack(dir) {
		return []string{dir}, nil
	}
	res := pack.FindScenarios(dir)
	packs := outermost(res.Packs)
	var loose []string
	for _, sub := range res.Scenarios {
		if insideAny(sub, packs) == "" {
			loose = append(loose, filepath.ToSlash(sub))
		}
	}
	if len(loose) > 0 {
		return nil, fmt.Errorf("these scenarios are in no pack: %s. Put an %s with kind: Pack in the folder that holds them", strings.Join(loose, ", "), pack.ManifestFileName)
	}
	if len(packs) == 0 {
		return nil, fmt.Errorf("there is no pack in this folder, or in its subfolders up to %d levels down", pack.MaxSearchDepth)
	}
	out := make([]string, len(packs))
	for i, p := range packs {
		out[i] = filepath.Join(dir, p)
	}
	return out, nil
}

// catalogEntry validates the pack in packDir with all its scenarios, and describes it for a catalog.
func catalogEntry(packDir, top string) (schema.CatalogPack, []string) {
	subpath := ""
	if rel, err := filepath.Rel(top, packDir); err == nil && rel != "." {
		subpath = filepath.ToSlash(rel)
	}
	rep, err := pack.ValidatePack(packDir)
	if err != nil {
		return schema.CatalogPack{}, []string{fmt.Sprintf("%s: %v", displayDir(subpath), err)}
	}
	if !rep.Valid {
		var out []string
		for _, is := range rep.Issues {
			out = append(out, fmt.Sprintf("%s: %s: %s", displayDir(subpath), is.Path, is.Message))
		}
		return schema.CatalogPack{}, out
	}
	pk, err := pack.LoadPack(packDir)
	if err != nil {
		return schema.CatalogPack{}, []string{fmt.Sprintf("%s: %v", displayDir(subpath), err)}
	}
	entry := schema.CatalogPack{
		ID:            pk.Metadata.ID,
		Title:         pk.Metadata.Title,
		Version:       pk.Metadata.Version,
		MinAppVersion: pk.Metadata.MinAppVersion,
		Authors:       pk.Metadata.Authors,
		License:       pk.Metadata.License,
		Summary:       pk.Metadata.Summary,
		Homepage:      pk.Metadata.Homepage,
		Subpath:       subpath,
	}
	found := pack.FindScenarios(packDir)
	for _, sub := range found.Collections {
		c, err := pack.LoadCollection(filepath.Join(packDir, sub))
		if err != nil {
			return schema.CatalogPack{}, []string{fmt.Sprintf("%s: %v", displayDir(subpath), err)}
		}
		entry.Contents = append(entry.Contents, schema.CatalogItem{
			Kind:          pack.KindCollection,
			ID:            c.Metadata.ID,
			Title:         c.Metadata.Title,
			Summary:       c.Metadata.Summary,
			Difficulty:    c.Metadata.Difficulty,
			Tags:          c.Metadata.Tags,
			ScenarioCount: len(c.Scenarios),
		})
	}
	for _, sub := range found.Scenarios {
		p, err := pack.Load(filepath.Join(packDir, sub))
		if err != nil {
			return schema.CatalogPack{}, []string{fmt.Sprintf("%s: %v", displayDir(subpath), err)}
		}
		entry.Contents = append(entry.Contents, schema.CatalogItem{
			Kind:       pack.KindScenario,
			ID:         p.Metadata.ID,
			Title:      p.Metadata.Title,
			Summary:    p.Metadata.Summary,
			Difficulty: p.Metadata.Difficulty,
			Duration:   p.Settings.Duration,
			Tags:       p.Metadata.Tags,
			Tools:      catalogTools(p),
		})
	}
	return entry, nil
}

// catalogTools lists the tools a scenario may download, in any of its profiles, once each.
func catalogTools(p *schema.Scenario) []schema.CatalogTool {
	var out []schema.CatalogTool
	seen := map[string]bool{}
	for _, name := range sortedProfiles(p) {
		for _, t := range p.Infrastructure.Profiles[name].Tools {
			key := t.Name + " " + t.Version
			if seen[key] {
				continue
			}
			seen[key] = true
			files := make(map[string]schema.CatalogToolFile, len(t.Files))
			for platform, f := range t.Files {
				files[platform] = schema.CatalogToolFile{URL: f.URL, Size: f.Size}
			}
			out = append(out, schema.CatalogTool{Name: t.Name, Version: t.Version, Files: files})
		}
	}
	return out
}

func sortedProfiles(p *schema.Scenario) []string {
	names := make([]string, 0, len(p.Infrastructure.Profiles))
	for name := range p.Infrastructure.Profiles {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// catalogFormatVersion is the oldest Urumi that reads the catalog: 0.4.0 when a scenario lists tools,
// as older versions refuse a catalog with fields they don't know.
func catalogFormatVersion(cat *schema.Catalog) string {
	for _, p := range cat.Packs {
		for _, item := range p.Contents {
			if len(item.Tools) > 0 {
				return "0.4.0"
			}
		}
	}
	return ""
}

func displayDir(subpath string) string {
	if subpath == "" {
		return "the top folder"
	}
	return subpath
}
