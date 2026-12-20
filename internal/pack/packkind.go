package pack

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Ranjandas/urumi/pkg/schema"
	"github.com/Ranjandas/urumi/pkg/version"
	"gopkg.in/yaml.v3"
)

// LoadPack reads the Pack manifest in dir. It fails when dir's urumi.yaml is not a urumi.dev/v1beta1 Pack.
func LoadPack(dir string) (*schema.Pack, error) {
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("resolve pack path: %w", err)
	}
	manifestPath := filepath.Join(absDir, ManifestFileName)
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", manifestPath, err)
	}
	var p schema.Pack
	if err := yaml.Unmarshal(raw, &p); err != nil {
		return nil, fmt.Errorf("parse %s: %w", manifestPath, err)
	}
	if p.APIVersion != APIVersion || p.Kind != KindPack {
		return nil, &KindError{APIVersion: p.APIVersion, Kind: p.Kind, Want: KindPack}
	}
	return &p, nil
}

// ValidatePath validates what dir holds, following its kind: a Scenario on its own, or a Pack with every scenario
// in it. A Collection is validated with its pack, so a bare collection folder is an issue that says so.
func ValidatePath(dir string) (*ValidationReport, error) {
	h, err := ReadHeader(dir)
	if err == nil {
		switch h.Kind {
		case KindPack:
			return ValidatePack(dir)
		case KindCollection:
			absDir, _ := filepath.Abs(dir)
			return &ValidationReport{PackDir: absDir, Kind: KindCollection, Issues: []Issue{{
				Path:    ManifestFileName,
				Message: "this folder is a collection, which is validated with its pack. Validate the folder that holds the pack's urumi.yaml",
			}}}, nil
		}
	}
	// A scenario, an old or missing manifest, or a kind Urumi doesn't know: Validate says what is wrong.
	return Validate(dir)
}

// ValidatePack validates the Pack manifest in dir and every scenario in its folders, and checks that the scenario
// IDs are unique within the pack. Issues and warnings in a scenario are prefixed with its folder.
func ValidatePack(dir string) (*ValidationReport, error) {
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("resolve pack dir: %w", err)
	}
	report := &ValidationReport{PackDir: absDir, Kind: KindPack}
	raw, err := os.ReadFile(filepath.Join(absDir, ManifestFileName))
	if err != nil {
		report.Issues = append(report.Issues, Issue{Path: ManifestFileName, Message: fmt.Sprintf("unable to read %s: %v", ManifestFileName, err)})
		return report, nil
	}
	var head Header
	if yaml.Unmarshal(raw, &head) == nil && (head.APIVersion != APIVersion || head.Kind != KindPack) {
		report.Issues = append(report.Issues, Issue{Path: ManifestFileName, Message: (&KindError{APIVersion: head.APIVersion, Kind: head.Kind, Want: KindPack}).Error()})
		return report, nil
	}
	if issues := validateAgainst(raw, schema.PackV1beta1SchemaJSON, "pack.v1beta1.schema.json"); len(issues) > 0 {
		report.Issues = append(report.Issues, issues...)
		return report, nil
	}
	var p schema.Pack
	if err := yaml.Unmarshal(raw, &p); err != nil {
		report.Issues = append(report.Issues, Issue{Path: ManifestFileName, Message: fmt.Sprintf("failed to unmarshal YAML: %v", err)})
		return report, nil
	}
	report.PackID = p.Metadata.ID
	report.Version = p.Metadata.Version
	if p.Metadata.MinAppVersion != "" {
		if _, err := version.ParseSemVer(p.Metadata.MinAppVersion); err != nil {
			addIssue(&report.Issues, "metadata.minAppVersion", fmt.Sprintf("invalid semver %q: %v", p.Metadata.MinAppVersion, err))
		}
	}

	found := FindScenarios(absDir)
	for _, sub := range found.Packs {
		addIssue(&report.Issues, filepath.ToSlash(filepath.Join(sub, ManifestFileName)), "a pack can't hold another pack. Change this one's kind, or move it out")
	}
	for _, problem := range found.Problems {
		addIssue(&report.Issues, filepath.ToSlash(problem.Subpath), problem.Err.Error())
	}
	if found.Incomplete {
		addIssue(&report.Warnings, ".", "this pack is very large, so some of its scenarios may not have been checked")
	}
	if len(found.Scenarios) == 0 && len(found.Problems) == 0 {
		addIssue(&report.Issues, ".", fmt.Sprintf("this pack has no scenarios. Put each scenario in its own folder, up to %d levels down", MaxSearchDepth))
	}

	firstFolder := map[string]string{}
	var shared sharedWarnings
	for _, sub := range found.Scenarios {
		prefix := filepath.ToSlash(sub) + "/"
		sr, err := Validate(filepath.Join(absDir, sub))
		if err != nil {
			addIssue(&report.Issues, prefix+ManifestFileName, err.Error())
			report.Scenarios = append(report.Scenarios, ScenarioResult{Path: filepath.ToSlash(sub)})
			continue
		}
		for _, is := range sr.Issues {
			report.Issues = append(report.Issues, Issue{Path: inFolder(prefix, is.Path), Message: is.Message})
		}
		for _, w := range sr.Warnings {
			shared.add(filepath.ToSlash(sub), w)
		}
		report.Scenarios = append(report.Scenarios, ScenarioResult{Path: filepath.ToSlash(sub), ID: sr.PackID, Version: sr.Version, Valid: sr.Valid})
		if sr.PackID == "" {
			continue
		}
		if other, ok := firstFolder[sr.PackID]; ok {
			addIssue(&report.Issues, prefix+"metadata.id", fmt.Sprintf("the scenario ID %q is also used by %s. Scenario IDs must be unique within a pack", sr.PackID, other))
		} else {
			firstFolder[sr.PackID] = filepath.ToSlash(sub)
		}
	}
	report.Warnings = append(report.Warnings, shared.issues()...)
	scenarioIDs := make(map[string]bool, len(firstFolder))
	for id := range firstFolder {
		scenarioIDs[id] = true
	}
	firstCollection := map[string]string{}

	for _, sub := range found.Collections {
		prefix := filepath.ToSlash(sub) + "/"
		id, steps, issues := validateCollection(filepath.Join(absDir, sub), scenarioIDs)
		for _, is := range issues {
			report.Issues = append(report.Issues, Issue{Path: inFolder(prefix, is.Path), Message: is.Message})
		}
		report.Collections = append(report.Collections, CollectionResult{Path: filepath.ToSlash(sub), ID: id, Steps: steps, Valid: len(issues) == 0})
		if id == "" {
			continue
		}
		if other, ok := firstCollection[id]; ok {
			addIssue(&report.Issues, prefix+"metadata.id", fmt.Sprintf("the collection ID %q is also used by %s. Collection IDs must be unique within a pack", id, other))
		} else {
			firstCollection[id] = filepath.ToSlash(sub)
		}
	}
	report.Valid = len(report.Issues) == 0
	return report, nil
}

// IsPack reports whether dir's urumi.yaml is a Pack.
func IsPack(dir string) bool {
	h, err := ReadHeader(dir)
	return err == nil && h.Kind == KindPack
}

// ImplicitPackID is the ID of a pack that has no Pack manifest and several scenarios: its folder or repository name,
// in lower case, with every run of other characters turned into one hyphen. It is never empty.
func ImplicitPackID(name string) string {
	// Both separators, so that a Windows path names the same pack on every computer.
	name = strings.TrimRight(name, "/\\")
	if i := strings.LastIndexAny(name, "/\\"); i >= 0 {
		name = name[i+1:]
	}
	name = strings.TrimSuffix(strings.ToLower(name), ".git")
	var b strings.Builder
	hyphen := false
	for _, r := range name {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			hyphen = false
		} else if !hyphen && b.Len() > 0 {
			b.WriteByte('-')
			hyphen = true
		}
	}
	id := strings.TrimRight(b.String(), "-")
	if id == "" {
		return "pack"
	}
	return id
}

// inFolder puts an issue's path inside the folder prefix, which ends in a slash. Schema issues start with one of
// their own.
func inFolder(prefix, path string) string {
	return prefix + strings.TrimPrefix(path, "/")
}

// sharedWarnings groups the warnings of a pack's scenarios, so that one that many scenarios share, as
// happens when they all use the same lab, shows once with a count instead of once per scenario.
type sharedWarnings struct {
	order   []Issue
	folders map[Issue][]string
}

func (s *sharedWarnings) add(folder string, w Issue) {
	if s.folders == nil {
		s.folders = map[Issue][]string{}
	}
	if _, seen := s.folders[w]; !seen {
		s.order = append(s.order, w)
	}
	s.folders[w] = append(s.folders[w], folder)
}

// issues returns each warning once, in the order first seen, inside the first folder that has it.
func (s *sharedWarnings) issues() []Issue {
	out := make([]Issue, 0, len(s.order))
	for _, w := range s.order {
		folders := s.folders[w]
		msg := w.Message
		if others := folders[1:]; len(others) > 0 {
			msg += fmt.Sprintf(" (also in %s)", describeFolders(others))
		}
		out = append(out, Issue{Path: inFolder(folders[0]+"/", w.Path), Message: msg})
	}
	return out
}

// describeFolders names up to three folders, and counts the rest.
func describeFolders(folders []string) string {
	const named = 3
	if len(folders) <= named {
		return strings.Join(folders, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(folders[:named], ", "), len(folders)-named)
}
