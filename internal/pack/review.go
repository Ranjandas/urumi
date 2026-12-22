package pack

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Ranjandas/urumi/internal/sandbox"
	"github.com/Ranjandas/urumi/internal/toolcache"
	"github.com/Ranjandas/urumi/pkg/schema"
)

// States say how contained a scenario is, in one word, for the library and the trust question.
const (
	// StateContained means the scenario runs only in containers or machines, or its commands on the computer
	// run in the sandbox with its defaults, and nothing in it is high risk.
	StateContained = "contained"
	// StateMore means the scenario asks for more than the sandbox's defaults, or does something high risk.
	StateMore = "more"
	// StateUnsandboxed means the scenario's commands run on the computer without the sandbox.
	StateUnsandboxed = "unsandboxed"
)

// Reasons for a state.
const (
	// WhyContainers: the scenario runs no commands on the computer.
	WhyContainers = "containers"
	// WhySandbox: the scenario's commands run in the sandbox.
	WhySandbox = "sandbox"
	// WhyPack: the scenario turns the sandbox off.
	WhyPack = "pack"
	// WhyComputer: the sandbox is off on this computer.
	WhyComputer = "computer"
)

// Grants say how much of an area the scenario's commands can reach.
const (
	GrantAllowed = "allowed"
	GrantLimited = "limited"
	GrantBlocked = "blocked"
)

// AreaGrant is how much of one area the scenario can reach, and its riskiest level.
type AreaGrant struct {
	Area  string `json:"area"`
	Grant string `json:"grant"`
	Level string `json:"level"`
}

// HostReview is what a person reads before a scenario runs on their computer.
type HostReview struct {
	// State is contained, more or unsandboxed.
	State string `json:"state"`
	// Why is containers or sandbox for contained, and pack or computer for unsandboxed.
	Why string `json:"why,omitempty"`
	// Asks lists, in a few words each, what the scenario asks for beyond the sandbox's defaults, such as
	// "use the internet" or "read ~/.kube/config".
	Asks []string `json:"asks,omitempty"`
	// Areas has one entry per area in Items, in the order of Areas.
	Areas []AreaGrant `json:"areas"`
	// Items lists what the scenario does on the computer.
	Items []HostItem `json:"items"`
	// Grant is what the person agrees to by starting the scenario, beyond trusting its source.
	Grant Grant `json:"-"`
	// Checks is what the review said about the checks that Urumi makes itself. The session keeps it with
	// its permissions, so that those checks do no more.
	Checks sandbox.CheckAccess `json:"-"`
}

// Review describes what the scenario does on the computer with the given profile, and what the sandbox lets
// it reach. sandboxOn says whether this computer runs pack commands in the sandbox. It reads urumi.yaml
// and the Compose file; it runs nothing.
func Review(packDir string, p *schema.Scenario, profileName string, sandboxOn bool) HostReview {
	rv := HostReview{State: StateContained, Why: WhyContainers, Items: []HostItem{}, Areas: []AreaGrant{}}
	if p == nil {
		return rv
	}
	if profileName == "" {
		profileName = p.Infrastructure.DefaultProfile
	}
	prof, ok := p.Infrastructure.Profiles[profileName]
	if !ok {
		return rv
	}
	use := hostItems(packDir, p, prof)
	items, runsCommands := use.items, use.runsCommands
	rv.Checks = use.checks
	spec := prof.Sandbox
	if spec == nil {
		spec = &schema.SandboxSpec{}
	}
	add := func(area, level, text string, details ...string) {
		items = append(items, HostItem{Area: area, Level: level, Text: text, Details: details})
	}
	grants := map[string]string{}
	allowAll := prof.Env == nil || prof.Env.Inherit != "allowlist"

	switch {
	case !runsCommands:
		// Nothing runs on the computer, so there is nothing to sandbox. Urumi's own checks follow the same
		// settings, so what those checks can use is still asked about.
		if spec.Internet() && len(use.dests) > 0 {
			rv.Asks = append(rv.Asks, "use the internet")
			rv.Grant.Internet = true
		}
		if len(spec.Read) > 0 && use.labFiles {
			add(AreaFiles, LevelHigh, "Checks can read these files and folders from your computer.", spec.Read...)
			for _, r := range spec.Read {
				rv.Asks = append(rv.Asks, "read "+r)
			}
			rv.Grant.Read = uniq(slices.Clone(spec.Read))
		}
	case spec.Off || !sandboxOn:
		rv.State, rv.Why = StateUnsandboxed, WhyComputer
		why := "Urumi's sandbox is off on this computer."
		if spec.Off {
			rv.Why = WhyPack
			why = "This scenario turns Urumi's sandbox off."
			add(AreaPrograms, LevelHigh, "Turns Urumi's sandbox off, so its commands can do anything you can.")
			rv.Grant.Off = sandboxOn
		}
		add(AreaFiles, LevelHigh, "Commands can read and change any file you can, including your home folder. "+why)
		add(AreaNetwork, LevelHigh, "Commands can connect to the internet and to other programs on your computer, so they could send out what they read. "+why)
		add(AreaSystem, LevelHigh, "Commands can use Docker and the other services on your computer. "+why)
		grants[AreaPrograms], grants[AreaFiles], grants[AreaNetwork], grants[AreaSystem] = GrantAllowed, GrantAllowed, GrantAllowed, GrantAllowed
		if allowAll {
			add(AreaEnv, LevelHigh, "Commands see all your environment variables, which can include passwords and tokens.")
		}
	default:
		rv.Why = WhySandbox
		rv.Grant = GrantOf(spec)
		grants[AreaPrograms], grants[AreaFiles], grants[AreaNetwork], grants[AreaSystem] = GrantLimited, GrantLimited, GrantLimited, GrantBlocked
		add(AreaPrograms, LevelInfo, "Commands run in Urumi's sandbox. They can't see or stop your other programs.")
		add(AreaFiles, LevelInfo, "Commands can change only the lab's own folders. They can't read your home folder, other disks or temporary folders.")
		// Reading the person's files is only a risk if what was read can leave: through the internet, or
		// through Docker, which can do anything.
		leaks := spec.Internet() || spec.Docker
		readLevel := LevelCaution
		if leaks || use.remote {
			readLevel = LevelHigh
		}
		if len(spec.Read) > 0 {
			add(AreaFiles, readLevel, "Commands can read these files and folders from your computer.", spec.Read...)
			for _, r := range spec.Read {
				rv.Asks = append(rv.Asks, "read "+r)
			}
		}
		if spec.Internet() {
			level := LevelCaution
			text := "Commands can connect to the internet and look up names. They can still read only the lab's files."
			if len(spec.Read) > 0 || spec.Docker || use.reads() {
				level = LevelHigh
				text = "Commands can connect to the internet, so they could send out what they read."
			}
			add(AreaNetwork, level, text)
			grants[AreaNetwork] = GrantAllowed
			rv.Asks = append([]string{"use the internet"}, rv.Asks...)
		} else if use.remote {
			// Grading can pass what a command prints to a container or machine, which may use the internet.
			add(AreaNetwork, LevelInfo, "Commands can connect only to this computer, and can't look up names. The lab's containers and machines may use the internet, and can be given what commands print.")
		} else {
			add(AreaNetwork, LevelInfo, "Commands can connect only to this computer, and can't look up names, so what they read can't leave it.")
		}
		if spec.Docker {
			add(AreaSystem, LevelHigh, "Commands can use Docker. Docker can reach every file on your computer, so this is as much as turning the sandbox off for files.")
			grants[AreaSystem] = GrantAllowed
			rv.Asks = append(rv.Asks, "use Docker")
		} else {
			add(AreaSystem, LevelInfo, "Commands can't reach Docker, or services such as the SSH agent.")
		}
		if allowAll {
			level := LevelCaution
			if leaks {
				level = LevelHigh
			}
			add(AreaEnv, level, "Commands see all your environment variables, which can include passwords and tokens.")
		}
	}
	if len(use.dests) > 0 {
		switch {
		case !spec.Internet() && rv.State != StateUnsandboxed:
			add(AreaNetwork, LevelInfo, "Checks connect from Urumi. They can connect only to this computer and the lab's own machines.", use.dests...)
		case use.reads() || len(spec.Read) > 0:
			add(AreaNetwork, LevelHigh, "Checks connect from Urumi to these addresses, and could send out what the scenario reads.", use.dests...)
		default:
			add(AreaNetwork, LevelCaution, "Checks connect from Urumi to these addresses.", use.dests...)
		}
	}
	for _, it := range items {
		if rv.State == StateUnsandboxed || it.ask == "" || it.Level != LevelHigh {
			continue // without the sandbox, commands can do all of it anyway
		}
		keys := it.keys
		if keys == nil {
			keys = it.Details
		}
		for _, k := range keys {
			rv.Grant.Access = append(rv.Grant.Access, it.Area+": "+k)
		}
	}
	rv.Grant.Access = uniq(rv.Grant.Access)
	if tools := toolDownloads(prof); len(tools) > 0 {
		for _, t := range tools {
			rv.Grant.Tools = append(rv.Grant.Tools, t.key)
		}
		var names, details []string
		for _, t := range tools {
			names = append(names, t.Name)
			details = append(details, fmt.Sprintf("%s %s from %s, %s", t.Name, t.Version, t.Host, toolcache.FormatSize(t.Size)))
		}
		items = append(items, HostItem{
			Area:    AreaPrograms,
			Level:   LevelCaution,
			Text:    "Downloads these programs if your computer has no good enough copy, checks each one by SHA-256, and runs them for the lab.",
			Details: details,
			ask:     "download " + joinAnd(names),
		})
	}
	if runsCommands && !allowAll {
		add(AreaEnv, LevelInfo, "Commands see only these of your environment variables.", uniq(append([]string(nil), prof.Env.Allow...))...)
	}
	if runsCommands {
		if allowAll {
			grants[AreaEnv] = GrantAllowed
		} else {
			grants[AreaEnv] = GrantLimited
		}
	}

	// A scenario that touches nothing on the computer still sends an empty list, never null.
	rv.Items = append([]HostItem{}, SortHostItems(items)...)
	riskiest := map[string]string{}
	for _, it := range rv.Items {
		if cur, ok := riskiest[it.Area]; !ok || levelRank[it.Level] < levelRank[cur] {
			riskiest[it.Area] = it.Level
		}
	}
	for _, a := range Areas {
		level, ok := riskiest[a.ID]
		if !ok {
			continue
		}
		grant := grants[a.ID]
		if grant == "" {
			// Not one of the sandbox's areas: Urumi or the containers reach it.
			grant = GrantLimited
			if level == LevelHigh {
				grant = GrantAllowed
			}
		}
		rv.Areas = append(rv.Areas, AreaGrant{Area: a.ID, Grant: grant, Level: level})
	}
	if rv.State != StateUnsandboxed {
		// What else is high risk, after what the profile asks of the sandbox.
		for _, it := range rv.Items {
			if it.ask != "" && !slices.Contains(rv.Asks, it.ask) {
				rv.Asks = append(rv.Asks, it.ask)
			}
		}
	}
	if rv.State == StateContained && len(rv.Asks) > 0 {
		rv.State = StateMore
	}
	for _, it := range rv.Items {
		if rv.State == StateContained && it.Level == LevelHigh {
			rv.State = StateMore
		}
	}
	return rv
}

// reads reports whether grading reads something of the person's: files, environment variables or
// credentials.
func (u hostUse) reads() bool {
	return len(u.checks.Files) > 0 || len(u.checks.Env) > 0 || u.credentials
}

// levelRank orders levels, riskiest first.
var levelRank = map[string]int{LevelHigh: 0, LevelCaution: 1, LevelInfo: 2}

// Grant is what a person agreed to let a profile reach, kept so that Urumi asks again when an update
// asks for more.
type Grant struct {
	Off      bool     `json:"off,omitempty"`
	Internet bool     `json:"internet,omitempty"`
	Read     []string `json:"read,omitempty"`
	Docker   bool     `json:"docker,omitempty"`
	// Tools are the downloads agreed to, one per tool as "name version sha256", so that a new tool, or a
	// tool whose file changes, is asked about again.
	Tools []string `json:"tools,omitempty"`
	// Access are the other high-risk things agreed to, one per detail that the person saw, such as a folder
	// that a container mounts or a file that grading reads.
	Access []string `json:"access,omitempty"`
}

// GrantOf is what the profile asks of the sandbox.
func GrantOf(spec *schema.SandboxSpec) Grant {
	if spec == nil {
		return Grant{}
	}
	if spec.Off {
		return Grant{Off: true}
	}
	return Grant{Internet: spec.Internet(), Read: uniq(append([]string(nil), spec.Read...)), Docker: spec.Docker}
}

// Extra reports whether g is more than the defaults.
func (g Grant) Extra() bool {
	return g.Off || g.Internet || len(g.Read) > 0 || g.Docker || len(g.Tools) > 0 || len(g.Access) > 0
}

// Covers reports whether a person who agreed to g has agreed to everything in asked.
func (g Grant) Covers(asked Grant) bool {
	if g.Off {
		return true
	}
	if asked.Off || (asked.Internet && !g.Internet) || (asked.Docker && !g.Docker) {
		return false
	}
	for _, r := range asked.Read {
		if !slices.Contains(g.Read, r) {
			return false
		}
	}
	for _, t := range asked.Tools {
		if !slices.Contains(g.Tools, t) {
			return false
		}
	}
	for _, a := range asked.Access {
		if !slices.Contains(g.Access, a) {
			return false
		}
	}
	return true
}

// Merge is what a person has agreed to after agreeing to g and then to more.
func (g Grant) Merge(more Grant) Grant {
	return Grant{
		Off:      g.Off || more.Off,
		Internet: g.Internet || more.Internet,
		Read:     uniq(append(append([]string(nil), g.Read...), more.Read...)),
		Docker:   g.Docker || more.Docker,
		Tools:    uniq(append(append([]string(nil), g.Tools...), more.Tools...)),
		Access:   uniq(append(append([]string(nil), g.Access...), more.Access...)),
	}
}

// checkSandboxSpec reports problems in a profile's sandbox settings.
func checkSandboxSpec(path string, spec *schema.SandboxSpec, issues, warnings *[]Issue) {
	if spec == nil {
		return
	}
	if spec.Off {
		addIssue(warnings, path, "turns the sandbox off, so the profile's commands can read and change any file the person can, and reach the internet; people are asked twice before it starts")
		return
	}
	if spec.Network != "" && spec.Network != schema.NetworkLocal && spec.Network != schema.NetworkInternet {
		addIssue(issues, path+".network", fmt.Sprintf("must be local or internet, not %q", spec.Network))
	}
	for i, entry := range spec.Read {
		p := fmt.Sprintf("%s.read[%d]", path, i)
		clean := filepath.ToSlash(filepath.Clean(strings.TrimPrefix(entry, "~")))
		switch {
		case strings.ContainsAny(entry, "*?[$"):
			addIssue(issues, p, fmt.Sprintf("%q can't hold wildcards or variables; name each file or folder", entry))
		case entry == "~" || (strings.HasPrefix(entry, "~/") && clean == "/"):
			addIssue(issues, p, "can't be the whole home folder; name the files or folders the lab needs, such as ~/.kube/config")
		case !strings.HasPrefix(entry, "~/") && !filepath.IsAbs(entry) && !strings.HasPrefix(entry, "/"):
			addIssue(issues, p, fmt.Sprintf("%q must start with ~/ or be a full path", entry))
		case strings.HasPrefix(entry, "/") && filepath.ToSlash(filepath.Clean(entry)) == "/":
			addIssue(issues, p, "can't be the whole disk")
		case strings.Contains(entry, ".."):
			addIssue(issues, p, fmt.Sprintf("%q can't use ..", entry))
		}
	}
	if spec.Docker {
		addIssue(warnings, path+".docker", "lets commands use Docker, which can reach every file on the computer; people are told this is high risk")
	}
}

// toolDownload is a tool the profile may download on this computer.
type toolDownload struct {
	Name, Version, Host string
	Size                int64
	key                 string
}

// toolDownloads are the profile's tools that have a download for this computer.
func toolDownloads(prof schema.ProfileSpec) []toolDownload {
	var out []toolDownload
	for _, t := range prof.Tools {
		f, ok := t.Files[toolcache.Platform()]
		if !ok {
			continue
		}
		out = append(out, toolDownload{
			Name: t.Name, Version: t.Version, Host: toolcache.Host(f), Size: f.Size,
			key: fmt.Sprintf("%s %s %s", t.Name, t.Version, f.SHA256),
		})
	}
	return out
}

// joinAnd joins words as a sentence does: "a", "a and b", "a, b and c".
func joinAnd(words []string) string {
	if len(words) < 2 {
		return strings.Join(words, "")
	}
	return strings.Join(words[:len(words)-1], ", ") + " and " + words[len(words)-1]
}
