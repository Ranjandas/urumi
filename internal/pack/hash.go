package pack

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
)

// FileHashes returns a hash of each file in a pack, keyed by its slash-separated path. Links are
// hashed by where they point. Git's own files are left out.
func FileHashes(packDir string) (map[string]string, error) {
	hashes := make(map[string]string)
	err := filepath.WalkDir(packDir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.Name() == ".git" && path != packDir {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(packDir, path)
		if err != nil {
			return err
		}
		h := sha256.New()
		switch {
		case entry.Type()&fs.ModeSymlink != 0:
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			fmt.Fprintf(h, "link:%s", target)
		case entry.Type().IsRegular():
			f, err := os.Open(path)
			if err != nil {
				return err
			}
			defer f.Close()
			if info, err := f.Stat(); err == nil && info.Mode()&0o100 != 0 {
				fmt.Fprint(h, "executable:")
			} else {
				fmt.Fprint(h, "file:")
			}
			if _, err := io.Copy(h, f); err != nil {
				return err
			}
		default:
			return nil
		}
		hashes[filepath.ToSlash(rel)] = hex.EncodeToString(h.Sum(nil))
		return nil
	})
	return hashes, err
}

// ContentHash identifies the exact files of a pack.
func ContentHash(packDir string) (string, error) {
	hashes, err := FileHashes(packDir)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	for _, name := range sortedMapKeys(hashes) {
		fmt.Fprintf(h, "%q %s\n", name, hashes[name])
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil)), nil
}

// ChangedFiles lists the files that differ between two versions of a pack.
func ChangedFiles(oldDir, newDir string) ([]string, error) {
	before, err := FileHashes(oldDir)
	if err != nil {
		return nil, err
	}
	after, err := FileHashes(newDir)
	if err != nil {
		return nil, err
	}
	var changed []string
	for name, hash := range after {
		if before[name] != hash {
			changed = append(changed, name)
		}
	}
	for name := range before {
		if _, ok := after[name]; !ok {
			changed = append(changed, name)
		}
	}
	slices.Sort(changed)
	return changed, nil
}
