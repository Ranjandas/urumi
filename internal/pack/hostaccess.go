package pack

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/Ranjandas/urumi/pkg/schema"
)

// Areas group what a scenario does on the computer by the boundary it crosses.
const (
	AreaPrograms = "programs" // commands that run as the person
	AreaFiles    = "files"    // files and folders it reads or changes
	AreaEnv      = "env"      // environment variables, which often hold tokens
	AreaNetwork  = "network"  // connections from the computer
	AreaSystem   = "system"   // Docker and operating system access from containers
)

// Areas lists the areas in the order they are shown, with their titles.
var Areas = []struct{ ID, Title string }{
	{AreaPrograms, "Programs"},
	{AreaFiles, "Files"},
	{AreaEnv, "Environment variables"},
	{AreaNetwork, "Network"},
	{AreaSystem, "Docker and system"},
}

// Levels say how much an item can expose.
const (
	LevelHigh    = "high"    // can expose the person's files, secrets or computer
	LevelCaution = "caution" // runs as the person, but within the lab
	LevelInfo    = "info"    // a limit, or something harmless worth knowing
)

// HostItem is one thing a scenario does on the person's computer, written for them to read before
// they agree to run it.
type HostItem struct {
	// Area is the boundary it crosses: programs, files, env, network or system.
	Area string `json:"area"`
	// Level is high, caution or info.
	Level string `json:"level"`
	// Text is one plain sentence.
	Text string `json:"text"`
	// Details lists the commands, files or settings, if any.
	Details []string `json:"details,omitempty"`
	// ask is what a high-risk item asks for, in a few words, for the sentence that sums the scenario up.
	ask string
}

// maxDetail limits how much of one command is shown.
const maxDetail = 120

// hostItems lists what the profile does on the person's computer that urumi.yaml and the Compose file
// name, and whether it runs commands there. What the sandbox lets those commands reach is added by
// Review.
func hostItems(packDir string, p *schema.Scenario, prof schema.ProfileSpec) ([]HostItem, bool) {
	isHost := func(targetID string) bool {
		if targetID == "" {
			return true
		}
		for _, t := range prof.Targets {
			if t.ID == targetID {
				return t.Transport.Type == "" || t.Transport.Type == "local-pty"
			}
		}
		return false
	}

	var items []HostItem
	runsCommands := false
	add := func(area, level, text string, details ...string) {
		if area == AreaPrograms {
			runsCommands = true
		}
		items = append(items, HostItem{Area: area, Level: level, Text: text, Details: details})
	}

	switch prof.Driver {
	case "exec":
		var scripts []string
		for _, key := range []string{"up", "targets", "status", "down"} {
			if s, _ := prof.Config[key].(string); strings.TrimSpace(s) != "" {
				scripts = append(scripts, key+": "+short(s))
			}
		}
		add(AreaPrograms, LevelCaution, "Builds and removes the lab with scripts that run as you.", scripts...)
	case "terraform":
		add(AreaPrograms, LevelCaution, "Builds and removes the lab with Terraform or OpenTofu. Its providers and any local-exec commands run on your computer too.")
	case "docker-compose":
		if file, _ := prof.Config["file"].(string); file != "" {
			items = append(items, composeHostItems(packDir, file)...)
		}
	}

	for _, t := range prof.Targets {
		if !isHost(t.ID) {
			continue
		}
		if t.Capabilities.Terminal {
			add(AreaPrograms, LevelCaution, fmt.Sprintf("Opens a terminal as you (%s).", labelOf(t)))
		}
		if t.Capabilities.Editor != nil && t.Capabilities.Editor.Enabled {
			add(AreaFiles, LevelCaution, "The editor can change files in the lab's folder.", readable(t.Capabilities.Editor.RootPath))
		}
	}

	var hooks []string
	for _, g := range []struct {
		phase string
		list  []schema.HookSpec
	}{{"before start", prof.Hooks.PreStart}, {"after start", prof.Hooks.PostStart}, {"before stop", prof.Hooks.PreStop}, {"after stop", prof.Hooks.PostStop}} {
		for _, h := range g.list {
			if h.Where == "target" && !isHost(h.Target) {
				continue
			}
			hooks = append(hooks, fmt.Sprintf("%s, %s: %s", g.phase, h.Name, short(h.Run)))
		}
	}
	if len(hooks) > 0 {
		add(AreaPrograms, LevelCaution, "Runs commands as you, before and after the lab.", hooks...)
	}

	var procs []string
	for _, pr := range prof.Processes {
		if pr.Target != "" && !isHost(pr.Target) {
			continue
		}
		procs = append(procs, pr.Name+": "+short(strings.Join(pr.Command, " ")))
	}
	if len(procs) > 0 {
		add(AreaPrograms, LevelCaution, "Keeps programs running as you while the lab is open.", procs...)
	}

	var checkCmds, files, envNames, credCmds []string
	addEnvFrom := func(where string, sources []schema.EnvSource) {
		for _, src := range sources {
			if src.Where != "host" && !isHost(src.Target) {
				continue
			}
			switch src.Type {
			case "host_env":
				envNames = append(envNames, src.Names...)
			case "command":
				credCmds = append(credCmds, where+": "+short(src.Cmd))
			default:
				if src.Path != "" {
					files = append(files, readable(src.Path))
				}
			}
		}
	}
	if p.Grading != nil {
		addEnvFrom("all questions", p.Grading.EnvFrom)
	}
	for _, q := range p.Questions {
		if q.Grading == nil {
			continue
		}
		addEnvFrom(q.ID, q.Grading.EnvFrom)
		for _, chk := range q.Grading.Checks {
			target := chk.Target
			if target == "" {
				target = q.Target
			}
			addEnvFrom(q.ID, chk.EnvFrom)
			if chk.Where != "host" && !isHost(target) {
				continue
			}
			switch chk.Probe {
			case "file":
				files = append(files, readable(chk.Path))
			case "env":
				envNames = append(envNames, chk.Name)
			case "http", "port", "tcp", "dns":
				// These connect from Urumi; they run nothing on the computer.
			case "command":
				checkCmds = append(checkCmds, q.ID+": "+short(chk.Cmd))
			case "script":
				checkCmds = append(checkCmds, q.ID+": "+short(chk.Run))
			default:
				checkCmds = append(checkCmds, fmt.Sprintf("%s: %s check", q.ID, chk.Probe))
			}
		}
	}
	if len(checkCmds) > 0 {
		add(AreaPrograms, LevelCaution, "Grading runs commands as you.", checkCmds...)
	}
	if len(credCmds) > 0 {
		add(AreaPrograms, LevelHigh, "Runs commands as you to get values for grading, such as tokens.", credCmds...)
		items[len(items)-1].ask = "run commands to get values for grading"
	}
	if files = uniq(files); len(files) > 0 {
		var inLab, elsewhere []string
		for _, f := range files {
			if strings.HasPrefix(f, "<") {
				inLab = append(inLab, f)
			} else {
				elsewhere = append(elsewhere, f)
			}
		}
		if len(elsewhere) > 0 {
			add(AreaFiles, LevelHigh, "Reads files outside the lab's folders.", elsewhere...)
			items[len(items)-1].ask = "read files outside the lab to grade it"
		}
		if len(inLab) > 0 {
			add(AreaFiles, LevelCaution, "Reads files in the lab's folders.", inLab...)
		}
	}
	if envNames = uniq(envNames); len(envNames) > 0 {
		add(AreaEnv, LevelHigh, "Reads these environment variables.", envNames...)
		items[len(items)-1].ask = "read some of your environment variables"
	}

	return items, runsCommands
}

// SortHostItems orders items by area, as in Areas, and puts the riskiest first within an area.
func SortHostItems(items []HostItem) []HostItem {
	areaRank := map[string]int{}
	for i, a := range Areas {
		areaRank[a.ID] = i
	}
	slices.SortStableFunc(items, func(a, b HostItem) int {
		if d := areaRank[a.Area] - areaRank[b.Area]; d != 0 {
			return d
		}
		return levelRank[a.Level] - levelRank[b.Level]
	})
	return items
}

func labelOf(t schema.TargetSpec) string {
	if t.Label != "" {
		return t.Label
	}
	return t.ID
}

// templateRef matches a template such as ${{ .session.workspace }}.
var templateRef = regexp.MustCompile(`\$\{\{\s*\.([A-Za-z0-9_.]+)\s*\}\}`)

// readable shows templates as <session.workspace>, which is easier to read in a question.
func readable(s string) string {
	return templateRef.ReplaceAllString(s, "<$1>")
}

func short(s string) string {
	s = readable(strings.Join(strings.Fields(s), " "))
	if len(s) > maxDetail {
		return s[:maxDetail-1] + "…"
	}
	return s
}

func uniq(in []string) []string {
	out := in[:0]
	seen := map[string]bool{}
	for _, s := range in {
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

// composeHostItems groups composeHostReach's findings by area for the trust question.
func composeHostItems(packDir, file string) []HostItem {
	var system, files, network, env []string
	for _, f := range composeHostFindings(packDir, file) {
		switch f.area {
		case AreaFiles:
			files = append(files, f.text)
		case AreaEnv:
			env = append(env, f.text)
		case AreaNetwork:
			network = append(network, f.text)
		default:
			system = append(system, f.text)
		}
	}
	var items []HostItem
	if len(system) > 0 {
		items = append(items, HostItem{Area: AreaSystem, Level: LevelHigh, Text: "Containers get extra access to Docker or your computer.", Details: system, ask: "give its containers extra access to Docker or your computer"})
	}
	if len(files) > 0 {
		items = append(items, HostItem{Area: AreaFiles, Level: LevelHigh, Text: "Containers can use files and folders from your computer.", Details: files, ask: "let its containers use files from your computer"})
	}
	if len(env) > 0 {
		items = append(items, HostItem{Area: AreaEnv, Level: LevelHigh, Text: "Containers get your environment variables as secrets.", Details: env, ask: "give its containers your environment variables"})
	}
	if len(network) > 0 {
		items = append(items, HostItem{Area: AreaNetwork, Level: LevelHigh, Text: "A container shares your computer's network.", Details: network, ask: "let a container share your computer's network"})
	}
	return items
}

type composeFinding struct{ area, text string }

// composeHostReach lists Compose settings, as text, for pack validate.
func composeHostReach(packDir, file string) []string {
	var out []string
	for _, f := range composeHostFindings(packDir, file) {
		out = append(out, f.text)
	}
	return out
}

// composeHostFindings lists Compose settings that give containers a way into the computer: folders
// from outside the pack, Docker's socket, privileged mode, the host's network or processes, extra
// capabilities and devices, image builds that take files or the SSH agent from the computer, and
// secrets from environment variables. Folders inside the pack are fine, because the person can read them.
func composeHostFindings(packDir, file string) []composeFinding {
	absPack, err := filepath.Abs(packDir)
	if err != nil {
		return nil
	}
	composePath := filepath.Join(absPack, file)
	raw, err := os.ReadFile(composePath)
	if err != nil {
		return nil
	}
	var doc struct {
		Services map[string]map[string]any `yaml:"services"`
		Volumes  map[string]map[string]any `yaml:"volumes"`
		Secrets  map[string]map[string]any `yaml:"secrets"`
		Configs  map[string]map[string]any `yaml:"configs"`
		Include  []any                     `yaml:"include"`
	}
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return []composeFinding{{AreaSystem, "The Compose file could not be read, so Urumi cannot tell what it reaches."}}
	}
	base := filepath.Dir(composePath)
	outside := func(src string) bool {
		if strings.ContainsAny(src, "$~") {
			return true
		}
		if !filepath.IsAbs(src) {
			src = filepath.Join(base, src)
		}
		rel, err := filepath.Rel(absPack, filepath.Clean(src))
		return err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator))
	}
	isSocket := func(src string) bool { return strings.HasSuffix(src, "docker.sock") }

	var found []composeFinding
	note := func(area, format string, args ...any) {
		found = append(found, composeFinding{area, fmt.Sprintf(format, args...)})
	}

	names := make([]string, 0, len(doc.Services))
	for n := range doc.Services {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, name := range names {
		svc := doc.Services[name]
		if b, _ := svc["privileged"].(bool); b {
			note(AreaSystem, "%s: runs privileged, so it can take over Docker and often the computer", name)
		}
		for _, key := range []string{"network_mode", "pid", "ipc", "userns_mode", "uts", "cgroup"} {
			if v, _ := svc[key].(string); v == "host" {
				note(areaOfNamespace(key), "%s: uses the computer's %s (%s: host)", name, map[string]string{"network_mode": "network", "pid": "processes", "ipc": "shared memory", "userns_mode": "users", "uts": "host name", "cgroup": "control groups"}[key], key)
			}
		}
		if caps := strList(svc["cap_add"]); len(caps) > 0 {
			note(AreaSystem, "%s: adds capabilities %s", name, strings.Join(caps, ", "))
		}
		if devs := strList(svc["devices"]); len(devs) > 0 {
			note(AreaSystem, "%s: uses devices %s", name, strings.Join(devs, ", "))
		}
		for _, opt := range strList(svc["security_opt"]) {
			if strings.Contains(opt, "unconfined") {
				note(AreaSystem, "%s: turns off a protection (%s)", name, opt)
			}
		}
		for _, src := range bindSources(svc["volumes"]) {
			switch {
			case isSocket(src):
				note(AreaSystem, "%s: uses Docker's socket (%s), so it can control Docker and often the computer", name, src)
			case outside(src):
				note(AreaFiles, "%s: mounts %s from your computer", name, src)
			}
		}
		for _, src := range strList(svc["env_file"]) {
			if outside(src) {
				note(AreaFiles, "%s: reads environment file %s from your computer", name, src)
			}
		}
		if ext, ok := svc["extends"].(map[string]any); ok {
			if f, _ := ext["file"].(string); f != "" && outside(f) {
				note(AreaFiles, "%s: extends %s from your computer, which Urumi does not check", name, f)
			}
		}
		buildFindings(name, svc["build"], base, outside, note)
		if m, ok := svc["env_file"].([]any); ok {
			for _, e := range m {
				if em, ok := e.(map[string]any); ok {
					if p, _ := em["path"].(string); p != "" && outside(p) {
						note(AreaFiles, "%s: reads environment file %s from your computer", name, p)
					}
				}
			}
		}
	}
	for _, kind := range []struct {
		name string
		m    map[string]map[string]any
	}{{"secret", doc.Secrets}, {"config", doc.Configs}} {
		keys := make([]string, 0, len(kind.m))
		for k := range kind.m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if f, _ := kind.m[k]["file"].(string); f != "" && outside(f) {
				note(AreaFiles, "%s %s: reads %s from your computer", kind.name, k, f)
			}
			if v, _ := kind.m[k]["environment"].(string); v != "" {
				note(AreaEnv, "%s %s: reads your environment variable %s", kind.name, k, v)
			}
		}
	}
	volNames := make([]string, 0, len(doc.Volumes))
	for k := range doc.Volumes {
		volNames = append(volNames, k)
	}
	sort.Strings(volNames)
	for _, k := range volNames {
		if opts, ok := doc.Volumes[k]["driver_opts"].(map[string]any); ok {
			if dev, _ := opts["device"].(string); dev != "" && outside(dev) {
				note(AreaFiles, "volume %s: is %s on your computer", k, dev)
			}
		}
	}
	if len(doc.Include) > 0 {
		note(AreaSystem, "includes other Compose files, which Urumi does not check")
	}
	return slices.Compact(found)
}

// buildFindings lists what an image build takes from the computer: a build folder or extra folders
// outside the pack, which Docker copies into the build, a Dockerfile from elsewhere, and the SSH agent or
// keys. A build folder given as a URL, such as a Git repository, is downloaded instead.
func buildFindings(name string, build any, base string, outside func(string) bool, note func(area, format string, args ...any)) {
	local := func(src string) bool {
		return src != "" && !strings.Contains(src, "://") && !strings.HasPrefix(src, "git@")
	}
	context := "."
	var b map[string]any
	switch t := build.(type) {
	case string:
		context = t
	case map[string]any:
		b = t
		if c, _ := t["context"].(string); c != "" {
			context = c
		}
	default:
		return
	}
	if local(context) && outside(context) {
		note(AreaFiles, "%s: builds its image from %s on your computer, which Docker copies into the build", name, context)
	}
	if b == nil {
		return
	}
	if df, _ := b["dockerfile"].(string); df != "" && local(context) && filepath.IsAbs(df) && outside(df) {
		note(AreaFiles, "%s: builds with the Dockerfile %s from your computer", name, df)
	}
	var extra []string
	switch t := b["additional_contexts"].(type) {
	case map[string]any:
		for _, v := range t {
			if s, ok := v.(string); ok {
				extra = append(extra, s)
			}
		}
	case []any:
		for _, s := range strList(t) {
			if _, v, ok := strings.Cut(s, "="); ok {
				extra = append(extra, v)
			}
		}
	}
	sort.Strings(extra)
	for _, src := range extra {
		if local(src) && !strings.HasPrefix(src, "service:") && outside(src) {
			note(AreaFiles, "%s: copies %s from your computer into its image build", name, src)
		}
	}
	if ssh := b["ssh"]; ssh != nil {
		if s, ok := ssh.([]any); !ok || len(s) > 0 {
			note(AreaSystem, "%s: passes your SSH agent or keys into its image build", name)
		}
	}
}

func areaOfNamespace(key string) string {
	if key == "network_mode" {
		return AreaNetwork
	}
	return AreaSystem
}

// bindSources returns the host side of each bind mount in a service's volumes.
func bindSources(v any) []string {
	list, _ := v.([]any)
	var out []string
	for _, item := range list {
		switch m := item.(type) {
		case string:
			src, _, ok := strings.Cut(m, ":")
			if !ok {
				continue // an anonymous volume
			}
			if strings.HasPrefix(src, ".") || strings.HasPrefix(src, "/") || strings.ContainsAny(src, "$~") {
				out = append(out, src)
			}
		case map[string]any:
			if t, _ := m["type"].(string); t == "bind" {
				if src, _ := m["source"].(string); src != "" {
					out = append(out, src)
				}
			}
		}
	}
	return out
}

func strList(v any) []string {
	switch t := v.(type) {
	case string:
		return []string{t}
	case []any:
		out := make([]string, 0, len(t))
		for _, x := range t {
			if s, ok := x.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}
