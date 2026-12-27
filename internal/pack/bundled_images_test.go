package pack

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var (
	imageRef    = regexp.MustCompile(`(?m)^\s*(?:image:|FROM|COPY\s+--from=)\s*(\S+)`)
	buildStage  = regexp.MustCompile(`(?mi)^\s*FROM\s+\S+\s+AS\s+(\S+)`)
	pinnedImage = regexp.MustCompile(`:v?\d+\.\d+[^@]*@sha256:[0-9a-f]{64}$`)
)

// TestBundledPacksPinImages keeps bundled scenarios reproducible: an image release must not change a lab.
func TestBundledPacksPinImages(t *testing.T) {
	found := 0
	err := filepath.WalkDir(filepath.Join("..", "..", "packs"), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		ext := filepath.Ext(path)
		if ext != ".yaml" && ext != ".yml" && !strings.HasPrefix(d.Name(), "Dockerfile") {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		// A Dockerfile can also build on its own stages, which have no digest.
		stages := map[string]bool{"scratch": true}
		for _, m := range buildStage.FindAllStringSubmatch(string(raw), -1) {
			stages[m[1]] = true
		}
		isStage := func(ref string) bool {
			amd64, arm64 := strings.ReplaceAll(ref, "${TARGETARCH}", "amd64"), strings.ReplaceAll(ref, "${TARGETARCH}", "arm64")
			return stages[amd64] && stages[arm64]
		}
		for _, m := range imageRef.FindAllStringSubmatch(string(raw), -1) {
			found++
			if !isStage(m[1]) && !pinnedImage.MatchString(m[1]) {
				t.Errorf("%s: image %q must be pinned as name:X.Y@sha256:<digest>", path, m[1])
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if found == 0 {
		t.Fatal("found no image references in packs/")
	}
}
