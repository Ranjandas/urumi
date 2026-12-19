package schema

// CatalogKind is the kind of a catalog file.
const CatalogKind = "Catalog"

// Catalog is a list of packs that someone publishes at a web address (urumi.dev/v1beta1, kind: Catalog). It is
// written by urumi catalog build, not by hand.
type Catalog struct {
	APIVersion string          `json:"apiVersion"`
	Kind       string          `json:"kind"`
	Metadata   CatalogMetadata `json:"metadata"`
	Packs      []CatalogPack   `json:"packs"`
}

// CatalogMetadata names a catalog.
type CatalogMetadata struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	UpdatedAt   string `json:"updatedAt,omitempty"`
	// MinAppVersion is the oldest Urumi that reads this catalog's format. Older ones say to upgrade.
	MinAppVersion string `json:"minAppVersion,omitempty"`
}

// CatalogPack is a pack in a catalog: where to get it, and what is in it.
type CatalogPack struct {
	ID            string   `json:"id"`
	Title         string   `json:"title"`
	Version       string   `json:"version"`
	MinAppVersion string   `json:"minAppVersion,omitempty"`
	Authors       []Author `json:"authors,omitempty"`
	License       string   `json:"license,omitempty"`
	Summary       string   `json:"summary,omitempty"`
	Homepage      string   `json:"homepage,omitempty"`
	Source        string   `json:"source"`
	// Ref is the branch or tag that updates follow.
	Ref string `json:"ref,omitempty"`
	// Commit pins the pack to one Git commit.
	Commit   string        `json:"commit,omitempty"`
	Subpath  string        `json:"subpath,omitempty"`
	Contents []CatalogItem `json:"contents,omitempty"`
}

// CatalogItem is a scenario or a collection in a catalog's pack, so the Catalog tab can show and filter them before
// anything is installed.
type CatalogItem struct {
	Kind          string   `json:"kind"`
	ID            string   `json:"id"`
	Title         string   `json:"title"`
	Summary       string   `json:"summary,omitempty"`
	Difficulty    string   `json:"difficulty,omitempty"`
	Duration      string   `json:"duration,omitempty"`
	Tags          []string `json:"tags,omitempty"`
	ScenarioCount int      `json:"scenarioCount,omitempty"`
	// Tools are the programs the scenario may download, in any of its profiles, so people can see them
	// before they add the pack.
	Tools []CatalogTool `json:"tools,omitempty"`
}

// CatalogTool is a tool a scenario may download.
type CatalogTool struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	// Files are its downloads, keyed by platform as os/arch.
	Files map[string]CatalogToolFile `json:"files"`
}

// CatalogToolFile is one platform's download of a tool.
type CatalogToolFile struct {
	URL  string `json:"url"`
	Size int64  `json:"size"`
}
