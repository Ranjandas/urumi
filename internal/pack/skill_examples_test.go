package pack

import (
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/Ranjandas/urumi/pkg/schema"
	"gopkg.in/yaml.v3"
)

var yamlFence = regexp.MustCompile("(?s)```yaml\n(.*?)```")

// TestAuthoringSkillExamplesMatchSchema grafts every YAML example in the authoring skill onto the
// starter pack manifest and validates the result, so the skill can't document fields that
// `urumi pack validate` rejects.
func TestAuthoringSkillExamplesMatchSchema(t *testing.T) {
	skillRoot := filepath.Join("..", "..", "skills", "urumi-pack-author")
	starter, err := os.ReadFile(filepath.Join(skillRoot, "references", "starter-pack", ManifestFileName))
	if err != nil {
		t.Fatal(err)
	}

	shortAnswers := 0
	otherKinds := map[any]struct {
		schema []byte
		name   string
	}{
		KindPack:       {schema.PackV1beta1SchemaJSON, "pack.v1beta1.schema.json"},
		KindCollection: {schema.CollectionV1beta1SchemaJSON, "collection.v1beta1.schema.json"},
	}
	otherKindsSeen := map[string]bool{}
	err = filepath.WalkDir(skillRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil || filepath.Ext(path) != ".md" {
			return err
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for i, m := range yamlFence.FindAllSubmatch(raw, -1) {
			var example, manifest map[string]any
			if err := yaml.Unmarshal(m[1], &example); err != nil {
				t.Errorf("%s: YAML example %d: %v", path, i+1, err)
				continue
			}
			// A whole Pack or Collection manifest is checked against its own schema.
			if own, ok := otherKinds[example["kind"]]; ok {
				for _, issue := range validateAgainst(m[1], own.schema, own.name) {
					t.Errorf("%s: YAML example %d: %s: %s", path, i+1, issue.Path, issue.Message)
				}
				otherKindsSeen[example["kind"].(string)] = true
				continue
			}
			if err := yaml.Unmarshal(starter, &manifest); err != nil {
				return err
			}

			if _, isCheck := example["probe"]; isCheck {
				example["id"], example["weight"] = "example", 1
				manifest["questions"] = []any{map[string]any{
					"id": "q", "type": "lab", "domain": "config", "title": "Q", "weight": 100,
					"target": "workstation", "promptFile": "prompts/q01.md",
					"grading": map[string]any{"checks": []any{example}},
				}}
			} else {
				maps.Copy(manifest, example)
			}
			if questions, ok := example["questions"].([]any); ok {
				for _, q := range questions {
					if qm, ok := q.(map[string]any); ok && qm["type"] == "short_answer" {
						shortAnswers++
					}
				}
			}

			merged, err := yaml.Marshal(manifest)
			if err != nil {
				return err
			}
			for _, issue := range validateJSONSchema(merged) {
				t.Errorf("%s: YAML example %d: %s: %s", path, i+1, issue.Path, issue.Message)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if shortAnswers == 0 {
		t.Error("expected the skill to show a complete short_answer question")
	}
	if !otherKindsSeen[KindPack] || !otherKindsSeen[KindCollection] {
		t.Errorf("expected the skill to show a Pack and a Collection manifest, saw %v", otherKindsSeen)
	}
}
