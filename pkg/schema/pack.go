package schema

// Pack is the optional manifest at the root of a repository or folder that groups scenarios and collections
// (urumi.dev/v1beta1, kind: Pack). A pack is what people add, update, remove and trust. It doesn't list its
// scenarios: they are the urumi.yaml files in its folders.
type Pack struct {
	APIVersion string       `yaml:"apiVersion" json:"apiVersion"`
	Kind       string       `yaml:"kind" json:"kind"`
	Metadata   PackMetadata `yaml:"metadata" json:"metadata"`
}

// PackMetadata describes a pack.
type PackMetadata struct {
	ID            string   `yaml:"id" json:"id"`
	Title         string   `yaml:"title" json:"title"`
	Version       string   `yaml:"version" json:"version"`
	MinAppVersion string   `yaml:"minAppVersion,omitempty" json:"minAppVersion,omitempty"`
	Authors       []Author `yaml:"authors,omitempty" json:"authors,omitempty"`
	License       string   `yaml:"license,omitempty" json:"license,omitempty"`
	Summary       string   `yaml:"summary,omitempty" json:"summary,omitempty"`
	// Homepage is where people find out more about the pack and send feedback.
	Homepage string `yaml:"homepage,omitempty" json:"homepage,omitempty"`
}
