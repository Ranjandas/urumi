package pack

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/Ranjandas/urumi/pkg/schema"
)

// parentPath matches relative paths that go up at least one folder.
var parentPath = regexp.MustCompile(`(?:^|[\s"'=:,\[(])((?:\./)*\.\.(?:/[^\s"',:\])]*)?)`)

// warnOutsidePaths warns about links and paths that leave the pack folder. A pack may use them, but
// someone who inspects it should know, and it may not work on another computer.
func warnOutsidePaths(packDir string, p *schema.Scenario, warnings *[]Issue) {
	root := packDir
	if resolved, err := filepath.EvalSymlinks(packDir); err == nil {
		root = resolved
	}
	_ = filepath.WalkDir(packDir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if entry.IsDir() && entry.Name() == ".git" {
			return filepath.SkipDir
		}
		if entry.Type()&fs.ModeSymlink == 0 {
			return nil
		}
		target, err := filepath.EvalSymlinks(path)
		if err != nil {
			// It may point to nothing here, so use the text of the link.
			if target, err = os.Readlink(path); err != nil {
				return nil
			}
			if !filepath.IsAbs(target) {
				target = filepath.Join(root, mustRel(packDir, filepath.Dir(path)), target)
			}
		}
		if rel, err := filepath.Rel(root, target); err != nil || !filepath.IsLocal(rel) {
			addIssue(warnings, filepath.ToSlash(mustRel(packDir, path)), fmt.Sprintf("is a link to %q, outside the pack folder", target))
		}
		return nil
	})

	scan := func(field, dir, text string) {
		for _, match := range parentPath.FindAllStringSubmatch(text, -1) {
			if !filepath.IsLocal(filepath.Join(dir, match[1])) {
				addIssue(warnings, field, fmt.Sprintf("uses %q, which is outside the pack folder", match[1]))
			}
		}
	}
	var scanValue func(field string, value any)
	scanValue = func(field string, value any) {
		switch v := value.(type) {
		case string:
			scan(field, ".", v)
		case []any:
			for i, item := range v {
				scanValue(fmt.Sprintf("%s[%d]", field, i), item)
			}
		case map[string]any:
			for _, key := range sortedMapKeys(v) {
				scanValue(field+"."+key, v[key])
			}
		}
	}
	for _, name := range sortedMapKeys(p.Infrastructure.Profiles) {
		prof := p.Infrastructure.Profiles[name]
		base := "infrastructure.profiles." + name
		scanValue(base+".config", prof.Config)
		for phase, hooks := range map[string][]schema.HookSpec{
			"pre_start": prof.Hooks.PreStart, "post_start": prof.Hooks.PostStart,
			"pre_stop": prof.Hooks.PreStop, "post_stop": prof.Hooks.PostStop,
		} {
			for i, hook := range hooks {
				if hook.Where != "target" {
					scan(fmt.Sprintf("%s.hooks.%s[%d].run", base, phase, i), ".", hook.Run)
				}
			}
		}
		if file, ok := prof.Config["file"].(string); ok && prof.Driver == "docker-compose" && filepath.IsLocal(file) {
			if raw, err := os.ReadFile(filepath.Join(packDir, file)); err == nil {
				for i, line := range strings.Split(string(raw), "\n") {
					if code, _, _ := strings.Cut(line, " #"); !strings.HasPrefix(strings.TrimSpace(code), "#") {
						scan(fmt.Sprintf("%s:%d", filepath.ToSlash(file), i+1), filepath.Dir(file), code)
					}
				}
			}
		}
	}
	for i, q := range p.Questions {
		if q.Grading == nil {
			continue
		}
		for j, check := range q.Grading.Checks {
			if check.Where == "" || check.Where == "host" {
				scan(fmt.Sprintf("questions[%d].grading.checks[%d].run", i, j), ".", check.Run)
			}
		}
	}
}

func mustRel(base, path string) string {
	if rel, err := filepath.Rel(base, path); err == nil {
		return rel
	}
	return path
}
