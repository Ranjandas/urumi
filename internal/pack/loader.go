package pack

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/Ranjandas/urumi/pkg/schema"
	"github.com/santhosh-tekuri/jsonschema/v6"
	"gopkg.in/yaml.v3"
)

// ManifestFileName is the name of every manifest: a scenario, a pack or a collection. Its kind says which.
const ManifestFileName = "urumi.yaml"

// Load reads and parses the scenario in packDir without running full semantic validation. It fails for a folder with
// only the old exam.yaml, and for a manifest that isn't a urumi.dev/v1beta1 Scenario.
func Load(packDir string) (*schema.Scenario, error) {
	absDir, err := filepath.Abs(packDir)
	if err != nil {
		return nil, fmt.Errorf("resolve pack path: %w", err)
	}
	manifestPath := filepath.Join(absDir, ManifestFileName)
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) && isRegularFile(filepath.Join(absDir, LegacyManifestFileName)) {
			return nil, &LegacyManifestError{Dir: absDir}
		}
		return nil, fmt.Errorf("read %s: %w", manifestPath, err)
	}

	var p schema.Scenario
	if err := yaml.Unmarshal(raw, &p); err != nil {
		return nil, fmt.Errorf("parse %s: %w", manifestPath, err)
	}
	if p.APIVersion != APIVersion || p.Kind != KindScenario {
		return nil, &KindError{APIVersion: p.APIVersion, Kind: p.Kind, Want: KindScenario}
	}
	return &p, nil
}

func validateJSONSchema(rawYAML []byte) []Issue {
	return validateAgainst(rawYAML, schema.ScenarioV1beta1SchemaJSON, "scenario.v1beta1.schema.json")
}

// validateAgainst checks a manifest against one of the embedded JSON Schemas.
func validateAgainst(rawYAML, schemaJSON []byte, schemaName string) []Issue {
	var generic any
	if err := yaml.Unmarshal(rawYAML, &generic); err != nil {
		return []Issue{{Path: ManifestFileName, Message: fmt.Sprintf("invalid YAML syntax: %v", err)}}
	}

	jsonBytes, err := json.Marshal(generic)
	if err != nil {
		return []Issue{{Path: ManifestFileName, Message: fmt.Sprintf("convert YAML to JSON: %v", err)}}
	}

	instance, err := jsonschema.UnmarshalJSON(bytes.NewReader(jsonBytes))
	if err != nil {
		return []Issue{{Path: ManifestFileName, Message: fmt.Sprintf("decode JSON instance: %v", err)}}
	}

	schemaDoc, err := jsonschema.UnmarshalJSON(bytes.NewReader(schemaJSON))
	if err != nil {
		return []Issue{{Path: ManifestFileName, Message: fmt.Sprintf("internal schema error: %v", err)}}
	}

	compiler := jsonschema.NewCompiler()
	if err := compiler.AddResource(schemaName, schemaDoc); err != nil {
		return []Issue{{Path: ManifestFileName, Message: fmt.Sprintf("compile resource error: %v", err)}}
	}
	compiled, err := compiler.Compile(schemaName)
	if err != nil {
		return []Issue{{Path: ManifestFileName, Message: fmt.Sprintf("compile schema error: %v", err)}}
	}

	if err := compiled.Validate(instance); err != nil {
		if ve, ok := err.(*jsonschema.ValidationError); ok {
			return flattenValidationError(ve)
		}
		return []Issue{{Path: ManifestFileName, Message: err.Error()}}
	}
	return nil
}

func flattenValidationError(ve *jsonschema.ValidationError) []Issue {
	var issues []Issue
	var walk func(e *jsonschema.ValidationError)
	walk = func(e *jsonschema.ValidationError) {
		if len(e.Causes) == 0 {
			loc := "/"
			if len(e.InstanceLocation) > 0 {
				loc = "/" + joinLocation(e.InstanceLocation)
			}
			issues = append(issues, Issue{
				Path:    loc,
				Message: e.Error(),
			})
			return
		}
		for _, c := range e.Causes {
			walk(c)
		}
	}
	walk(ve)
	if len(issues) == 0 {
		issues = append(issues, Issue{Path: ManifestFileName, Message: ve.Error()})
	}
	return issues
}

func joinLocation(parts []string) string {
	out := ""
	for i, p := range parts {
		if i > 0 {
			out += "/"
		}
		out += p
	}
	return out
}
