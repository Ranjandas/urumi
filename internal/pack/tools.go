package pack

import (
	"fmt"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/Ranjandas/urumi/internal/toolcache"
	"github.com/Ranjandas/urumi/pkg/schema"
)

// ToolPlatforms are the platforms Urumi runs on, as os/arch, which a tool's files are keyed by.
var ToolPlatforms = []string{"darwin/arm64", "darwin/amd64", "linux/amd64", "linux/arm64", "windows/amd64", "windows/arm64"}

var (
	toolNameRe   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
	toolSHA256Re = regexp.MustCompile(`^[0-9a-f]{64}$`)
	// safeVersionArgRe is the same as the engine's and the schema's: versionArgs may only ask for a version.
	safeVersionArgRe = regexp.MustCompile(`^(-{0,2}version|-v|-V|--client|--short)$`)
)

// validateTools reports problems in a profile's tools. Urumi downloads these files and runs them, so
// every file needs an HTTPS address, a SHA-256 and a size, and a path that stays inside its archive.
func validateTools(issues, warnings *[]Issue, profName string, prof schema.ProfileSpec) {
	base := fmt.Sprintf("infrastructure.profiles.%s.tools", profName)
	if prof.Driver != "exec" && prof.Driver != "terraform" {
		addIssue(issues, base, fmt.Sprintf("only profiles that run commands on the computer (exec or terraform) can have tools; %s runs its own programs", prof.Driver))
	}
	seen := map[string]bool{}
	for i, tool := range prof.Tools {
		p := fmt.Sprintf("%s[%d]", base, i)
		switch {
		case !toolNameRe.MatchString(tool.Name):
			addIssue(issues, p+".name", fmt.Sprintf("%q must be a program name, such as tofu, without folders", tool.Name))
		case seen[tool.Name]:
			addIssue(issues, p+".name", fmt.Sprintf("tool %q is listed twice", tool.Name))
		}
		seen[tool.Name] = true
		if strings.TrimSpace(tool.Version) == "" {
			addIssue(issues, p+".version", "is required: the version Urumi downloads")
		}
		if tool.MinVersion != "" && !minVersionRe.MatchString(tool.MinVersion) {
			addIssue(issues, p+".minVersion", fmt.Sprintf("%q must be a version such as 1.6 or 1.6.0", tool.MinVersion))
		}
		if tool.MinVersion == "" && !minVersionRe.MatchString(tool.Version) {
			addIssue(issues, p+".version", fmt.Sprintf("%q isn't a version Urumi can compare; set minVersion to say which installed versions are good enough", tool.Version))
		}
		for _, arg := range tool.VersionArgs {
			if !safeVersionArgRe.MatchString(arg) {
				addIssue(issues, p+".versionArgs", fmt.Sprintf("%q is not allowed; versionArgs may only ask for a version", arg))
			}
		}
		if len(tool.Files) == 0 {
			addIssue(issues, p+".files", "needs at least one platform, such as darwin/arm64")
		}
		for _, platform := range sortedMapKeys(tool.Files) {
			validateToolFile(issues, fmt.Sprintf("%s.files.%s", p, platform), platform, tool.Name, tool.Files[platform])
		}
		// Only the platforms the profile runs on need a download.
		var missing []string
		for _, platform := range ToolPlatforms {
			if !prof.RunsOn(platform) {
				continue
			}
			if _, ok := tool.Files[platform]; !ok {
				missing = append(missing, platform)
			}
		}
		if len(missing) > 0 && len(tool.Files) > 0 {
			addIssue(warnings, p+".files", fmt.Sprintf("has no download for %s; there, the lab needs %s installed", strings.Join(missing, ", "), tool.Name))
		}
		if prof.Preflight != nil && slices.ContainsFunc(prof.Preflight.Binaries, func(b schema.BinaryReq) bool { return b.Name == tool.Name }) {
			addIssue(warnings, p, fmt.Sprintf("%s is also in preflight.binaries; the tool's own check replaces it, so remove it there", tool.Name))
		}
	}
}

func validateToolFile(issues *[]Issue, p, platform, name string, f schema.ToolFile) {
	if !slices.Contains(ToolPlatforms, platform) {
		addIssue(issues, p, fmt.Sprintf("%q must be one of %s", platform, strings.Join(ToolPlatforms, ", ")))
	}
	u, err := url.Parse(f.URL)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
		addIssue(issues, p+".url", "must be an https:// address")
	}
	if !toolSHA256Re.MatchString(f.SHA256) {
		addIssue(issues, p+".sha256", "must be the file's SHA-256 as 64 lowercase hex digits")
	}
	if f.Size <= 0 {
		addIssue(issues, p+".size", "must be the file's size in bytes")
	}
	if f.Path != "" {
		clean := path.Clean(f.Path)
		if strings.Contains(f.Path, `\`) || path.IsAbs(f.Path) || clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
			addIssue(issues, p+".path", fmt.Sprintf("%q must be a path inside the archive, with / between folders", f.Path))
		}
	}
	if f.Path != "" && toolcache.ArchiveKind(f.URL) == "" {
		addIssue(issues, p+".path", fmt.Sprintf("is only for archives (.tar.gz, .tgz or .zip); this file is %s itself", name))
	}
}
