package pack

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Ranjandas/urumi/pkg/schema"
	"gopkg.in/yaml.v3"
)

// LoadCollection reads the Collection manifest in dir.
func LoadCollection(dir string) (*schema.Collection, error) {
	manifestPath := filepath.Join(dir, ManifestFileName)
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", manifestPath, err)
	}
	var c schema.Collection
	if err := yaml.Unmarshal(raw, &c); err != nil {
		return nil, fmt.Errorf("parse %s: %w", manifestPath, err)
	}
	if c.APIVersion != APIVersion || c.Kind != KindCollection {
		return nil, &KindError{APIVersion: c.APIVersion, Kind: c.Kind, Want: KindCollection}
	}
	return &c, nil
}

// validateCollection checks the collection in dir against the schema and against the scenario IDs of its pack. It
// returns the collection's ID and number of steps, if it could be read, and the issues with paths inside the
// collection's manifest.
func validateCollection(dir string, scenarioIDs map[string]bool) (string, int, []Issue) {
	raw, err := os.ReadFile(filepath.Join(dir, ManifestFileName))
	if err != nil {
		return "", 0, []Issue{{Path: ManifestFileName, Message: err.Error()}}
	}
	if issues := validateAgainst(raw, schema.CollectionV1beta1SchemaJSON, "collection.v1beta1.schema.json"); len(issues) > 0 {
		return "", 0, issues
	}
	c, err := LoadCollection(dir)
	if err != nil {
		return "", 0, []Issue{{Path: ManifestFileName, Message: err.Error()}}
	}
	var issues []Issue
	listed := map[string]int{}
	for i, step := range c.Scenarios {
		path := fmt.Sprintf("scenarios[%d].id", i)
		if first, dup := listed[step.ID]; dup {
			addIssue(&issues, path, fmt.Sprintf("the scenario %q is already step %d. List each scenario once", step.ID, first+1))
			continue
		}
		listed[step.ID] = i
		if !scenarioIDs[step.ID] {
			addIssue(&issues, path, fmt.Sprintf("this pack has no scenario with the ID %q. A collection can only list scenarios in its own pack", step.ID))
		}
	}
	for i, step := range c.Scenarios {
		if step.Requires == nil {
			continue
		}
		for j, req := range *step.Requires {
			path := fmt.Sprintf("scenarios[%d].requires[%d]", i, j)
			switch _, in := listed[req]; {
			case req == step.ID:
				addIssue(&issues, path, "a step can't require itself")
			case !in:
				addIssue(&issues, path, fmt.Sprintf("%q isn't a step of this collection. A step can only require steps of the same collection", req))
			}
		}
	}
	if len(issues) == 0 {
		if cycle := requiresCycle(c); len(cycle) > 0 {
			addIssue(&issues, "scenarios", fmt.Sprintf("these steps require each other, so none of them could ever open: %s", strings.Join(cycle, " → ")))
		}
	}
	return c.Metadata.ID, len(c.Scenarios), issues
}

// requiresCycle returns a loop of steps that wait for each other, following requires and the sequential rule, or
// nil.
func requiresCycle(c *schema.Collection) []string {
	needs := map[string][]string{}
	for i, step := range c.Scenarios {
		needs[step.ID] = StepRequires(c, i)
	}
	const (
		unseen = iota
		visiting
		done
	)
	state := map[string]int{}
	var stack []string
	var visit func(id string) []string
	visit = func(id string) []string {
		state[id] = visiting
		stack = append(stack, id)
		for _, next := range needs[id] {
			switch state[next] {
			case visiting:
				start := slices.Index(stack, next)
				return append(slices.Clone(stack[start:]), next)
			case unseen:
				if loop := visit(next); loop != nil {
					return loop
				}
			}
		}
		stack = stack[:len(stack)-1]
		state[id] = done
		return nil
	}
	for _, step := range c.Scenarios {
		if state[step.ID] == unseen {
			if loop := visit(step.ID); loop != nil {
				return loop
			}
		}
	}
	return nil
}

// StepRequires returns the steps that step i of c waits for: its requires if set, else the step before it when the
// collection unlocks in order.
func StepRequires(c *schema.Collection, i int) []string {
	step := c.Scenarios[i]
	if step.Requires != nil {
		return *step.Requires
	}
	if c.Progression.Unlock == schema.UnlockSequential && i > 0 {
		return []string{c.Scenarios[i-1].ID}
	}
	return nil
}
