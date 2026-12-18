package pack

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// APIVersion is the manifest format this Urumi reads. It becomes urumi.dev/v1 at 1.0.
const APIVersion = "urumi.dev/v1beta1"

// The kinds of urumi.yaml manifest.
const (
	// KindScenario is one timed run in a lab, with its questions and lab tasks.
	KindScenario = "Scenario"
	// KindPack groups the scenarios and collections in the folders below it. It is what people install.
	KindPack = "Pack"
	// KindCollection lists scenarios of the same pack in an order, with optional unlocks.
	KindCollection = "Collection"
)

// LegacyManifestFileName is the manifest name before urumi.dev/v1beta1. Urumi no longer reads it, but says how to
// move on from it.
const LegacyManifestFileName = "exam.yaml"

// legacyKind is the kind a scenario had before urumi.dev/v1beta1.
const legacyKind = "ExamPack"

// Search limits for FindScenarios.
const (
	MaxSearchDepth   = 3
	maxSearchFolders = 5000
	maxFound         = 200
)

// LegacyManifestError says a folder still has the old exam.yaml, and how to move to urumi.yaml.
type LegacyManifestError struct {
	Dir string
}

func (e *LegacyManifestError) Error() string {
	return fmt.Sprintf("%s is in the old format. Rename it to %s, and set apiVersion: %s and kind: %s",
		LegacyManifestFileName, ManifestFileName, APIVersion, KindScenario)
}

// KindError says a manifest is not the kind that was expected, or not a kind Urumi knows.
type KindError struct {
	APIVersion string
	Kind       string
	Want       string
}

func (e *KindError) Error() string {
	switch {
	case e.Kind == legacyKind || e.APIVersion == "urumi.dev/v1":
		return fmt.Sprintf("%s is in the old format (%s, kind: %s). Set apiVersion: %s and kind: %s",
			ManifestFileName, e.APIVersion, e.Kind, APIVersion, KindScenario)
	case e.APIVersion != APIVersion:
		return fmt.Sprintf("%s has apiVersion %q. This version of Urumi reads %s", ManifestFileName, e.APIVersion, APIVersion)
	case e.Kind == "":
		return fmt.Sprintf("%s has no kind. Set kind: %s", ManifestFileName, e.want())
	case e.Kind != e.want() && (e.Kind == KindScenario || e.Kind == KindPack || e.Kind == KindCollection):
		return fmt.Sprintf("%s is a %s, not a %s", ManifestFileName, e.Kind, strings.ToLower(e.want()))
	default:
		return fmt.Sprintf("%s has kind %q, which Urumi doesn't know. Use %s, %s or %s",
			ManifestFileName, e.Kind, KindScenario, KindPack, KindCollection)
	}
}

// want is the kind that was expected; a scenario when nothing was said.
func (e *KindError) want() string {
	if e.Want == "" {
		return KindScenario
	}
	return e.Want
}

// Header is the part of a manifest that every kind has.
type Header struct {
	APIVersion string `yaml:"apiVersion"`
	Kind       string `yaml:"kind"`
	Metadata   struct {
		ID       string `yaml:"id"`
		Title    string `yaml:"title"`
		Version  string `yaml:"version"`
		Unlisted bool   `yaml:"unlisted"`
	} `yaml:"metadata"`
}

// ErrNoManifest says a folder has neither urumi.yaml nor the old exam.yaml.
var ErrNoManifest = errors.New("no " + ManifestFileName)

// ReadHeader reads the apiVersion, kind and metadata of dir's urumi.yaml. It returns a LegacyManifestError for a
// folder with only exam.yaml, ErrNoManifest (wrapped) for a folder with neither, and a KindError for an apiVersion
// or kind it doesn't know.
func ReadHeader(dir string) (Header, error) {
	var h Header
	raw, err := os.ReadFile(filepath.Join(dir, ManifestFileName))
	if errors.Is(err, fs.ErrNotExist) {
		if isRegularFile(filepath.Join(dir, LegacyManifestFileName)) {
			return h, &LegacyManifestError{Dir: dir}
		}
		return h, fmt.Errorf("%w in %s: %w", ErrNoManifest, dir, err)
	}
	if err != nil {
		return h, err
	}
	if err := yaml.Unmarshal(raw, &h); err != nil {
		return h, fmt.Errorf("parse %s: %w", ManifestFileName, err)
	}
	if h.APIVersion != APIVersion || !knownKind(h.Kind) {
		return h, &KindError{APIVersion: h.APIVersion, Kind: h.Kind}
	}
	return h, nil
}

func knownKind(kind string) bool {
	return kind == KindScenario || kind == KindPack || kind == KindCollection
}

// SearchProblem is a folder below the search root that looks like it was meant to hold a scenario but can't be
// read as one, such as a folder with the old exam.yaml or a manifest of an unknown kind.
type SearchProblem struct {
	// Subpath is the folder, relative to the search root.
	Subpath string
	Err     error
}

// SearchResult is what FindScenarios found.
type SearchResult struct {
	// Scenarios are the folders that hold a scenario, relative to the root.
	Scenarios []string
	// Packs are the folders below the root whose urumi.yaml is a Pack. Their folders are searched too.
	Packs []string
	// Collections are the folders whose urumi.yaml is a Collection.
	Collections []string
	Problems    []SearchProblem
	// Incomplete says that the search stopped at a limit.
	Incomplete bool
}

// FindScenarios returns the scenarios in root and in the folders below it, up to MaxSearchDepth levels down. A
// folder whose urumi.yaml is a Scenario is not searched further. A Pack's folders are searched. A Collection's
// folder is listed, and not searched further. It does not follow links, and skips hidden folders and node_modules.
func FindScenarios(root string) SearchResult {
	var res SearchResult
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
		if !entry.IsDir() {
			return nil
		}
		if path != root && (strings.HasPrefix(entry.Name(), ".") || entry.Name() == "node_modules") {
			return filepath.SkipDir
		}
		if folders++; folders > maxSearchFolders || len(res.Scenarios)+len(res.Problems) >= maxFound {
			res.Incomplete = true
			return filepath.SkipAll
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return filepath.SkipDir
		}
		switch {
		case isRegularFile(filepath.Join(path, ManifestFileName)):
			h, err := ReadHeader(path)
			switch {
			case err != nil:
				res.Problems = append(res.Problems, SearchProblem{Subpath: rel, Err: err})
				return filepath.SkipDir
			case h.Kind == KindScenario:
				res.Scenarios = append(res.Scenarios, rel)
				return filepath.SkipDir
			case h.Kind == KindCollection:
				res.Collections = append(res.Collections, rel)
				return filepath.SkipDir
			}
			// A Pack: search its folders.
			if rel != "." {
				res.Packs = append(res.Packs, rel)
			}
		case isRegularFile(filepath.Join(path, LegacyManifestFileName)):
			res.Problems = append(res.Problems, SearchProblem{Subpath: rel, Err: &LegacyManifestError{Dir: path}})
			return filepath.SkipDir
		}
		if rel != "." && strings.Count(rel, string(filepath.Separator))+1 >= MaxSearchDepth {
			return filepath.SkipDir
		}
		return nil
	})
	return res
}

func isRegularFile(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode().IsRegular()
}
