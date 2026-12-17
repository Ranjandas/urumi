package schema

// CatalogIndex represents a catalog.v1 static exam pack index hosted at a URL or file.
type CatalogIndex struct {
	SchemaVersion string         `json:"schemaVersion" yaml:"schemaVersion"`
	Name          string         `json:"name" yaml:"name"`
	Description   string         `json:"description,omitempty" yaml:"description,omitempty"`
	UpdatedAt     string         `json:"updatedAt,omitempty" yaml:"updatedAt,omitempty"`
	Packs         []CatalogEntry `json:"packs" yaml:"packs"`
}

// CatalogEntry describes a single installable exam pack listed in a catalog index.
type CatalogEntry struct {
	ID            string   `json:"id" yaml:"id"`
	Title         string   `json:"title" yaml:"title"`
	Version       string   `json:"version" yaml:"version"`
	MinAppVersion string   `json:"minAppVersion,omitempty" yaml:"minAppVersion,omitempty"`
	Track         string   `json:"track,omitempty" yaml:"track,omitempty"`
	Difficulty    string   `json:"difficulty,omitempty" yaml:"difficulty,omitempty"`
	Summary       string   `json:"summary,omitempty" yaml:"summary,omitempty"`
	Tags          []string `json:"tags,omitempty" yaml:"tags,omitempty"`
	Authors       []Author `json:"authors,omitempty" yaml:"authors,omitempty"`
	License       string   `json:"license,omitempty" yaml:"license,omitempty"`
	Source        string   `json:"source" yaml:"source"`
	Ref           string   `json:"ref,omitempty" yaml:"ref,omitempty"`
	Subpath       string   `json:"subpath,omitempty" yaml:"subpath,omitempty"`
	// Commit pins the pack to one Git commit.
	Commit string `json:"commit,omitempty" yaml:"commit,omitempty"`
}
