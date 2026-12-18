package schema

// Collection is scenarios of one pack in an order, with optional unlocks (urumi.dev/v1beta1, kind: Collection).
type Collection struct {
	APIVersion  string             `yaml:"apiVersion" json:"apiVersion"`
	Kind        string             `yaml:"kind" json:"kind"`
	Metadata    CollectionMetadata `yaml:"metadata" json:"metadata"`
	Progression Progression        `yaml:"progression,omitempty" json:"progression"`
	Scenarios   []CollectionStep   `yaml:"scenarios" json:"scenarios"`
}

// CollectionMetadata names and describes a collection.
type CollectionMetadata struct {
	ID         string   `yaml:"id" json:"id"`
	Title      string   `yaml:"title" json:"title"`
	Version    string   `yaml:"version" json:"version"`
	Difficulty string   `yaml:"difficulty,omitempty" json:"difficulty,omitempty"`
	Summary    string   `yaml:"summary,omitempty" json:"summary,omitempty"`
	Tags       []string `yaml:"tags,omitempty" json:"tags,omitempty"`
}

// Unlock rules for a collection's steps.
const (
	UnlockNone       = "none"
	UnlockSequential = "sequential"
)

// Progression says which sessions count towards a collection, and when its steps open.
type Progression struct {
	// Unlock is none (the default) or sequential.
	Unlock string `yaml:"unlock,omitempty" json:"unlock,omitempty"`
	// RequirePass opens later steps on passing, not just on finishing.
	RequirePass bool `yaml:"requirePass,omitempty" json:"requirePass,omitempty"`
	// CountModes are the modes whose sessions count. The default is both.
	CountModes []string `yaml:"countModes,omitempty" json:"countModes,omitempty"`
}

// CollectionStep is one scenario in a collection, by its ID in the pack.
type CollectionStep struct {
	ID string `yaml:"id" json:"id"`
	// Requires replaces the sequential rule for this step. Nil means it isn't set; an empty list opens the step
	// from the start.
	Requires *[]string `yaml:"requires,omitempty" json:"requires,omitempty"`
}
