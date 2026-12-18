package packmgr

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/Ranjandas/urumi/internal/pack"
	"github.com/Ranjandas/urumi/internal/store"
)

// FoundPack is a pack, or a scenario that is not in a pack, in a subfolder of a source.
type FoundPack struct {
	Subpath string `json:"subpath"`
	// Kind is Pack or Scenario.
	Kind string `json:"kind"`
	// Scenarios is how many scenarios a pack holds.
	Scenarios int    `json:"scenarios,omitempty"`
	ID        string `json:"id,omitempty"`
	Title     string `json:"title,omitempty"`
	Version   string `json:"version,omitempty"`
	// Installed says that this source's scenario is in the library already.
	Installed bool `json:"installed,omitempty"`
	// Problem says why the scenario can't be installed.
	Problem string `json:"problem,omitempty"`
}

// SeveralPacksError reports that a source holds packs or scenarios in its subfolders, and which ones.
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
		return "there is no pack or scenario at the top of this source, but there is one in a subfolder"
	}
	return fmt.Sprintf("there is no pack or scenario at the top of this source, but there are %d in its subfolders", len(e.Packs))
}

// checkForSeveral decides what Add installs from src. A folder that is a scenario or a pack is installed as it is. A
// folder with scenarios in its subfolders and no pack among them is installed as one pack, and checkForSeveral
// returns that pack's ID: the scenario's ID if there is one scenario, else the folder's or repository's name. For a
// folder with packs in its subfolders, it returns a SeveralPacksError that lists them, and the scenarios outside
// them.
func (m *Manager) checkForSeveral(ctx context.Context, src source, root, commit string) (implicitID string, err error) {
	dir, err := resolveSubpath(root, src.subpath)
	if err != nil {
		return "", err
	}
	head, err := pack.ReadHeader(dir)
	switch {
	case err == nil && (head.Kind == pack.KindScenario || head.Kind == pack.KindPack):
		return "", nil
	case err == nil && head.Kind == pack.KindCollection:
		return "", errors.New("this folder is a collection. Add the pack that holds it, or one of its scenarios")
	case errors.Is(err, pack.ErrNoManifest):
		if !isDir(dir) {
			return "", fmt.Errorf("there is no folder %q in this source", src.subpath)
		}
	default:
		return "", err
	}
	res := pack.FindScenarios(dir)
	if len(res.Scenarios) == 0 && len(res.Packs) == 0 && len(res.Problems) == 0 {
		return "", fmt.Errorf("there is no %s in this folder, or in its subfolders up to %d levels down", pack.ManifestFileName, pack.MaxSearchDepth)
	}
	if len(res.Packs) == 0 {
		if len(res.Scenarios) == 1 && len(res.Problems) == 0 {
			if found, _ := m.describePack(filepath.Join(dir, res.Scenarios[0])); found.ID != "" {
				return found.ID, nil
			}
		}
		name := src.base
		if src.subpath != "" {
			name = src.subpath
		}
		return pack.ImplicitPackID(name), nil
	}
	return "", m.listSeveral(ctx, src, dir, commit, res)
}

// listSeveral returns a SeveralPacksError that lists the packs in dir, and the scenarios outside them.
func (m *Manager) listSeveral(ctx context.Context, src source, dir, commit string, res pack.SearchResult) error {
	byID := map[string]store.InstalledPackRecord{}
	installed, err := m.store.ListInstalledPacks(ctx)
	if err != nil {
		return err
	}
	for _, rec := range installed {
		byID[rec.ID] = rec
	}
	found := &SeveralPacksError{Source: src.withRef(), Commit: commit, Incomplete: res.Incomplete}
	seen, seenKind := map[string]string{}, map[string]string{}
	var unlisted []string
	packs := outermost(res.Packs)
	var listed []string
	listed = append(listed, packs...)
	for _, sub := range res.Scenarios {
		if insideAny(sub, packs) == "" {
			listed = append(listed, sub)
		}
	}
	for _, sub := range listed {
		p, hide := m.describePack(filepath.Join(dir, sub))
		p.Subpath = filepath.ToSlash(filepath.Join(src.subpath, sub))
		if hide {
			unlisted = append(unlisted, p.Subpath)
			continue
		}
		if first, dup := seen[p.ID]; dup && p.ID != "" && p.Problem == "" {
			p.Problem = fmt.Sprintf("It has the same ID as the %s in %s.", kindWord(seenKind[p.ID]), first)
		} else if p.ID != "" {
			seen[p.ID] = p.Subpath
			seenKind[p.ID] = p.Kind
		}
		if old, ok := byID[p.ID]; ok && p.Problem == "" {
			from := filepath.Join(dir, sub)
			if commit != "" {
				from = sourceKey(src.base)
			}
			if recordSource(&old) == from {
				p.Installed = true
			} else {
				p.Problem = fmt.Sprintf("A pack with this ID is already installed from %s.", recordSource(&old))
			}
		}
		found.Packs = append(found.Packs, p)
	}
	for _, prob := range res.Problems {
		if insideAny(prob.Subpath, packs) != "" {
			continue // The pack is checked as a whole, and says what is wrong.
		}
		found.Packs = append(found.Packs, FoundPack{
			Subpath: filepath.ToSlash(filepath.Join(src.subpath, prob.Subpath)),
			Problem: sentence(prob.Err.Error()),
		})
	}
	if len(found.Packs) == 0 {
		return fmt.Errorf("every scenario in this source is marked as unlisted. To add one anyway, give its folder as the subpath: %s", strings.Join(unlisted, ", "))
	}
	return found
}

// sentence ends s with a full stop.
func sentence(s string) string {
	if s == "" || strings.HasSuffix(s, ".") {
		return s
	}
	return s + "."
}

// kindWord is a kind for a sentence.
func kindWord(kind string) string {
	if kind == pack.KindPack {
		return "pack"
	}
	return "scenario"
}

// outermost leaves out the packs that are inside another pack in the list.
func outermost(packs []string) []string {
	var out []string
	for _, p := range packs {
		if insideAny(p, packs) == "" {
			out = append(out, p)
		}
	}
	return out
}

// insideAny returns the folder in folders that holds sub, not counting sub itself, or "".
func insideAny(sub string, folders []string) string {
	for _, f := range folders {
		if rel, err := filepath.Rel(f, sub); err == nil && rel != "." && filepath.IsLocal(rel) {
			return f
		}
	}
	return ""
}

// describePack describes a pack or a scenario. It also returns whether a scenario asks to be left out of lists.
func (m *Manager) describePack(dir string) (found FoundPack, unlisted bool) {
	found.Kind = pack.KindScenario
	what := "scenario"
	if pack.IsPack(dir) {
		found.Kind, what = pack.KindPack, "pack"
		found.Scenarios = len(pack.FindScenarios(dir).Scenarios)
	}
	// Read the name even if the rest of the file is wrong, so the user can tell which scenario it is.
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
	if _, err := m.checkFolder(dir, ""); err != nil {
		var tooOld *IncompatibleVersionError
		var invalid *ValidationError
		switch {
		case errors.As(err, &tooOld):
			found.Problem = fmt.Sprintf("It needs Urumi %s or newer.", tooOld.Required)
		case errors.As(err, &invalid) && len(invalid.Issues) > 0:
			found.Problem = fmt.Sprintf("It isn't a valid %s. %s: %s", what, invalid.Issues[0].Path, invalid.Issues[0].Message)
		default:
			found.Problem = err.Error()
		}
	}
	return found, false
}

// AddedPack is the result for one of the scenarios given to AddSeveral.
type AddedPack struct {
	Subpath string
	Record  *store.InstalledPackRecord
	Err     error
}

// AddSeveral installs the scenarios in some subfolders of one source. If one fails, the others are still
// installed. For a Git source, commit is the one that the user chose from: those files are installed, and
// later updates still follow the source's branch or tag.
func (m *Manager) AddSeveral(ctx context.Context, rawSource, commit string, subpaths []string) ([]AddedPack, error) {
	if len(subpaths) == 0 {
		return nil, errors.New("choose at least one scenario")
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
			// Each scenario keeps its own copy of the repository, so it can be updated or removed alone.
			dir = filepath.Join(parent, fmt.Sprintf("copy-%d", i))
			_, result.Err = git(ctx, "", "file", "clone", "--quiet", "--", root, dir)
		}
		if result.Err == nil {
			result.Record, result.Err = m.addFrom(ctx, one, dir, head, "", false)
		}
		results = append(results, result)
	}
	return results, nil
}
