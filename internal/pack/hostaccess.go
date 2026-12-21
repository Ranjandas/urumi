package pack

import (
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/Ranjandas/urumi/internal/sandbox"
	"github.com/Ranjandas/urumi/internal/tmpl"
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
	// keys are Details in full, for the record of what the person agreed to. Nil means Details are full.
	keys []string
}

// hostUse is what a profile does on the person's computer.
type hostUse struct {
	items []HostItem
	// runsCommands says whether anything runs there.
	runsCommands bool
	// checks is what the checks that Urumi makes itself read, for the session to keep.
	checks sandbox.CheckAccess
	// labFiles says whether such checks also read paths that Urumi keeps inside the lab's folders.
	labFiles bool
	// dests are where such checks connect.
	dests []string
	// credentials says whether grading runs commands to get values.
	credentials bool
	// remote says whether part of the lab runs somewhere else than on the computer: a container or machine.
	remote bool
}

// maxDetail limits how much of one command is shown.
const maxDetail = 120

// hostItems lists what the profile does on the person's computer that urumi.yaml and the Compose file
// name, and whether it runs commands there. What the sandbox lets those commands reach is added by
// Review.
func hostItems(packDir string, p *schema.Scenario, prof schema.ProfileSpec) hostUse {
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
	use := hostUse{remote: prof.Driver == "docker-compose"}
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
			items = append(items, composeHostItems(packDir, file, ownEnv(prof))...)
		}
	}

	for _, t := range prof.Targets {
		if !isHost(t.ID) {
			use.remote = true
			continue
		}
		if t.Capabilities.Terminal {
			add(AreaPrograms, LevelCaution, fmt.Sprintf("Opens a terminal as you (%s).", labelOf(t)))
		}
		if t.Capabilities.Editor != nil && t.Capabilities.Editor.Enabled {
			if root := t.Capabilities.Editor.RootPath; root == "" || tmpl.Has(root) {
				add(AreaFiles, LevelCaution, "The editor can change files in the lab's folder.", readable(root))
			} else {
				add(AreaFiles, LevelHigh, "The editor can change files in this folder of your computer.", root)
				items[len(items)-1].ask = "let its editor change files in " + root
			}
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

	var checkCmds, labFiles, files, envNames, credCmds, credKeys []string
	// A file path without templates is read as it stands, so the person is told. What a template stands for
	// isn't known yet, so Urumi keeps such a path in the lab's folders when it reads the file. The same goes
	// for a path that starts in a local target's folder.
	addFile := func(path string, host bool) {
		switch {
		case path == "":
		case tmpl.Has(path), !host && !filepath.IsAbs(path):
			labFiles = append(labFiles, readable(path))
		default:
			files = append(files, path)
		}
	}
	addEnvFrom := func(where string, sources []schema.EnvSource) {
		for _, src := range sources {
			kind := strings.ToLower(strings.TrimSpace(src.Type))
			if kind == "host_env" {
				envNames = append(envNames, src.Names...) // always the computer's, whatever its target
				continue
			}
			if src.Where != "host" && !isHost(src.Target) {
				continue
			}
			if kind == "command" {
				credCmds = append(credCmds, where+": "+short(src.Cmd))
				credKeys = append(credKeys, src.Cmd)
				runsCommands = true
				continue
			}
			addFile(src.Path, src.Where == "host" || src.Target == "")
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
			kind := strings.ToLower(strings.TrimSpace(chk.Probe))
			// Urumi makes these itself, from the computer, wherever the check's target is.
			switch kind {
			case "http":
				use.dests = append(use.dests, readable(chk.URL))
				continue
			case "port", "tcp":
				host := chk.Host
				if host == "" {
					host = "the lab"
				}
				use.dests = append(use.dests, fmt.Sprintf("%s, port %d", readable(host), chk.Port))
				continue
			case "dns":
				use.dests = append(use.dests, "looks up "+readable(chk.Name))
				continue
			}
			if chk.Where != "host" && !isHost(target) {
				continue
			}
			switch kind {
			case "file":
				addFile(chk.Path, chk.Where == "host" || target == "")
			case "env":
				envNames = append(envNames, chk.Name)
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
		items[len(items)-1].keys = credKeys
	}
	if files = uniq(files); len(files) > 0 {
		add(AreaFiles, LevelHigh, "Reads files outside the lab's folders.", files...)
		items[len(items)-1].ask = "read files outside the lab to grade it"
	}
	if labFiles = uniq(labFiles); len(labFiles) > 0 {
		add(AreaFiles, LevelCaution, "Reads files in the lab's folders.", labFiles...)
	}
	if envNames = uniq(envNames); len(envNames) > 0 {
		add(AreaEnv, LevelHigh, "Reads these environment variables.", envNames...)
		items[len(items)-1].ask = "read some of your environment variables"
	}

	use.items, use.runsCommands = items, runsCommands
	use.labFiles = len(labFiles) > 0
	use.dests = uniq(use.dests)
	use.credentials = len(credCmds) > 0
	use.checks = sandbox.CheckAccess{Files: files, Env: envNames, NoCommands: !runsCommands}
	if prof.Driver == "docker-compose" {
		if file, _ := prof.Config["file"].(string); file != "" {
			use.checks.ComposeEnv = theirs(reviewCompose(packDir, file).env, ownEnv(prof))
		}
	}
	return use
}

// ownEnv returns a function that reports whether an environment variable is one that Urumi or the
// profile sets for the lab, not the person's.
func ownEnv(prof schema.ProfileSpec) func(string) bool {
	return func(name string) bool {
		if strings.HasPrefix(name, "URUMI_SESSION_") {
			return true
		}
		if prof.Env == nil {
			return false
		}
		_, ok := prof.Env.Set[name]
		return ok
	}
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
