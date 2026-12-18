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

// HostItem is one thing an exam does on the person's computer, written for them to read before
// they agree to run it.
type HostItem struct {
	// Kind groups items: "commands", "files", "env", "containers", "terminal" or "editor".
	Kind string `json:"kind"`
	// Text is one plain sentence.
	Text string `json:"text"`
	// Details lists the commands, files or settings, if any.
	Details []string `json:"details,omitempty"`
	// Warning marks items that can expose the person's files or secrets.
	Warning bool `json:"warning,omitempty"`
}

// maxDetail limits how much of one command is shown.
const maxDetail = 120

// HostAccess lists what the exam does on the person's computer with the given profile. It reads
// exam.yaml and the Compose file; it runs nothing. An empty list means the exam only runs in
// containers or machines and reaches nothing on the computer that it can name.
func HostAccess(packDir string, p *schema.ExamPack, profileName string) []HostItem {
	if p == nil {
		return nil
	}
	if profileName == "" {
		profileName = p.Infrastructure.DefaultProfile
	}
	prof, ok := p.Infrastructure.Profiles[profileName]
	if !ok {
		return nil
	}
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
	add := func(it HostItem) {
		if it.Kind == "commands" || it.Kind == "terminal" {
			runsCommands = true
		}
		items = append(items, it)
	}

	switch prof.Driver {
	case "exec":
		var scripts []string
		for _, key := range []string{"up", "targets", "status", "down"} {
			if s, _ := prof.Config[key].(string); strings.TrimSpace(s) != "" {
				scripts = append(scripts, key+": "+short(s))
			}
		}
		add(HostItem{Kind: "commands", Text: "Builds and removes the lab with scripts that run on your computer as you.", Details: scripts, Warning: true})
	case "terraform":
		add(HostItem{Kind: "commands", Text: "Runs Terraform or OpenTofu on your computer as you. Its providers, and any local-exec commands, run as you too.", Warning: true})
	case "docker-compose":
		if file, _ := prof.Config["file"].(string); file != "" {
			if found := composeHostReach(packDir, file); len(found) > 0 {
				add(HostItem{Kind: "containers", Text: "Its containers can reach parts of your computer:", Details: found, Warning: true})
			}
		}
	}

	for _, t := range prof.Targets {
		if !isHost(t.ID) {
			continue
		}
		if t.Capabilities.Terminal {
			add(HostItem{Kind: "terminal", Text: fmt.Sprintf("Opens a terminal on your computer as you (%s).", labelOf(t))})
		}
		if t.Capabilities.Editor != nil && t.Capabilities.Editor.Enabled {
			add(HostItem{Kind: "editor", Text: "The editor can change files on your computer in " + readable(t.Capabilities.Editor.RootPath) + "."})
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
		add(HostItem{Kind: "commands", Text: "Runs commands on your computer as you, before and after the lab:", Details: hooks, Warning: true})
	}

	var procs []string
	for _, pr := range prof.Processes {
		if pr.Target != "" && !isHost(pr.Target) {
			continue
		}
		procs = append(procs, pr.Name+": "+short(strings.Join(pr.Command, " ")))
	}
	if len(procs) > 0 {
		add(HostItem{Kind: "commands", Text: "Keeps programs running on your computer as you while the lab is open:", Details: procs, Warning: true})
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
		add(HostItem{Kind: "commands", Text: "Grading runs commands on your computer as you:", Details: checkCmds, Warning: true})
	}
	if len(credCmds) > 0 {
		add(HostItem{Kind: "commands", Text: "Runs commands on your computer to get values for grading:", Details: credCmds, Warning: true})
	}
	if files = uniq(files); len(files) > 0 {
		add(HostItem{Kind: "files", Text: "Reads these files on your computer:", Details: files, Warning: true})
	}
	if envNames = uniq(envNames); len(envNames) > 0 {
		add(HostItem{Kind: "env", Text: "Reads these environment variables from your computer:", Details: envNames, Warning: true})
	}

	if runsCommands {
		if prof.Env != nil && prof.Env.Inherit == "allowlist" {
			allow := uniq(append([]string(nil), prof.Env.Allow...))
			add(HostItem{Kind: "env", Text: "Commands on your computer see only these of your environment variables:", Details: allow})
		} else {
			add(HostItem{Kind: "env", Text: "Commands on your computer see all your environment variables, which can include passwords and tokens.", Warning: true})
		}
	}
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

// composeHostReach lists Compose settings that give containers a way into the computer: folders
// from outside the pack, Docker's socket, privileged mode, the host's network or processes, extra
// capabilities and devices. Folders inside the pack are fine, because the person can read them.
func composeHostReach(packDir, file string) []string {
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
		return []string{"The Compose file could not be read, so Urumi cannot tell what it reaches."}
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

	var found []string
	note := func(format string, args ...any) { found = append(found, fmt.Sprintf(format, args...)) }

	names := make([]string, 0, len(doc.Services))
	for n := range doc.Services {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, name := range names {
		svc := doc.Services[name]
		if b, _ := svc["privileged"].(bool); b {
			note("%s: runs privileged, so it can take over Docker and often the computer", name)
		}
		for _, key := range []string{"network_mode", "pid", "ipc", "userns_mode", "uts", "cgroup"} {
			if v, _ := svc[key].(string); v == "host" {
				note("%s: uses the computer's %s (%s: host)", name, map[string]string{"network_mode": "network", "pid": "processes", "ipc": "shared memory", "userns_mode": "users", "uts": "host name", "cgroup": "control groups"}[key], key)
			}
		}
		if caps := strList(svc["cap_add"]); len(caps) > 0 {
			note("%s: adds capabilities %s", name, strings.Join(caps, ", "))
		}
		if devs := strList(svc["devices"]); len(devs) > 0 {
			note("%s: uses devices %s", name, strings.Join(devs, ", "))
		}
		for _, opt := range strList(svc["security_opt"]) {
			if strings.Contains(opt, "unconfined") {
				note("%s: turns off a protection (%s)", name, opt)
			}
		}
		for _, src := range bindSources(svc["volumes"]) {
			switch {
			case isSocket(src):
				note("%s: uses Docker's socket (%s), so it can control Docker and often the computer", name, src)
			case outside(src):
				note("%s: mounts %s from your computer", name, src)
			}
		}
		for _, src := range strList(svc["env_file"]) {
			if outside(src) {
				note("%s: reads environment file %s from your computer", name, src)
			}
		}
		if m, ok := svc["env_file"].([]any); ok {
			for _, e := range m {
				if em, ok := e.(map[string]any); ok {
					if p, _ := em["path"].(string); p != "" && outside(p) {
						note("%s: reads environment file %s from your computer", name, p)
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
				note("%s %s: reads %s from your computer", kind.name, k, f)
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
				note("volume %s: is %s on your computer", k, dev)
			}
		}
	}
	if len(doc.Include) > 0 {
		note("includes other Compose files, which Urumi does not check")
	}
	return slices.Compact(found)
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
