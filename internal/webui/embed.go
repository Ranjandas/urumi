package webui

import (
	"embed"
	"io/fs"
)

// dist holds the web build. Git ignores its contents, apart from .gitkeep, which
// lets the package compile before the frontend is built.
//
//go:embed all:dist
var embeddedDist embed.FS

//go:embed placeholder
var embeddedPlaceholder embed.FS

// DistFS returns an fs.FS rooted at the embedded web build output directory, or a
// page saying the frontend is missing if this binary was built without it.
func DistFS() (fs.FS, error) {
	return pick(embeddedDist, embeddedPlaceholder)
}

func pick(dist, placeholder fs.FS) (fs.FS, error) {
	if _, err := fs.Stat(dist, "dist/index.html"); err == nil {
		return fs.Sub(dist, "dist")
	}
	return fs.Sub(placeholder, "placeholder")
}
