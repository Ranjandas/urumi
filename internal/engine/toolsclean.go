package engine

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/Ranjandas/urumi/internal/pack"
	"github.com/Ranjandas/urumi/internal/sandbox"
	"github.com/Ranjandas/urumi/internal/toolcache"
)

// UnusedTools splits the cache's files into those no pack in packDirs declares and no session in
// sessionsDir uses, which can go, and those still needed. A pack's files for every platform count, and so
// does every session folder that is still there, whatever its state.
func UnusedTools(cache *toolcache.Cache, packDirs []string, sessionsDir string) (unused, used []toolcache.Entry, err error) {
	entries, err := cache.List()
	if err != nil || len(entries) == 0 {
		return nil, nil, err
	}
	needed := map[string]bool{}
	for _, dir := range packDirs {
		for sha := range declaredToolFiles(dir) {
			needed[sha] = true
		}
	}
	if des, err := os.ReadDir(sessionsDir); err == nil {
		for _, de := range des {
			if !de.IsDir() {
				continue
			}
			for _, toolDir := range sandbox.RecordedTools(filepath.Join(sessionsDir, de.Name())) {
				if sha := cacheSHA(cache, toolDir); sha != "" {
					needed[sha] = true
				}
			}
		}
	}
	for _, e := range entries {
		if needed[e.SHA256] {
			used = append(used, e)
		} else {
			unused = append(unused, e)
		}
	}
	return unused, used, nil
}

// declaredToolFiles returns the SHA-256 of every tool file the scenarios under dir declare.
func declaredToolFiles(dir string) map[string]bool {
	out := map[string]bool{}
	found := pack.FindScenarios(dir)
	for _, sub := range found.Scenarios {
		p, err := pack.Load(filepath.Join(dir, sub))
		if err != nil {
			continue
		}
		for _, prof := range p.Infrastructure.Profiles {
			for _, tool := range prof.Tools {
				for _, f := range tool.Files {
					out[f.SHA256] = true
				}
			}
		}
	}
	return out
}

// cacheSHA returns the SHA-256 folder in the cache that holds toolDir, or "".
func cacheSHA(cache *toolcache.Cache, toolDir string) string {
	rel, err := filepath.Rel(cache.Dir, toolDir)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return ""
	}
	return strings.Split(filepath.ToSlash(rel), "/")[0]
}
