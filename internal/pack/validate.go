package pack

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/Ranjandas/urumi/internal/sandbox"
	"github.com/Ranjandas/urumi/internal/tmpl"
	"github.com/Ranjandas/urumi/pkg/schema"
	"github.com/Ranjandas/urumi/pkg/version"
	"gopkg.in/yaml.v3"
)

// Issue describes a single schema or semantic validation failure.
type Issue struct {
	Path    string `json:"path"`
	Message string `json:"message"`
}

// ValidationReport summarizes pack validation results.
type ValidationReport struct {
	Valid    bool    `json:"valid"`
	PackDir  string  `json:"packDir"`
	PackID   string  `json:"packId,omitempty"`
	Version  string  `json:"version,omitempty"`
	Issues   []Issue `json:"issues,omitempty"`
	Warnings []Issue `json:"warnings,omitempty"`
	// Kind is what was validated: Scenario or Pack.
	Kind string `json:"kind,omitempty"`
	// Scenarios lists, for a pack, each scenario that was validated with it.
	Scenarios []ScenarioResult `json:"scenarios,omitempty"`
	// Collections are the collections validated with a pack.
	Collections []CollectionResult `json:"collections,omitempty"`
}

// CollectionResult is one collection validated as part of a pack.
type CollectionResult struct {
	// Path is the collection's folder, relative to the pack.
	Path  string `json:"path"`
	ID    string `json:"id,omitempty"`
	Steps int    `json:"steps"`
	Valid bool   `json:"valid"`
}

// ScenarioResult is one scenario validated as part of a pack.
type ScenarioResult struct {
	// Path is the scenario's folder, relative to the pack.
	Path    string `json:"path"`
	ID      string `json:"id,omitempty"`
	Version string `json:"version,omitempty"`
	Valid   bool   `json:"valid"`
}

// featureMinVersions maps feature names to the Urumi release that introduced them.
var featureMinVersions = map[string]string{
	"vars":      "0.1.0",
	"env":       "0.1.0",
	"processes": "0.1.0",
	"unlisted":  "0.1.0",

	"${{ }} template values": "0.1.0",

	"preflight.binaries.versionArgs": "0.1.0",
	"profile preflight":              "0.3.0",
	"tools":                          "0.4.0",
}

var (
	minVersionRe = regexp.MustCompile(`^v?\d+(\.\d+){0,2}(-[0-9A-Za-z.-]+)?$`)
	outputRefRe  = regexp.MustCompile(`\$\{\{[^}]*\.outputs\.([A-Za-z0-9_]+)[^}]*\}\}`)
	portRefRe    = regexp.MustCompile(`\$\{\{[^}]*\.ports\.([A-Za-z0-9_-]+)[^}]*\}\}`)
)

// ProcessPortOutputKey returns the canonical output key ("<proc>_<port>_port") for a supervised process port.
func ProcessPortOutputKey(procName, portName string) string {
	sanitize := func(s string) string {
		return strings.Map(func(r rune) rune {
			if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
				return r
			}
			if r >= 'A' && r <= 'Z' {
				return r - 'A' + 'a'
			}
			return '_'
		}, strings.TrimSpace(s))
	}
	p := sanitize(procName)
	k := sanitize(portName)
	if p == "" || k == "" {
		return ""
	}
	return p + "_" + k + "_port"
}

// Validate runs JSON Schema and semantic validation on an pack directory.
func Validate(packDir string) (*ValidationReport, error) {
	absDir, err := filepath.Abs(packDir)
	if err != nil {
		return nil, fmt.Errorf("resolve pack dir: %w", err)
	}

	report := &ValidationReport{
		PackDir: absDir,
	}

	manifestPath := filepath.Join(absDir, ManifestFileName)
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) && isRegularFile(filepath.Join(absDir, LegacyManifestFileName)) {
			report.Issues = append(report.Issues, Issue{Path: LegacyManifestFileName, Message: (&LegacyManifestError{Dir: absDir}).Error()})
			return report, nil
		}
		report.Issues = append(report.Issues, Issue{
			Path:    ManifestFileName,
			Message: fmt.Sprintf("unable to read %s: %v", ManifestFileName, err),
		})
		return report, nil
	}

	// Say plainly what is wrong with the apiVersion or kind, before the schema's own messages.
	var head Header
	if yaml.Unmarshal(raw, &head) == nil && (head.APIVersion != APIVersion || head.Kind != KindScenario) {
		report.Issues = append(report.Issues, Issue{Path: ManifestFileName, Message: (&KindError{APIVersion: head.APIVersion, Kind: head.Kind, Want: KindScenario}).Error()})
		return report, nil
	}

	if schemaIssues := validateJSONSchema(raw); len(schemaIssues) > 0 {
		report.Issues = append(report.Issues, schemaIssues...)
		return report, nil
	}

	var p schema.Scenario
	if err := yaml.Unmarshal(raw, &p); err != nil {
		report.Issues = append(report.Issues, Issue{
			Path:    ManifestFileName,
			Message: fmt.Sprintf("failed to unmarshal YAML: %v", err),
		})
		return report, nil
	}

	report.Kind = KindScenario
	report.PackID = p.Metadata.ID
	report.Version = p.Metadata.Version

	validateSemantics(absDir, &p, &report.Issues, &report.Warnings)
	warnOutsidePaths(absDir, &p, &report.Warnings)
	warnComposeHostReach(absDir, &p, &report.Warnings)
	warnRefusedChecks(&p, &report.Warnings)
	warnPictures(absDir, &p, &report.Warnings)
	for _, name := range slices.Sorted(maps.Keys(p.Infrastructure.Profiles)) {
		checkSandboxSpec("infrastructure.profiles."+name+".sandbox", p.Infrastructure.Profiles[name].Sandbox, &report.Issues, &report.Warnings)
	}
	report.Valid = len(report.Issues) == 0
	return report, nil
}

func validateSemantics(packDir string, p *schema.Scenario, issues *[]Issue, warnings *[]Issue) {
	var minSV version.SemVer
	hasValidMin := false
	if p.Metadata.MinAppVersion != "" {
		if parsed, err := version.ParseSemVer(p.Metadata.MinAppVersion); err != nil {
			addIssue(issues, "metadata.minAppVersion", fmt.Sprintf("invalid semver %q: %v", p.Metadata.MinAppVersion, err))
		} else {
			minSV = parsed
			hasValidMin = true
		}
	}

	validateDuration(issues, "settings.duration", p.Settings.Duration, true)
	if p.Settings.Modes.Strict != nil && p.Settings.Modes.Strict.MaxBreakDuration != "" {
		validateDuration(issues, "settings.modes.strict.maxBreakDuration", p.Settings.Modes.Strict.MaxBreakDuration, true)
	}

	domainIDs := make(map[string]struct{}, len(p.Domains))
	for i, d := range p.Domains {
		if _, dup := domainIDs[d.ID]; dup {
			addIssue(issues, fmt.Sprintf("domains[%d].id", i), fmt.Sprintf("duplicate domain id %q", d.ID))
		}
		domainIDs[d.ID] = struct{}{}
	}

	defProfile, hasDef := p.Infrastructure.Profiles[p.Infrastructure.DefaultProfile]
	if !hasDef {
		addIssue(issues, "infrastructure.defaultProfile", fmt.Sprintf("defaultProfile %q not found in infrastructure.profiles", p.Infrastructure.DefaultProfile))
	}

	declaredOutputs := make(map[string]struct{})
	for _, outKey := range defProfile.Outputs {
		declaredOutputs[outKey] = struct{}{}
	}
	for _, proc := range defProfile.Processes {
		for _, portName := range proc.Ports {
			if key := ProcessPortOutputKey(proc.Name, portName); key != "" {
				declaredOutputs[key] = struct{}{}
			}
		}
	}

	usedFeatures := make(map[string]struct{})
	if usesTemplates(packDir, p) {
		usedFeatures["${{ }} template values"] = struct{}{}
	}
	if p.Metadata.Unlisted {
		usedFeatures["unlisted"] = struct{}{}
	}
	if pf := p.Settings.Preflight; pf != nil {
		for i, bin := range pf.Binaries {
			if bin.MinVersion != "" && !minVersionRe.MatchString(bin.MinVersion) {
				addIssue(warnings, fmt.Sprintf("settings.preflight.binaries[%d].minVersion", i), fmt.Sprintf("%q is not a version such as 1.10 or 1.10.5, so it can't be checked", bin.MinVersion))
			}
			if len(bin.VersionArgs) > 0 {
				usedFeatures["preflight.binaries.versionArgs"] = struct{}{}
			}
		}
	}
	profNames := sortedMapKeys(p.Infrastructure.Profiles)
	profileTargets := make(map[string]map[string]struct{}, len(profNames))
	for _, profName := range profNames {
		prof := p.Infrastructure.Profiles[profName]
		profOutputs := make(map[string]struct{}, len(prof.Outputs))
		for _, outKey := range prof.Outputs {
			profOutputs[outKey] = struct{}{}
		}
		for _, proc := range prof.Processes {
			for _, portName := range proc.Ports {
				if key := ProcessPortOutputKey(proc.Name, portName); key != "" {
					profOutputs[key] = struct{}{}
				}
			}
		}

		if len(prof.Vars) > 0 {
			usedFeatures["vars"] = struct{}{}
			for _, vk := range sortedMapKeys(prof.Vars) {
				validateTemplateTextForProfile(issues, fmt.Sprintf("infrastructure.profiles.%s.vars.%s", profName, vk), prof.Vars[vk], profName, profOutputs)
			}
		}

		if prof.Env != nil {
			usedFeatures["env"] = struct{}{}
			for _, ek := range sortedMapKeys(prof.Env.Set) {
				validateTemplateTextForProfile(issues, fmt.Sprintf("infrastructure.profiles.%s.env.set.%s", profName, ek), prof.Env.Set[ek], profName, profOutputs)
			}
			if strings.EqualFold(strings.TrimSpace(prof.Env.Inherit), "allowlist") && !hasEnvVarAllowedOrSet(prof.Env, "PATH") {
				addIssue(warnings, fmt.Sprintf("infrastructure.profiles.%s.env.allow", profName), "env.inherit is allowlist without PATH in env.allow or env.set; most scripts and terminals require PATH")
			}
		}

		targetSet := make(map[string]struct{}, len(prof.Targets))
		defaultCount := 0
		hasTerminal := false
		allHTTPProxy := len(prof.Targets) > 0
		for j, tgt := range prof.Targets {
			if _, dup := targetSet[tgt.ID]; dup {
				addIssue(issues, fmt.Sprintf("infrastructure.profiles.%s.targets[%d].id", profName, j), fmt.Sprintf("duplicate target id %q", tgt.ID))
			}
			targetSet[tgt.ID] = struct{}{}
			if tgt.Default {
				defaultCount++
			}
			if tgt.Capabilities.Terminal {
				hasTerminal = true
			}
			if tgt.Transport.Type != "http-proxy" {
				allHTTPProxy = false
			}
			if tgt.Transport.Workdir != "" {
				validateTemplateTextForProfile(issues, fmt.Sprintf("infrastructure.profiles.%s.targets[%d].transport.workdir", profName, j), tgt.Transport.Workdir, profName, profOutputs)
			}
			for si, arg := range tgt.Transport.Shell {
				validateTemplateTextForProfile(issues, fmt.Sprintf("infrastructure.profiles.%s.targets[%d].transport.shell[%d]", profName, j, si), arg, profName, profOutputs)
			}
			if tgt.Capabilities.Editor != nil {
				hostTarget := tgt.Transport.Type == "" || tgt.Transport.Type == "local-pty"
				if hostTarget && tgt.Capabilities.Editor.Enabled && (tgt.Capabilities.Editor.RootPath == "" || tgt.Capabilities.Editor.RootPath == "/") {
					addIssue(issues, fmt.Sprintf("infrastructure.profiles.%s.targets[%d].capabilities.editor.rootPath", profName, j), "an editor on this computer needs rootPath set to a lab folder, such as \"${{ .session.workspace }}\"; it must not show the person's whole computer")
				}
				if tgt.Capabilities.Editor.RootPath != "" {
					validateTemplateTextForProfile(issues, fmt.Sprintf("infrastructure.profiles.%s.targets[%d].capabilities.editor.rootPath", profName, j), tgt.Capabilities.Editor.RootPath, profName, profOutputs)
				}
				if containsSpoilerDir(tgt.Capabilities.Editor.RootPath) {
					addIssue(issues, fmt.Sprintf("infrastructure.profiles.%s.targets[%d].capabilities.editor.rootPath", profName, j), "editor rootPath must not reference graders/ or solutions/")
				}
			}
		}
		if defaultCount > 1 {
			addIssue(issues, fmt.Sprintf("infrastructure.profiles.%s.targets", profName), "at most one target may set default: true")
		}
		if len(prof.Targets) > 0 && !hasTerminal && !allHTTPProxy {
			addIssue(issues, fmt.Sprintf("infrastructure.profiles.%s.targets", profName), "profile must declare at least one target with capabilities.terminal: true (unless all targets use transport.type: http-proxy)")
		}
		profileTargets[profName] = targetSet

		if prof.TopologyFile != "" {
			topoPath, ok := resolvePackFile(issues, packDir, fmt.Sprintf("infrastructure.profiles.%s.topologyFile", profName), prof.TopologyFile, true)
			if ok {
				if content, err := os.ReadFile(topoPath); err == nil {
					validateTemplateTextForProfile(issues, fmt.Sprintf("infrastructure.profiles.%s.topologyFile", profName), string(content), profName, profOutputs)
				}
			}
		}

		if prof.Preflight != nil && len(prof.Preflight.Binaries) > 0 {
			usedFeatures["profile preflight"] = struct{}{}
		}
		if len(prof.Tools) > 0 {
			usedFeatures["tools"] = struct{}{}
			validateTools(issues, warnings, profName, prof)
		}
		if len(prof.Processes) > 0 {
			usedFeatures["processes"] = struct{}{}
			validateProcesses(issues, profName, targetSet, profOutputs, prof.Processes)
		}

		validateHooks(issues, packDir, profName, targetSet, prof.Hooks)
		validateAntiSpoilerConfig(issues, profName, prof.Config)
	}

	if len(usedFeatures) > 0 {
		var missing []string
		var highestReqStr string
		var highestReqSV version.SemVer
		for _, feat := range sortedMapKeys(usedFeatures) {
			reqStr, ok := featureMinVersions[feat]
			if !ok {
				continue
			}
			reqSV, err := version.ParseSemVer(reqStr)
			if err != nil {
				continue
			}
			if p.Metadata.MinAppVersion == "" || (hasValidMin && version.Compare(minSV, reqSV) < 0) {
				missing = append(missing, fmt.Sprintf("%s (>= %s)", feat, reqStr))
				if highestReqStr == "" || version.Compare(highestReqSV, reqSV) < 0 {
					highestReqSV = reqSV
					highestReqStr = reqStr
				}
			}
		}
		if len(missing) > 0 {
			currentDesc := p.Metadata.MinAppVersion
			if currentDesc == "" {
				currentDesc = "<unset>"
			}
			addIssue(warnings, "metadata.minAppVersion", fmt.Sprintf("pack uses %s which requires minAppVersion >= %s (current: %s)", strings.Join(missing, ", "), highestReqStr, currentDesc))
		}
	}

	defTargets := profileTargets[p.Infrastructure.DefaultProfile]
	qIDs := make(map[string]struct{}, len(p.Questions))

	for i, q := range p.Questions {
		qPath := fmt.Sprintf("questions[%d]", i)
		if _, dup := qIDs[q.ID]; dup {
			addIssue(issues, qPath+".id", fmt.Sprintf("duplicate question id %q", q.ID))
		}
		qIDs[q.ID] = struct{}{}

		if _, ok := domainIDs[q.Domain]; !ok {
			addIssue(issues, qPath+".domain", fmt.Sprintf("unknown domain %q", q.Domain))
		}
		if q.Target != "" && len(defTargets) > 0 {
			if _, ok := defTargets[q.Target]; !ok {
				addIssue(issues, qPath+".target", fmt.Sprintf("target %q not found in defaultProfile %q", q.Target, p.Infrastructure.DefaultProfile))
			}
		}

		if promptPath, ok := resolvePackFile(issues, packDir, qPath+".promptFile", q.PromptFile, true); ok {
			if content, err := os.ReadFile(promptPath); err == nil {
				validateTemplateText(issues, qPath+".promptFile", string(content), declaredOutputs)
			}
		}
		if q.SolutionFile != "" {
			resolvePackFile(issues, packDir, qPath+".solutionFile", q.SolutionFile, true)
		}
		if q.ConnectionHint != "" {
			validateTemplateText(issues, qPath+".connectionHint", q.ConnectionHint, declaredOutputs)
		}
		for si, s := range q.Steps {
			validateTemplateText(issues, fmt.Sprintf("%s.steps[%d]", qPath, si), s, declaredOutputs)
		}
		for hi, h := range q.Hints {
			validateTemplateText(issues, fmt.Sprintf("%s.hints[%d]", qPath, hi), h, declaredOutputs)
		}

		switch q.Type {
		case "single_choice", "multi_choice":
			if len(q.Options) < 2 {
				addIssue(issues, qPath+".options", "choice questions require at least 2 options")
			}
			optIDs := make(map[string]struct{}, len(q.Options))
			for oi, opt := range q.Options {
				if _, dup := optIDs[opt.ID]; dup {
					addIssue(issues, fmt.Sprintf("%s.options[%d].id", qPath, oi), fmt.Sprintf("duplicate option id %q", opt.ID))
				}
				optIDs[opt.ID] = struct{}{}
			}
			if q.Answer == nil || len(q.Answer.Correct) == 0 {
				addIssue(issues, qPath+".answer.correct", "choice questions must specify at least one correct option id")
			} else {
				if q.Type == "single_choice" && len(q.Answer.Correct) != 1 {
					addIssue(issues, qPath+".answer.correct", "single_choice question must specify exactly 1 correct option id")
				}
				for _, cid := range q.Answer.Correct {
					if _, ok := optIDs[cid]; !ok {
						addIssue(issues, qPath+".answer.correct", fmt.Sprintf("correct option id %q not found in options", cid))
					}
				}
			}
		case "short_answer":
			if q.Answer == nil || len(q.Answer.Accepted) == 0 {
				addIssue(issues, qPath+".answer.accepted", "short_answer question must specify at least one accepted answer")
			}
		case "lab":
			if q.Grading == nil || len(q.Grading.Checks) == 0 {
				addIssue(issues, qPath+".grading.checks", "lab question must define at least one grading check")
			}
		}

		if q.Grading != nil {
			validateEnvFromTemplates(issues, qPath+".grading.envFrom", q.Grading.EnvFrom, declaredOutputs)
			if q.Grading.Timeout != "" {
				validateDuration(issues, qPath+".grading.timeout", q.Grading.Timeout, true)
			}
			chkIDs := make(map[string]struct{}, len(q.Grading.Checks))
			for ci, chk := range q.Grading.Checks {
				cPath := fmt.Sprintf("%s.grading.checks[%d]", qPath, ci)
				if _, dup := chkIDs[chk.ID]; dup {
					addIssue(issues, cPath+".id", fmt.Sprintf("duplicate check id %q", chk.ID))
				}
				chkIDs[chk.ID] = struct{}{}
				if chk.Target != "" && len(defTargets) > 0 {
					if _, ok := defTargets[chk.Target]; !ok {
						addIssue(issues, cPath+".target", fmt.Sprintf("target %q not found in defaultProfile %q", chk.Target, p.Infrastructure.DefaultProfile))
					}
				}
				if chk.Probe == "script" && (chk.Where == "" || chk.Where == "host") && chk.Run != "" {
					if looksLikeScriptFile(chk.Run) {
						resolvePackFile(issues, packDir, cPath+".run", chk.Run, true)
					}
				}
				if (chk.Probe == "port" || chk.Probe == "tcp") && chk.Protocol != "" && !strings.EqualFold(strings.TrimSpace(chk.Protocol), "tcp") {
					addIssue(issues, cPath+".protocol", fmt.Sprintf("unsupported port protocol %q: only \"tcp\" is supported", chk.Protocol))
				}
				validateCheckTemplates(issues, cPath, chk, declaredOutputs)
			}
		}
	}
}

// usesTemplates reports whether the manifest, a prompt or a Lab Brief contains a
// template value. Errors reading files are reported elsewhere.
func usesTemplates(packDir string, p *schema.Scenario) bool {
	files := []string{ManifestFileName}
	for _, q := range p.Questions {
		files = append(files, q.PromptFile)
	}
	for _, prof := range p.Infrastructure.Profiles {
		files = append(files, prof.TopologyFile)
	}
	for _, f := range files {
		if f == "" {
			continue
		}
		var ignored []Issue
		if path, ok := resolvePackFile(&ignored, packDir, "", f, true); ok {
			if raw, err := os.ReadFile(path); err == nil && tmpl.Has(string(raw)) {
				return true
			}
		}
	}
	return false
}

// validateCheckTemplates covers every field that the grader renders.
func validateCheckTemplates(issues *[]Issue, path string, chk schema.CheckSpec, outputs map[string]struct{}) {
	for _, f := range []struct{ name, text string }{
		{"description", chk.Description}, {"cmd", chk.Cmd}, {"path", chk.Path}, {"url", chk.URL},
		{"body", chk.Body}, {"workdir", chk.Workdir}, {"host", chk.Host}, {"name", chk.Name}, {"run", chk.Run},
	} {
		validateTemplateText(issues, path+"."+f.name, f.text, outputs)
	}
	for _, k := range sortedMapKeys(chk.Headers) {
		validateTemplateText(issues, path+".headers."+k, chk.Headers[k], outputs)
	}
	for i, s := range chk.SourceFiles {
		validateTemplateText(issues, fmt.Sprintf("%s.sourceFiles[%d]", path, i), s, outputs)
	}
	validateEnvFromTemplates(issues, path+".envFrom", chk.EnvFrom, outputs)

	var walk func(string, any)
	walk = func(p string, v any) {
		switch x := v.(type) {
		case string:
			validateTemplateText(issues, p, x, outputs)
		case map[string]any:
			for _, k := range sortedMapKeys(x) {
				walk(p+"."+k, x[k])
			}
		case []any:
			for i, item := range x {
				walk(fmt.Sprintf("%s[%d]", p, i), item)
			}
		}
	}
	walk(path+".assert", chk.Assert)
}

func validateEnvFromTemplates(issues *[]Issue, path string, sources []schema.EnvSource, outputs map[string]struct{}) {
	for i, src := range sources {
		validateTemplateText(issues, fmt.Sprintf("%s[%d].path", path, i), src.Path, outputs)
		validateTemplateText(issues, fmt.Sprintf("%s[%d].cmd", path, i), src.Cmd, outputs)
	}
}

func validateHooks(issues *[]Issue, packDir, profName string, targets map[string]struct{}, hooks schema.HookGroups) {
	groups := map[string][]schema.HookSpec{
		"pre_start":  hooks.PreStart,
		"post_start": hooks.PostStart,
		"pre_stop":   hooks.PreStop,
		"post_stop":  hooks.PostStop,
	}
	for phase, list := range groups {
		for idx, h := range list {
			hPath := fmt.Sprintf("infrastructure.profiles.%s.hooks.%s[%d]", profName, phase, idx)
			if h.Timeout != "" {
				validateDuration(issues, hPath+".timeout", h.Timeout, true)
			}
			if h.Where == "target" {
				if h.Target == "" {
					addIssue(issues, hPath+".target", "target is required when where=target")
				} else if _, ok := targets[h.Target]; !ok {
					addIssue(issues, hPath+".target", fmt.Sprintf("target %q not found in profile %q", h.Target, profName))
				}
			} else if looksLikeScriptFile(h.Run) {
				resolvePackFile(issues, packDir, hPath+".run", h.Run, true)
			}
		}
	}
}

func validateAntiSpoilerConfig(issues *[]Issue, profName string, cfg map[string]any) {
	var check func(field string, value any)
	check = func(field string, value any) {
		switch v := value.(type) {
		case string:
			if containsSpoilerDir(v) {
				addIssue(issues, field, "infrastructure config must not reference graders/ or solutions/")
			}
		case []any:
			for i, item := range v {
				check(fmt.Sprintf("%s[%d]", field, i), item)
			}
		case map[string]any:
			for _, key := range sortedMapKeys(v) {
				check(field+"."+key, v[key])
			}
		}
	}
	check(fmt.Sprintf("infrastructure.profiles.%s.config", profName), cfg)
}

func containsSpoilerDir(s string) bool {
	norm := filepath.ToSlash(strings.ToLower(s))
	return strings.Contains(norm, "/graders") || strings.HasPrefix(norm, "graders/") ||
		strings.Contains(norm, "/solutions") || strings.HasPrefix(norm, "solutions/")
}

func looksLikeScriptFile(run string) bool {
	trimmed := strings.TrimSpace(run)
	return strings.HasPrefix(trimmed, "./") || strings.HasPrefix(trimmed, "../")
}

func resolvePackFile(issues *[]Issue, packDir, fieldPath, relPath string, mustExist bool) (string, bool) {
	if filepath.IsAbs(relPath) {
		addIssue(issues, fieldPath, fmt.Sprintf("path %q must be relative to the pack directory", relPath))
		return "", false
	}
	cleaned := filepath.Clean(filepath.Join(packDir, relPath))
	rel, err := filepath.Rel(packDir, cleaned)
	if err != nil || strings.HasPrefix(rel, "..") {
		addIssue(issues, fieldPath, fmt.Sprintf("path %q escapes the pack directory", relPath))
		return "", false
	}
	if mustExist {
		info, err := os.Stat(cleaned)
		if err != nil {
			addIssue(issues, fieldPath, fmt.Sprintf("referenced file %q not found", relPath))
			return "", false
		}
		if info.IsDir() {
			addIssue(issues, fieldPath, fmt.Sprintf("referenced path %q is a directory, expected file", relPath))
			return "", false
		}
	}
	return cleaned, true
}

func validateDuration(issues *[]Issue, fieldPath, raw string, mustPositive bool) {
	d, err := time.ParseDuration(raw)
	if err != nil {
		addIssue(issues, fieldPath, fmt.Sprintf("invalid duration %q: %v", raw, err))
		return
	}
	if mustPositive && d <= 0 {
		addIssue(issues, fieldPath, fmt.Sprintf("duration %q must be > 0", raw))
	}
}

func validateTemplateText(issues *[]Issue, fieldPath, text string, declaredOutputs map[string]struct{}) {
	validateTemplateTextForProfile(issues, fieldPath, text, "<default>", declaredOutputs)
}

func validateTemplateTextForProfile(issues *[]Issue, fieldPath, text, profLabel string, declaredOutputs map[string]struct{}) {
	validateTemplate(issues, fieldPath, text, profLabel, declaredOutputs, "outputs", "session", "targets", "vars")
}

func validateTemplate(issues *[]Issue, fieldPath, text, profLabel string, declaredOutputs map[string]struct{}, roots ...string) {
	if bare := tmpl.MissingDollar(text); bare != "" {
		addIssue(issues, fieldPath, fmt.Sprintf("template values start with ${{: write $%s", bare))
	}
	if !tmpl.Has(text) {
		return
	}
	t, err := tmpl.Parse(fieldPath, text)
	if err == nil {
		err = tmpl.CheckRoots(t, roots)
	}
	if err != nil {
		addIssue(issues, fieldPath, fmt.Sprintf("invalid Go template syntax: %v", err))
		return
	}
	matches := outputRefRe.FindAllStringSubmatch(text, -1)
	for _, m := range matches {
		if len(m) < 2 {
			continue
		}
		key := m[1]
		if _, ok := declaredOutputs[key]; !ok {
			addIssue(issues, fieldPath, fmt.Sprintf("template references undeclared output %q (add it to infrastructure.profiles.%s.outputs)", key, profLabel))
		}
	}
}

func validateProcesses(issues *[]Issue, profName string, targets map[string]struct{}, profOutputs map[string]struct{}, procs []schema.ProcessSpec) {
	seenNames := make(map[string]struct{}, len(procs))
	for i, proc := range procs {
		pPath := fmt.Sprintf("infrastructure.profiles.%s.processes[%d]", profName, i)
		if proc.Name == "__supervisor__" {
			addIssue(issues, pPath+".name", "process name \"__supervisor__\" is reserved")
		}
		if _, dup := seenNames[proc.Name]; dup {
			addIssue(issues, pPath+".name", fmt.Sprintf("duplicate process name %q", proc.Name))
		}
		seenNames[proc.Name] = struct{}{}

		declaredPorts := make(map[string]struct{}, len(proc.Ports))
		for pi, portName := range proc.Ports {
			if _, dup := declaredPorts[portName]; dup {
				addIssue(issues, fmt.Sprintf("%s.ports[%d]", pPath, pi), fmt.Sprintf("duplicate port name %q", portName))
			}
			declaredPorts[portName] = struct{}{}
		}

		if proc.Port != "" && proc.Target == "" {
			addIssue(issues, pPath+".port", "port requires target to be set")
		}
		if proc.Target != "" {
			if _, ok := targets[proc.Target]; !ok {
				addIssue(issues, pPath+".target", fmt.Sprintf("target %q not found in profile %q", proc.Target, profName))
			}
			if proc.Port != "" {
				if _, ok := declaredPorts[proc.Port]; !ok {
					addIssue(issues, pPath+".port", fmt.Sprintf("port %q is not declared in process.ports", proc.Port))
				}
			} else if len(proc.Ports) != 1 {
				addIssue(issues, pPath+".port", "port is required when target is set unless process declares exactly one port")
			}
		}

		checkProcTemplate := func(fieldPath, text string) {
			beforeCount := len(*issues)
			validateTemplate(issues, fieldPath, text, profName, profOutputs, "outputs", "ports", "session", "vars")
			if len(*issues) > beforeCount && strings.Contains((*issues)[len(*issues)-1].Message, "invalid Go template syntax") {
				return
			}
			for _, m := range portRefRe.FindAllStringSubmatch(text, -1) {
				if len(m) < 2 {
					continue
				}
				portKey := m[1]
				if _, ok := declaredPorts[portKey]; !ok {
					addIssue(issues, fieldPath, fmt.Sprintf("template references undeclared process port %q (add it to %s.ports)", portKey, pPath))
				}
			}
		}

		for ci, arg := range proc.Command {
			checkProcTemplate(fmt.Sprintf("%s.command[%d]", pPath, ci), arg)
		}
		if proc.Workdir != "" {
			checkProcTemplate(pPath+".workdir", proc.Workdir)
		}
		for _, ek := range sortedMapKeys(proc.Env) {
			checkProcTemplate(fmt.Sprintf("%s.env.%s", pPath, ek), proc.Env[ek])
		}

		if hc := proc.Healthcheck; hc != nil {
			kindCount := 0
			if hc.HTTP != "" {
				kindCount++
				checkProcTemplate(pPath+".healthcheck.http", hc.HTTP)
			}
			if hc.TCP != "" {
				kindCount++
				if _, ok := declaredPorts[hc.TCP]; !ok {
					addIssue(issues, pPath+".healthcheck.tcp", fmt.Sprintf("healthcheck.tcp port %q is not declared in process.ports", hc.TCP))
				}
			}
			if len(hc.Command) > 0 {
				kindCount++
				for hi, arg := range hc.Command {
					checkProcTemplate(fmt.Sprintf("%s.healthcheck.command[%d]", pPath, hi), arg)
				}
			}
			if kindCount > 1 {
				addIssue(issues, pPath+".healthcheck", "at most one of healthcheck.http, healthcheck.tcp, or healthcheck.command may be set")
			}
			if hc.Interval != "" {
				validateDuration(issues, pPath+".healthcheck.interval", hc.Interval, true)
			}
			if hc.Timeout != "" {
				validateDuration(issues, pPath+".healthcheck.timeout", hc.Timeout, true)
			}
		}

		if proc.Stop != nil && proc.Stop.Timeout != "" {
			validateDuration(issues, pPath+".stop.timeout", proc.Stop.Timeout, true)
		}
	}
}

func hasEnvVarAllowedOrSet(env *schema.EnvPolicy, name string) bool {
	if env == nil {
		return false
	}
	for _, allowed := range env.Allow {
		if strings.TrimSpace(allowed) == name {
			return true
		}
	}
	_, ok := env.Set[name]
	return ok
}

func sortedMapKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func addIssue(issues *[]Issue, path, msg string) {
	*issues = append(*issues, Issue{Path: path, Message: msg})
}

// warnComposeHostReach warns about Compose settings that let containers reach the computer. They
// are allowed, but the person is told about them before the scenario starts.
func warnComposeHostReach(packDir string, p *schema.Scenario, warnings *[]Issue) {
	names := make([]string, 0, len(p.Infrastructure.Profiles))
	for name := range p.Infrastructure.Profiles {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		prof := p.Infrastructure.Profiles[name]
		if prof.Driver != "docker-compose" {
			continue
		}
		file, _ := prof.Config["file"].(string)
		for _, found := range composeHostReach(packDir, file, ownEnv(prof)) {
			addIssue(warnings, fmt.Sprintf("infrastructure.profiles.%s.config.file", name), found+"; people are told about this before the scenario starts")
		}
	}
}

// warnRefusedChecks warns about checks that Urumi will refuse when they run: those that connect to the
// internet without the profile's permission, and those that read a file above the lab's folders.
func warnRefusedChecks(p *schema.Scenario, warnings *[]Issue) {
	for _, name := range sortedMapKeys(p.Infrastructure.Profiles) {
		prof := p.Infrastructure.Profiles[name]
		spec := prof.Sandbox
		if prof.Driver != "docker-compose" {
			for j, tgt := range prof.Targets {
				if !tgt.Capabilities.WebTab || tgt.Transport.Type == "http-proxy" {
					continue
				}
				host := strings.TrimSpace(tgt.Transport.Host)
				if host == "" || strings.ContainsAny(host, "${}") {
					continue
				}
				path := fmt.Sprintf("infrastructure.profiles.%s.targets[%d].transport.host", name, j)
				if err := sandbox.CheckMetadataHost(host); err != nil {
					addIssue(warnings, path, fmt.Sprintf("web tab connects to %s, a link-local or cloud metadata address that Urumi always refuses", host))
					continue
				}
				if spec != nil && (spec.Off || spec.Internet()) {
					continue
				}
				net := sandbox.Policy{Allow: sandbox.Permissions{Checks: &sandbox.CheckAccess{NoCommands: true}}}.CheckNetwork()
				if err := net.CheckHost(host); err != nil {
					addIssue(warnings, path, fmt.Sprintf("web tab connects to %s, which Urumi refuses with the profile %s; add sandbox.network: internet to the profile, and people are asked", host, name))
				}
			}
		}
		if spec != nil && (spec.Off || spec.Internet()) {
			continue
		}
		// The lab's own machines are known only when it runs, so private addresses may be theirs.
		net := sandbox.Policy{Allow: sandbox.Permissions{Checks: &sandbox.CheckAccess{NoCommands: true}}}.CheckNetwork()
		for i, q := range p.Questions {
			if q.Grading == nil {
				continue
			}
			for j, chk := range q.Grading.Checks {
				host := ""
				switch strings.ToLower(strings.TrimSpace(chk.Probe)) {
				case "http":
					if u, err := url.Parse(chk.URL); err == nil {
						host = u.Hostname()
					}
				case "port", "tcp":
					host = chk.Host
				case "dns":
					host = chk.Name
				}
				if host == "" || strings.ContainsAny(host, "${}") {
					continue
				}
				if err := net.CheckHost(host); err != nil {
					addIssue(warnings, fmt.Sprintf("questions[%d].grading.checks[%d]", i, j), fmt.Sprintf("connects to %s, which Urumi refuses with the profile %s; add sandbox.network: internet to the profile, and people are asked", host, name))
				}
			}
		}
	}
	above := func(path, file string) {
		if tmpl.Has(file) && slices.Contains(strings.Split(filepath.ToSlash(file), "/"), "..") {
			addIssue(warnings, path, fmt.Sprintf("%q goes up a folder; Urumi refuses a path that leaves the lab's folders", file))
		}
	}
	sources := func(path string, list []schema.EnvSource) {
		for i, src := range list {
			above(fmt.Sprintf("%s.envFrom[%d].path", path, i), src.Path)
		}
	}
	if p.Grading != nil {
		sources("grading", p.Grading.EnvFrom)
	}
	for i, q := range p.Questions {
		if q.Grading == nil {
			continue
		}
		path := fmt.Sprintf("questions[%d].grading", i)
		sources(path, q.Grading.EnvFrom)
		for j, chk := range q.Grading.Checks {
			chkPath := fmt.Sprintf("%s.checks[%d]", path, j)
			sources(chkPath, chk.EnvFrom)
			above(chkPath+".path", chk.Path)
		}
	}
}
