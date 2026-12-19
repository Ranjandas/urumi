package engine

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Ranjandas/urumi/internal/toolcache"
	"github.com/Ranjandas/urumi/pkg/driver"
	"github.com/Ranjandas/urumi/pkg/schema"
	"github.com/Ranjandas/urumi/pkg/version"
)

// ToolPlan says where one of a profile's tools comes from on this computer.
type ToolPlan struct {
	Tool schema.ToolSpec
	// File is the download for this platform, or nil if the pack has none.
	File *schema.ToolFile
	// Installed is the installed copy Urumi uses instead of downloading, if there is a good enough one
	// the lab's commands can run. InstalledVersion is its version.
	Installed        string
	InstalledVersion string
	// Cached is the tool's folder, if Urumi has already downloaded it.
	Cached string
	// Reason says why Urumi doesn't use an installed copy, such as "not installed".
	Reason string
	// hidden is set when the installed copy is in a folder the sandbox hides.
	hidden bool
}

// Downloads reports whether Urumi uses its own copy of the tool, downloaded now or before.
func (p ToolPlan) Downloads() bool {
	return p.Installed == "" && p.File != nil
}

// PlanTools decides, for each of the profile's tools, whether the lab uses an installed copy or one
// Urumi downloads. An installed copy wins if the lab's commands can run it and its version is at least
// the tool's minVersion. It runs only version checks, as preflight does.
func PlanTools(ctx context.Context, prof schema.ProfileSpec, cache *toolcache.Cache) []ToolPlan {
	if len(prof.Tools) == 0 {
		return nil
	}
	sandboxed := runsInSandbox(prof)
	platform := toolcache.Platform()
	plans := make([]ToolPlan, 0, len(prof.Tools))
	for _, tool := range prof.Tools {
		plan := ToolPlan{Tool: tool}
		if f, ok := tool.Files[platform]; ok {
			plan.File = &f
		}
		path, hiddenAt, err := findProgram(tool.Name, os.Getenv("PATH"), sandboxed)
		switch {
		case hiddenAt != "":
			plan.hidden = true
			plan.Reason = fmt.Sprintf("installed in %s, where Urumi's sandbox can't run it", filepath.Dir(hiddenAt))
		case err != nil:
			plan.Reason = "not installed"
		default:
			min := tool.MinVersionOrPinned()
			found, verr := binaryVersion(ctx, schema.BinaryReq{Name: tool.Name, VersionArgs: tool.VersionArgs}, path)
			if verr != nil {
				plan.Reason = fmt.Sprintf("the version of %s couldn't be read", path)
				break
			}
			ok, cerr := version.SatisfiesMin(padVersion(found), padVersion(min))
			switch {
			case cerr != nil:
				plan.Reason = fmt.Sprintf("version %s couldn't be compared with %s", found, min)
			case !ok:
				plan.Reason = fmt.Sprintf("version %s is older than %s", found, min)
			default:
				plan.Installed, plan.InstalledVersion = path, found
			}
		}
		if plan.Downloads() && cache != nil {
			if dir, ok := cache.Lookup(tool.Name, *plan.File); ok {
				plan.Cached = dir
			}
		}
		plans = append(plans, plan)
	}
	return plans
}

// toolChecks turns plans into preflight results. A tool Urumi will download is not a problem; one with
// no download for this computer is checked as an ordinary program.
func toolChecks(plans []ToolPlan) []driver.PreflightResult {
	out := make([]driver.PreflightResult, 0, len(plans))
	for _, p := range plans {
		res := driver.PreflightResult{Name: "tool." + p.Tool.Name, OK: true}
		switch {
		case p.Installed != "":
			res.Message = fmt.Sprintf("%s %s", p.Installed, p.InstalledVersion)
		case p.File == nil:
			res.OK = false
			res.Message = fmt.Sprintf("%s is %s, and the pack has no download of it for %s", p.Tool.Name, p.Reason, toolcache.Platform())
			res.FixHint = toolFixHint(p)
		case p.Cached != "":
			res.Message = fmt.Sprintf("uses %s %s, which Urumi downloaded (%s)", p.Tool.Name, p.Tool.Version, p.Reason)
		default:
			res.Message = fmt.Sprintf("downloads %s %s from %s at Start, %s (%s)", p.Tool.Name, p.Tool.Version, toolcache.Host(*p.File), FormatSize(p.File.Size), p.Reason)
			res.Download = &driver.ToolDownload{Name: p.Tool.Name, Version: p.Tool.Version, Host: toolcache.Host(*p.File), Size: p.File.Size}
		}
		out = append(out, res)
	}
	return out
}

func toolFixHint(p ToolPlan) string {
	min := p.Tool.MinVersionOrPinned()
	if p.hidden {
		return hiddenProgramHint(p.Tool.Name)
	}
	if strings.HasPrefix(p.Reason, "version") {
		return fmt.Sprintf("Upgrade %s to %s or newer.", p.Tool.Name, min)
	}
	return fmt.Sprintf("Install %s %s or newer, and make sure it is on your PATH.", p.Tool.Name, min)
}

// FetchTools downloads the tools Urumi hasn't downloaded yet and returns the folders to put first on
// PATH, in the profile's order. progress is told about each download; it may be nil.
func FetchTools(ctx context.Context, plans []ToolPlan, cache *toolcache.Cache, progress func(name string, done, total int64)) ([]string, error) {
	var dirs []string
	for _, p := range plans {
		if !p.Downloads() {
			if p.Installed == "" {
				return nil, fmt.Errorf("%s is %s, and the pack has no download of it for %s", p.Tool.Name, p.Reason, toolcache.Platform())
			}
			continue
		}
		var cb toolcache.Progress
		if progress != nil {
			name := p.Tool.Name
			cb = func(done, total int64) { progress(name, done, total) }
		}
		dir, err := cache.Fetch(ctx, p.Tool.Name, *p.File, cb)
		if err != nil {
			return nil, err
		}
		dirs = append(dirs, dir)
	}
	return dirs, nil
}

// ApplyToolDirs puts the tools' folders first on PATH for every command of the session: scripts,
// hooks, supervised processes, checks and terminals. They stay first when the session's variables are
// worked out again, such as after its hooks run.
func ApplyToolDirs(st *SessionEnvState, dirs []string) {
	if st == nil {
		return
	}
	for _, dir := range dirs {
		if !containsString(st.ToolDirs, dir) {
			st.ToolDirs = append(st.ToolDirs, dir)
		}
	}
	applyToolPath(st)
}

// applyToolPath puts st.ToolDirs first on the session's PATH.
func applyToolPath(st *SessionEnvState) {
	if len(st.ToolDirs) == 0 {
		return
	}
	if st.HostEnv == nil {
		st.HostEnv = map[string]string{}
	}
	base, ok := st.HostEnv["PATH"]
	if !ok && !st.CleanEnv {
		base = os.Getenv("PATH")
	}
	var keep []string
	for _, dir := range filepath.SplitList(base) {
		if dir != "" && !containsString(st.ToolDirs, dir) {
			keep = append(keep, dir)
		}
	}
	st.HostEnv["PATH"] = strings.Join(append(append([]string(nil), st.ToolDirs...), keep...), string(filepath.ListSeparator))
}

func containsString(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// ToolCache is the cache of downloaded tools next to the sessions folder, such as ~/.urumi/tools.
func ToolCache(sessionsDir string) *toolcache.Cache {
	return toolcache.New(filepath.Join(filepath.Dir(sessionsDir), "tools"))
}

// DefaultToolCache is the cache in ~/.urumi/tools, which Urumi's app uses.
func DefaultToolCache() *toolcache.Cache {
	home, err := os.UserHomeDir()
	if err != nil {
		return toolcache.New(filepath.Join(os.TempDir(), "urumi-tools"))
	}
	return toolcache.New(filepath.Join(home, ".urumi", "tools"))
}

// FormatSize is a size for people to read, such as 26 MB.
func FormatSize(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	case n >= 10<<20:
		return fmt.Sprintf("%d MB", (n+(1<<19))>>20)
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%d KB", (n+(1<<9))>>10)
	}
	return fmt.Sprintf("%d bytes", n)
}

// DescribeToolPlans says, one line per tool, where the lab's copy comes from and why.
func DescribeToolPlans(plans []ToolPlan) []string {
	out := make([]string, 0, len(plans))
	for _, p := range plans {
		switch {
		case p.Installed != "":
			out = append(out, fmt.Sprintf("%s: uses %s %s", p.Tool.Name, p.Installed, p.InstalledVersion))
		case p.File == nil:
			out = append(out, fmt.Sprintf("%s: %s, and the pack has no download for %s", p.Tool.Name, p.Reason, toolcache.Platform()))
		case p.Cached != "":
			out = append(out, fmt.Sprintf("%s: uses %s %s, downloaded before (%s)", p.Tool.Name, p.Tool.Name, p.Tool.Version, p.Reason))
		default:
			out = append(out, fmt.Sprintf("%s: downloads %s %s from %s, %s, checked by SHA-256 (%s)", p.Tool.Name, p.Tool.Name, p.Tool.Version, toolcache.Host(*p.File), FormatSize(p.File.Size), p.Reason))
		}
	}
	return out
}

// SummarizeToolPlans says in one line which tools the lab uses, for the finished build step.
func SummarizeToolPlans(plans []ToolPlan) string {
	var parts []string
	for _, p := range plans {
		if p.Installed != "" {
			parts = append(parts, fmt.Sprintf("%s %s (installed)", p.Tool.Name, p.InstalledVersion))
		} else {
			parts = append(parts, fmt.Sprintf("%s %s", p.Tool.Name, p.Tool.Version))
		}
	}
	return "Tools ready: " + strings.Join(parts, ", ")
}
