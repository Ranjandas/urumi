package pack_test

import (
	"io/fs"
	"path/filepath"
	"testing"

	"github.com/Ranjandas/urumi/internal/pack"
)

// Every urumi.yaml in this repository, whether a bundled pack, a docs example, the skill's starter or test data,
// must be valid. Without this, a scenario that only CI runs can keep an old format unnoticed.
func TestEveryScenarioInTheRepositoryIsValid(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "node_modules", "dist", ".astro":
				return filepath.SkipDir
			}
			return nil
		}
		if d.Name() == pack.LegacyManifestFileName {
			t.Errorf("%s is in the old format; it should be urumi.yaml", rel(root, path))
			return nil
		}
		if d.Name() != pack.ManifestFileName {
			return nil
		}
		dir := filepath.Dir(path)
		h, err := pack.ReadHeader(dir)
		if err != nil {
			t.Errorf("%s: %v", rel(root, path), err)
			return nil
		}
		if h.Kind == pack.KindPack {
			report, err := pack.ValidatePack(dir)
			if err != nil || !report.Valid {
				t.Errorf("the pack %s is not valid: %v %+v", rel(root, path), err, report)
			}
			return nil
		}
		if h.Kind != pack.KindScenario {
			return nil
		}
		found++
		report, err := pack.Validate(dir)
		if err != nil {
			t.Errorf("%s: %v", rel(root, path), err)
			return nil
		}
		if !report.Valid {
			t.Errorf("%s is not valid: %+v", rel(root, path), report.Issues)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if found < 5 {
		t.Fatalf("found only %d scenarios; the walk is probably looking in the wrong place", found)
	}
}

func rel(root, path string) string {
	if r, err := filepath.Rel(root, path); err == nil {
		return r
	}
	return path
}
