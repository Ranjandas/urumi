package webui

import (
	"io/fs"
	"testing"
	"testing/fstest"
)

func TestPickPrefersTheRealBuild(t *testing.T) {
	built := fstest.MapFS{"dist/index.html": {Data: []byte("built")}}
	empty := fstest.MapFS{"dist/.gitkeep": {}}
	for want, dist := range map[string]fs.FS{"built": built, "missing": empty} {
		got, err := pick(dist, fstest.MapFS{"placeholder/index.html": {Data: []byte("missing")}})
		if err != nil {
			t.Fatal(err)
		}
		page, err := fs.ReadFile(got, "index.html")
		if err != nil || string(page) != want {
			t.Errorf("index.html = %q, %v; want %q", page, err, want)
		}
	}
}

func TestPlaceholderIsEmbedded(t *testing.T) {
	if _, err := fs.Stat(embeddedPlaceholder, "placeholder/index.html"); err != nil {
		t.Fatal(err)
	}
}
