package pack

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

const validCollection = `apiVersion: urumi.dev/v1beta1
kind: Collection
metadata:
  id: path
  title: The Path
  version: 0.1.0
  difficulty: foundational
progression:
  unlock: sequential
  requirePass: true
  countModes: [strict]
scenarios:
  - id: one
  - id: two
`

func TestACollectionIsValidatedWithItsPack(t *testing.T) {
	root := packFixture(t)
	writeManifest(t, filepath.Join(root, "collections", "path"), ManifestFileName, validCollection)

	rep, err := ValidatePack(root)
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Valid {
		t.Fatalf("issues = %+v", rep.Issues)
	}
	found := FindScenarios(root)
	if len(rep.Collections) != 1 || rep.Collections[0].Path != "collections/path" || rep.Collections[0].ID != "path" || rep.Collections[0].Steps != 2 || !rep.Collections[0].Valid {
		t.Errorf("collections in the report = %+v", rep.Collections)
	}
	if len(found.Collections) != 1 || filepath.ToSlash(found.Collections[0]) != "collections/path" {
		t.Errorf("collections = %v", found.Collections)
	}
	c, err := LoadCollection(filepath.Join(root, "collections", "path"))
	if err != nil {
		t.Fatal(err)
	}
	if c.Metadata.Title != "The Path" || len(c.Scenarios) != 2 || !c.Progression.RequirePass || c.Progression.CountModes[0] != "strict" {
		t.Errorf("LoadCollection = %+v", c)
	}
	var kindErr *KindError
	if _, err := LoadCollection(root); !errors.As(err, &kindErr) {
		t.Errorf("LoadCollection(pack) = %v, want a KindError", err)
	}

	// A collection folder alone says to validate its pack.
	rep, _ = ValidatePath(filepath.Join(root, "collections", "path"))
	if rep.Valid || rep.Kind != KindCollection || !strings.Contains(rep.Issues[0].Message, "validated with its pack") {
		t.Errorf("a bare collection: %+v", rep)
	}
}

func TestCollectionProblems(t *testing.T) {
	steps := func(body string) string {
		return strings.Replace(validCollection, "scenarios:\n  - id: one\n  - id: two\n", "scenarios:\n"+body, 1)
	}
	cases := []struct {
		name     string
		manifest string
		path     string
		want     string
	}{
		{"no steps", steps(""), "scenarios", ""},
		{"a step listed twice", steps("  - id: one\n  - id: two\n  - id: one\n"), "scenarios[2].id", "already step 1"},
		{"a scenario from elsewhere", steps("  - id: one\n  - id: three\n"), "scenarios[1].id", `no scenario with the ID "three"`},
		{"a step that requires itself", steps("  - id: one\n    requires: [one]\n  - id: two\n"), "scenarios[0].requires[0]", "can't require itself"},
		{"a requirement outside the collection", steps("  - id: one\n    requires: [nope]\n"), "scenarios[0].requires[0]", `"nope" isn't a step`},
		{"steps that require each other", steps("  - id: one\n    requires: [two]\n  - id: two\n"), "scenarios", "one → two → one"},
		{"an unknown unlock", strings.Replace(validCollection, "unlock: sequential", "unlock: random", 1), "progression/unlock", ""},
		{"an unknown mode", strings.Replace(validCollection, "countModes: [strict]", "countModes: [exam]", 1), "progression/countModes", ""},
		{"no modes", strings.Replace(validCollection, "countModes: [strict]", "countModes: []", 1), "progression/countModes", ""},
		{"an unknown difficulty", strings.Replace(validCollection, "difficulty: foundational", "difficulty: easy", 1), "metadata/difficulty", ""},
		{"an unknown field", validCollection + "unlocks: all\n", "", "unlocks"},
		{"a bad ID", strings.Replace(validCollection, "id: path", "id: The_Path", 1), "metadata/id", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root := packFixture(t)
			writeManifest(t, filepath.Join(root, "path"), ManifestFileName, c.manifest)
			rep, err := ValidatePack(root)
			if err != nil {
				t.Fatal(err)
			}
			if rep.Valid {
				t.Fatal("the pack is valid, want an issue")
			}
			for _, is := range rep.Issues {
				if strings.HasPrefix(is.Path, "path/"+c.path) && strings.Contains(is.Path+" "+is.Message, c.want) {
					return
				}
			}
			t.Errorf("issues = %+v, want [path/%s…] %q", rep.Issues, c.path, c.want)
		})
	}
}

func TestCollectionIDsAreUniqueInAPack(t *testing.T) {
	root := packFixture(t)
	writeManifest(t, filepath.Join(root, "a"), ManifestFileName, validCollection)
	writeManifest(t, filepath.Join(root, "b"), ManifestFileName, validCollection)
	rep, _ := ValidatePack(root)
	if rep.Valid || len(rep.Issues) != 1 || rep.Issues[0].Path != "b/metadata.id" || !strings.Contains(rep.Issues[0].Message, "also used by a") {
		t.Errorf("issues = %+v", rep.Issues)
	}
}

func TestRequiresCanSkipTheSequentialRule(t *testing.T) {
	root := packFixture(t)
	// two is open from the start and one waits for it, which is fine: the order is only a default.
	manifest := strings.Replace(validCollection, "  - id: one\n  - id: two\n", "  - id: one\n    requires: [two]\n  - id: two\n    requires: []\n", 1)
	writeManifest(t, filepath.Join(root, "path"), ManifestFileName, manifest)
	if rep, _ := ValidatePack(root); !rep.Valid {
		t.Errorf("issues = %+v", rep.Issues)
	}
}
