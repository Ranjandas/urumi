package packmgr

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/Ranjandas/urumi/internal/pack"
	"github.com/Ranjandas/urumi/internal/store"
)

const (
	maxSearchDepth   = 3
	maxSearchFolders = 5000
	maxFoundPacks    = 200
)

// FoundPack is an exam in a subfolder of a source.
type FoundPack struct {
	Subpath string `json:"subpath"`
	ID      string `json:"id,omitempty"`
	Title   string `json:"title,omitempty"`
	Version string `json:"version,omitempty"`
	// Installed says that this source's exam is in the library already.
	Installed bool `json:"installed,omitempty"`
	// Problem says why the exam can't be installed.
	Problem string `json:"problem,omitempty"`
}

// SeveralPacksError reports that a source holds exams in its subfolders, and which ones.
type SeveralPacksError struct {
	// Source is the folder or Git address to pass to AddSeveral, with its ref.
	Source string
	// Commit is the commit that was searched. It is empty for a local folder.
	Commit string
	Packs  []FoundPack
	// Incomplete says that the search stopped at a limit.
	Incomplete bool
}

func (e *SeveralPacksError) Error() string {
	if len(e.Packs) == 1 {
		return "there is no exam at the top of this source, but there is one in a subfolder"
	}
	return fmt.Sprintf("there is no exam at the top of this source, but there are %d in its subfolders", len(e.Packs))
}

// checkForSeveral returns nil if src points to a folder with its own exam.yaml.
func (m *Manager) checkForSeveral(ctx context.Context, src source, root, commit string) error {
	dir, err := resolveSubpath(root, src.subpath)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(filepath.Join(dir, pack.ManifestFileName)); !errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if !isDir(dir) {
		return fmt.Errorf("there is no folder %q in this source", src.subpath)
	}
	subpaths, incomplete := findPacks(dir)
	if len(subpaths) == 0 {
		return fmt.Errorf("there is no %s in this folder, or in its subfolders up to %d levels down", pack.ManifestFileName, maxSearchDepth)
	}

	byID := map[string]store.InstalledPackRecord{}
	installed, err := m.store.ListInstalledPacks(ctx)
	if err != nil {
		return err
	}
	for _, rec := range installed {
		byID[rec.ID] = rec
	}
	found := &SeveralPacksError{Source: src.withRef(), Commit: commit, Incomplete: incomplete}
	seen := map[string]string{}
	var unlisted []string
	for _, sub := range subpaths {
		p, hide := m.describePack(filepath.Join(dir, sub))
		p.Subpath = filepath.ToSlash(filepath.Join(src.subpath, sub))
		if hide {
			unlisted = append(unlisted, p.Subpath)
			continue
		}
		if first, dup := seen[p.ID]; dup && p.ID != "" && p.Problem == "" {
			p.Problem = fmt.Sprintf("It has the same ID as the exam in %s.", first)
		} else if p.ID != "" {
			seen[p.ID] = p.Subpath
		}
		if old, ok := byID[p.ID]; ok && p.Problem == "" {
			from := filepath.Join(dir, sub)
			if commit != "" {
				from = sourceKey(src.base)
			}
			if recordSource(&old) == from {
				p.Installed = true
			} else {
				p.Problem = fmt.Sprintf("An exam with this ID is already installed from %s.", recordSource(&old))
			}
		}
		found.Packs = append(found.Packs, p)
	}
	if len(found.Packs) == 0 {
		return fmt.Errorf("every exam in this source is marked as unlisted. To add one anyway, give its folder as the subpath: %s", strings.Join(unlisted, ", "))
	}
	return found
}

// findPacks returns the folders below root that hold an exam, relative to root. It does not follow links.
func findPacks(root string) (subpaths []string, incomplete bool) {
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}
	folders := 0
	_ = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			if entry != nil && entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if !entry.IsDir() || path == root {
			return nil
		}
		if strings.HasPrefix(entry.Name(), ".") || entry.Name() == "node_modules" {
			return filepath.SkipDir
		}
		if folders++; folders > maxSearchFolders || len(subpaths) >= maxFoundPacks {
			incomplete = true
			return filepath.SkipAll
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return filepath.SkipDir
		}
		if info, err := os.Lstat(filepath.Join(path, pack.ManifestFileName)); err == nil && info.Mode().IsRegular() {
			subpaths = append(subpaths, rel)
			return filepath.SkipDir
		}
		if strings.Count(rel, string(filepath.Separator))+1 >= maxSearchDepth {
			return filepath.SkipDir
		}
		return nil
	})
	return subpaths, incomplete
}

// describePack also returns whether the exam asks to be left out of lists.
func (m *Manager) describePack(dir string) (found FoundPack, unlisted bool) {
	// Read the name even if the rest of the file is wrong, so the user can tell which exam it is.
	var head struct {
		Metadata struct {
			ID       string `yaml:"id"`
			Title    string `yaml:"title"`
			Version  string `yaml:"version"`
			Unlisted bool   `yaml:"unlisted"`
		} `yaml:"metadata"`
	}
	if raw, err := os.ReadFile(filepath.Join(dir, pack.ManifestFileName)); err == nil && yaml.Unmarshal(raw, &head) == nil {
		found.ID, found.Title, found.Version = head.Metadata.ID, head.Metadata.Title, head.Metadata.Version
	}
	if head.Metadata.Unlisted {
		return found, true
	}
	if _, err := m.checkPack(dir); err != nil {
		var tooOld *IncompatibleVersionError
		var invalid *ValidationError
		switch {
		case errors.As(err, &tooOld):
			found.Problem = fmt.Sprintf("It needs Urumi %s or newer.", tooOld.Required)
		case errors.As(err, &invalid) && len(invalid.Issues) > 0:
			found.Problem = fmt.Sprintf("It isn't a valid exam. %s: %s", invalid.Issues[0].Path, invalid.Issues[0].Message)
		default:
			found.Problem = err.Error()
		}
	}
	return found, false
}

// AddedPack is the result for one of the exams given to AddSeveral.
type AddedPack struct {
	Subpath string
	Record  *store.InstalledPackRecord
	Err     error
}

// AddSeveral installs the exams in some subfolders of one source. If one fails, the others are still
// installed. For a Git source, commit is the one that the user chose from: those files are installed, and
// later updates still follow the source's branch or tag.
func (m *Manager) AddSeveral(ctx context.Context, rawSource, commit string, subpaths []string) ([]AddedPack, error) {
	if len(subpaths) == 0 {
		return nil, errors.New("choose at least one exam")
	}
	src, err := m.resolveSource(ctx, AddOptions{Source: rawSource})
	if err != nil {
		return nil, err
	}
	local := isDir(src.base)
	var root, parent, head string
	if local {
		if root, err = filepath.Abs(src.base); err != nil {
			return nil, err
		}
	} else {
		if commit != "" && !commitFormat.MatchString(commit) {
			return nil, fmt.Errorf("commit %q is not a full commit ID", commit)
		}
		parent, root, head, err = m.fetch(ctx, src.base, src.ref)
		if err != nil {
			return nil, err
		}
		defer func() { _ = os.RemoveAll(parent) }()
		if commit != "" && head != commit {
			// The branch moved after the user saw the list.
			_ = os.RemoveAll(parent)
			if parent, root, head, err = m.fetch(ctx, src.base, commit); err != nil {
				return nil, err
			}
		}
	}

	results := make([]AddedPack, 0, len(subpaths))
	for i, sub := range subpaths {
		result := AddedPack{Subpath: sub}
		one, dir := src, root
		one.subpath = filepath.FromSlash(sub)
		if !local {
			// Each exam keeps its own copy of the repository, so it can be updated or removed alone.
			dir = filepath.Join(parent, fmt.Sprintf("copy-%d", i))
			_, result.Err = git(ctx, "", "file", "clone", "--quiet", "--", root, dir)
		}
		if result.Err == nil {
			result.Record, _, result.Err = m.addFrom(ctx, one, dir, head, false)
		}
		results = append(results, result)
	}
	return results, nil
}
