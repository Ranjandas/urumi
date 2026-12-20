package pack

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const validPackManifest = `apiVersion: urumi.dev/v1beta1
kind: Pack
metadata:
  id: demo-pack
  title: Demo Pack
  version: 0.1.0
  minAppVersion: 0.2.0
  authors: [{ name: "Someone" }]
  license: Apache-2.0
  summary: "Two scenarios."
  homepage: "https://example.org/demo-pack"
`

// writeScenarioAt writes a valid scenario, with the given ID, into dir.
func writeScenarioAt(t *testing.T, dir, id string) {
	t.Helper()
	files := map[string]string{
		ManifestFileName:  strings.Replace(validManifest, "id: demo-scenario", "id: "+id, 1),
		"INFRA.md":        "Bucket: `${{ .outputs.bucket_name }}`\n",
		"hooks/post.sh":   "#!/bin/sh\necho ok\n",
		"questions/q1.md": "Manage `${{ .outputs.bucket_name }}`\n",
		"questions/q2.md": "Pick one.\n",
	}
	for rel, content := range files {
		full := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// packFixture is a valid pack with the scenarios one (in scenarios/one) and two (in two).
func packFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	writeManifest(t, root, ManifestFileName, validPackManifest)
	writeScenarioAt(t, filepath.Join(root, "scenarios", "one"), "one")
	writeScenarioAt(t, filepath.Join(root, "two"), "two")
	return root
}

func TestLoadPack(t *testing.T) {
	root := packFixture(t)
	p, err := LoadPack(root)
	if err != nil {
		t.Fatal(err)
	}
	if p.Metadata.ID != "demo-pack" || p.Metadata.Homepage != "https://example.org/demo-pack" || p.Metadata.MinAppVersion != "0.2.0" {
		t.Errorf("LoadPack = %+v", p.Metadata)
	}
	var kindErr *KindError
	if _, err := LoadPack(filepath.Join(root, "two")); !errors.As(err, &kindErr) || !strings.Contains(err.Error(), "is a Scenario, not a pack") {
		t.Errorf("LoadPack(scenario) = %v, want a KindError that says it is a scenario", err)
	}
	if _, err := Load(root); !errors.As(err, &kindErr) || !strings.Contains(err.Error(), "is a Pack, not a scenario") {
		t.Errorf("Load(pack) = %v, want a KindError that says it is a pack", err)
	}
	if !IsPack(root) || IsPack(filepath.Join(root, "two")) || IsPack(t.TempDir()) {
		t.Error("IsPack is wrong")
	}
}

func TestValidatePackChecksEveryScenario(t *testing.T) {
	root := packFixture(t)
	rep, err := ValidatePack(root)
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Valid || rep.Kind != KindPack || rep.PackID != "demo-pack" || rep.Version != "0.1.0" {
		t.Fatalf("ValidatePack = %+v", rep)
	}
	if len(rep.Scenarios) != 2 || rep.Scenarios[0].Path != "scenarios/one" || rep.Scenarios[0].ID != "one" || !rep.Scenarios[0].Valid ||
		rep.Scenarios[1].Path != "two" || rep.Scenarios[1].ID != "two" {
		t.Errorf("scenarios = %+v", rep.Scenarios)
	}

	// A broken scenario fails the pack, and its issues name its folder.
	if err := os.Remove(filepath.Join(root, "two", "questions", "q2.md")); err != nil {
		t.Fatal(err)
	}
	rep, _ = ValidatePack(root)
	if rep.Valid || rep.Scenarios[1].Valid || !rep.Scenarios[0].Valid {
		t.Fatalf("a broken scenario: %+v", rep)
	}
	for _, is := range rep.Issues {
		if !strings.HasPrefix(is.Path, "two/") {
			t.Errorf("issue %+v doesn't name the scenario's folder", is)
		}
	}
}

// A warning that many scenarios share, as when they all use the same lab, shows once with where else it is.
func TestValidatePackGroupsSharedWarnings(t *testing.T) {
	root := packFixture(t) // scenarios/one and two
	for _, id := range []string{"three", "four", "five", "six"} {
		writeScenarioAt(t, filepath.Join(root, id), id)
	}
	// six has a warning of its own.
	own := filepath.Join(root, "six", ManifestFileName)
	raw, err := os.ReadFile(own)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(own, []byte(strings.Replace(string(raw), "minAppVersion: 0.0.9", "minAppVersion: 0.0.8", 1)), 0o600); err != nil {
		t.Fatal(err)
	}

	rep, err := ValidatePack(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Warnings) != 2 {
		t.Fatalf("want the shared warning once and six's own, got %+v", rep.Warnings)
	}
	for _, w := range rep.Warnings {
		switch {
		case strings.Contains(w.Message, "current: 0.0.8"):
			if w.Path != "six/metadata.minAppVersion" || strings.Contains(w.Message, "also in") {
				t.Errorf("six's own warning = %+v", w)
			}
		default:
			// Scenarios are found in folder order: five, four, scenarios/one, three, two.
			if w.Path != "five/metadata.minAppVersion" || !strings.HasSuffix(w.Message, "(also in four, scenarios/one, three and 1 more)") {
				t.Errorf("shared warning = %+v", w)
			}
		}
	}
}

func TestValidatePackProblems(t *testing.T) {
	cases := map[string]struct {
		setup func(t *testing.T, root string)
		path  string
		want  string
	}{
		"duplicate scenario IDs": {
			setup: func(t *testing.T, root string) { writeScenarioAt(t, filepath.Join(root, "again"), "two") },
			path:  "two/metadata.id", want: `the scenario ID "two" is also used by again`,
		},
		"a pack inside the pack": {
			setup: func(t *testing.T, root string) {
				writeManifest(t, filepath.Join(root, "inner"), ManifestFileName, strings.Replace(validPackManifest, "demo-pack", "inner", 1))
			},
			path: "inner/urumi.yaml", want: "a pack can't hold another pack",
		},
		"an old scenario": {
			setup: func(t *testing.T, root string) {
				writeManifest(t, filepath.Join(root, "old"), LegacyManifestFileName, "apiVersion: urumi.dev/v1\nkind: ExamPack\n")
			},
			path: "old", want: "Rename it to urumi.yaml",
		},
		"an unknown kind": {
			setup: func(t *testing.T, root string) {
				writeManifest(t, filepath.Join(root, "odd"), ManifestFileName, header("Lesson", "odd"))
			},
			path: "odd", want: `kind "Lesson"`,
		},
		"a bad minAppVersion": {
			setup: func(t *testing.T, root string) {
				writeManifest(t, root, ManifestFileName, strings.Replace(validPackManifest, "minAppVersion: 0.2.0", "minAppVersion: soon", 1))
			},
			path: "metadata.minAppVersion", want: "invalid semver",
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			root := packFixture(t)
			c.setup(t, root)
			rep, err := ValidatePack(root)
			if err != nil {
				t.Fatal(err)
			}
			if rep.Valid {
				t.Fatal("the pack is valid, want an issue")
			}
			for _, is := range rep.Issues {
				if is.Path == c.path && strings.Contains(is.Message, c.want) {
					return
				}
			}
			t.Errorf("issues = %+v, want [%s] %q", rep.Issues, c.path, c.want)
		})
	}
}

func TestValidatePackManifest(t *testing.T) {
	cases := map[string]struct {
		manifest string
		want     string
	}{
		"no title":         {strings.Replace(validPackManifest, "  title: Demo Pack\n", "", 1), "title"},
		"bad ID":           {strings.Replace(validPackManifest, "id: demo-pack", "id: Demo_Pack", 1), "id"},
		"homepage not web": {strings.Replace(validPackManifest, "https://example.org/demo-pack", "ftp://example.org", 1), "homepage"},
		"unknown field":    {validPackManifest + "scenarios: [one]\n", "scenarios"},
		"old apiVersion":   {strings.Replace(validPackManifest, "urumi.dev/v1beta1", "urumi.dev/v1", 1), "old format"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			writeManifest(t, root, ManifestFileName, c.manifest)
			writeScenarioAt(t, filepath.Join(root, "one"), "one")
			rep, err := ValidatePack(root)
			if err != nil {
				t.Fatal(err)
			}
			if rep.Valid || len(rep.Issues) == 0 || !strings.Contains(rep.Issues[0].Path+" "+rep.Issues[0].Message, c.want) {
				t.Errorf("issues = %+v, want one about %q", rep.Issues, c.want)
			}
		})
	}

	root := t.TempDir()
	writeManifest(t, root, ManifestFileName, validPackManifest)
	rep, _ := ValidatePack(root)
	if rep.Valid || !strings.Contains(rep.Issues[0].Message, "has no scenarios") {
		t.Errorf("an empty pack: %+v", rep.Issues)
	}
}

func TestValidatePathFollowsTheKind(t *testing.T) {
	root := packFixture(t)
	if rep, _ := ValidatePath(root); rep.Kind != KindPack || !rep.Valid || len(rep.Scenarios) != 2 {
		t.Errorf("a pack: %+v", rep)
	}
	if rep, _ := ValidatePath(filepath.Join(root, "two")); rep.Kind != KindScenario || !rep.Valid || rep.PackID != "two" {
		t.Errorf("a scenario: %+v", rep)
	}
	coll := filepath.Join(root, "paths")
	writeManifest(t, coll, ManifestFileName, header(KindCollection, "paths"))
	if rep, _ := ValidatePath(coll); rep.Valid || rep.Kind != KindCollection || !strings.Contains(rep.Issues[0].Message, "validated with its pack") {
		t.Errorf("a collection: %+v", rep)
	}
	old := t.TempDir()
	writeManifest(t, old, LegacyManifestFileName, "apiVersion: urumi.dev/v1\nkind: ExamPack\n")
	if rep, _ := ValidatePath(old); rep.Valid || !strings.Contains(rep.Issues[0].Message, "Rename it to urumi.yaml") {
		t.Errorf("an old folder: %+v", rep)
	}
	if rep, _ := ValidatePath(t.TempDir()); rep.Valid {
		t.Errorf("an empty folder is valid: %+v", rep)
	}
}

func TestImplicitPackID(t *testing.T) {
	for in, want := range map[string]string{
		"urumi-packs":                 "urumi-packs",
		"My Labs":                     "my-labs",
		"/home/me/Ops_Bootcamp/":      "ops-bootcamp",
		"https://x.org/a/Labs.git":    "labs",
		"--weird--name--":             "weird-name",
		"ünïcode labs 2026":           "n-code-labs-2026",
		"___":                         "pack",
		"":                            "pack",
		`C:\Users\me\Team Challenges`: "team-challenges",
	} {
		if got := ImplicitPackID(in); got != want {
			t.Errorf("ImplicitPackID(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestFindScenariosListsInnerPacks(t *testing.T) {
	root := packFixture(t)
	writeManifest(t, filepath.Join(root, "inner"), ManifestFileName, strings.Replace(validPackManifest, "demo-pack", "inner", 1))
	writeScenarioAt(t, filepath.Join(root, "inner", "three"), "three")
	res := FindScenarios(root)
	if len(res.Packs) != 1 || res.Packs[0] != "inner" {
		t.Errorf("Packs = %v, want [inner]", res.Packs)
	}
	if len(res.Scenarios) != 3 {
		t.Errorf("Scenarios = %v, want three", res.Scenarios)
	}
}
