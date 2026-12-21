package pack

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// Containers don't run in Urumi's sandbox, so what the Compose file gives them is what the person is told.
// The review therefore lists every setting it doesn't know to be harmless, instead of looking for the
// harmful ones, and treats a value with a variable in it as the worst it could be.

type composeFinding struct{ area, text string }

// composeReview is what a Compose file, and the files it extends or includes, give containers.
type composeReview struct {
	found []composeFinding
	// env are the person's environment variables that the files use.
	env []string
	// ports are published where other computers can reach them.
	ports []string
}

// composeHostItems groups the review's findings by area for the trust question. own reports whether a
// variable is the lab's own, not the person's.
func composeHostItems(packDir, file string, own func(string) bool) []HostItem {
	rv := reviewCompose(packDir, file)
	byArea := map[string][]string{}
	for _, f := range rv.found {
		byArea[f.area] = append(byArea[f.area], f.text)
	}
	if env := theirs(rv.env, own); len(env) > 0 {
		byArea[AreaEnv] = append(byArea[AreaEnv], env...)
	}
	var items []HostItem
	for _, group := range []struct{ area, text, ask string }{
		{AreaSystem, "Containers get extra access to Docker or your computer.", "give its containers extra access to Docker or your computer"},
		{AreaFiles, "Containers can use files and folders from your computer.", "let its containers use files from your computer"},
		{AreaEnv, "Containers can get these environment variables of yours.", "give its containers your environment variables"},
		{AreaNetwork, "Containers share your computer's networks.", "let its containers share your computer's networks"},
	} {
		if len(byArea[group.area]) > 0 {
			items = append(items, HostItem{Area: group.area, Level: LevelHigh, Text: group.text, Details: byArea[group.area], ask: group.ask})
		}
	}
	if len(rv.ports) > 0 {
		items = append(items, HostItem{Area: AreaNetwork, Level: LevelCaution, Text: "Other computers on your network may be able to reach these ports of its containers.", Details: rv.ports})
	}
	return items
}

func theirs(names []string, own func(string) bool) []string {
	var out []string
	for _, name := range names {
		if own == nil || !own(name) {
			out = append(out, name)
		}
	}
	return out
}

// composeHostReach lists the findings, as text, for pack validate.
func composeHostReach(packDir, file string, own func(string) bool) []string {
	var out []string
	for _, it := range composeHostItems(packDir, file, own) {
		for _, d := range it.Details {
			switch {
			case it.Area == AreaEnv:
				d = "uses the person's environment variable " + d
			case it.Level == LevelCaution:
				d += ": other computers on the network may be able to reach it; publish it on 127.0.0.1"
			}
			out = append(out, d)
		}
	}
	return out
}

// reviewCompose reads the pack's Compose file. It runs nothing, so it works without Docker.
func reviewCompose(packDir, file string) composeReview {
	r := &composeReader{seen: map[string]bool{}}
	absPack, err := filepath.Abs(packDir)
	if err != nil {
		r.unread(file)
		return r.composeReview
	}
	r.pack = absPack
	r.file(filepath.Join(absPack, file), "")
	r.found = uniqFindings(r.found)
	r.env = uniq(r.env)
	sort.Strings(r.env)
	r.ports = uniq(r.ports)
	return r.composeReview
}

func uniqFindings(in []composeFinding) []composeFinding {
	var out []composeFinding
	for _, f := range in {
		if !slices.Contains(out, f) {
			out = append(out, f)
		}
	}
	return out
}

type composeReader struct {
	composeReview
	pack string
	seen map[string]bool
}

func (r *composeReader) note(area, format string, args ...any) {
	r.found = append(r.found, composeFinding{area, fmt.Sprintf(format, args...)})
}

func (r *composeReader) unread(name string) {
	r.note(AreaSystem, "The Compose file %s could not be read, so Urumi cannot tell what it reaches.", name)
}

// file reviews every service in one Compose file, and the files it extends or includes. base is the folder
// its relative paths start in, or "" for the file's own.
func (r *composeReader) file(path, base string) {
	path = filepath.Clean(path)
	if base == "" {
		base = filepath.Dir(path)
	}
	key := path + "\x00" + base
	if r.seen[key] {
		return
	}
	r.seen[key] = true
	name := path
	if rel, err := filepath.Rel(r.pack, path); err == nil {
		name = filepath.ToSlash(rel)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		r.unread(name)
		return
	}
	if f := (&composeFile{composeReader: r, base: base}); f.outside(".env") {
		r.note(AreaFiles, "%s: reads environment file .env from your computer", name)
	} else {
		r.envFile(f.path(".env"))
	}
	// Compose merges all the documents in a file.
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	for n := 0; ; n++ {
		var doc map[string]any
		err := dec.Decode(&doc)
		if errors.Is(err, io.EOF) && n > 0 {
			return
		}
		if err != nil || !plainKeys(doc) {
			r.unread(name)
			return
		}
		r.document(doc, base)
	}
}

// plainKeys reports whether every map in v has only names as keys. Compose accepts nothing else.
func plainKeys(v any) bool {
	switch t := v.(type) {
	case map[any]any:
		return false
	case map[string]any:
		for _, x := range t {
			if !plainKeys(x) {
				return false
			}
		}
	case []any:
		return !slices.ContainsFunc(t, func(x any) bool { return !plainKeys(x) })
	}
	return true
}

func (r *composeReader) document(doc map[string]any, base string) {
	r.variables(doc)
	f := &composeFile{composeReader: r, base: base}
	for _, key := range sortedMapKeys(doc) {
		v := doc[key]
		switch {
		case key == "name", key == "version", strings.HasPrefix(key, "x-"):
		case key == "services":
			f.each("services", v, f.service)
		case key == "volumes":
			f.each("volumes", v, f.volume)
		case key == "networks":
			f.each("networks", v, f.network)
		case key == "secrets", key == "configs":
			f.each(key, v, func(name string, m map[string]any) { f.fileSource(strings.TrimSuffix(key, "s"), name, m) })
		case key == "include":
			f.include(v)
		default:
			r.note(AreaSystem, "%s: a setting that Urumi does not know", key)
		}
	}
}

type composeFile struct {
	*composeReader
	base string
}

// each calls review for every entry of a section. An entry that isn't a map is reported, unless it's empty.
func (f *composeFile) each(section string, v any, review func(string, map[string]any)) {
	if v == nil {
		return
	}
	m, ok := v.(map[string]any)
	if !ok {
		f.note(AreaSystem, "%s: written in a way that Urumi does not know", section)
		return
	}
	for _, name := range sortedMapKeys(m) {
		entry, ok := m[name].(map[string]any)
		if !ok && m[name] != nil {
			f.note(AreaSystem, "%s: written in a way that Urumi does not know", name)
			continue
		}
		review(name, entry)
	}
}

// harmlessService are the service settings that change only the container, or that Docker limits to it.
var harmlessService = []string{
	"annotations", "attach", "blkio_config", "cap_drop", "command", "container_name", "cpu_count", "cpu_percent",
	"cpu_period", "cpu_quota", "cpu_rt_period", "cpu_rt_runtime", "cpu_shares", "cpus", "cpuset", "depends_on", "develop",
	"dns", "dns_opt", "dns_search", "domainname", "entrypoint", "environment", "expose", "external_links", "extra_hosts",
	"group_add", "healthcheck", "hostname", "image", "init", "isolation", "labels", "links", "mac_address", "mem_limit",
	"mem_reservation", "mem_swappiness", "memswap_limit", "networks", "oom_kill_disable", "oom_score_adj", "pids_limit",
	"platform", "profiles", "pull_policy", "pull_refresh_after", "read_only", "restart", "scale", "shm_size", "stdin_open",
	"stop_grace_period", "stop_signal", "storage_opt", "sysctls", "tmpfs", "tty", "ulimits", "user", "working_dir",
	// These name entries of the file's own sections, which are reviewed there.
	"configs", "secrets",
}

var namespaceWords = map[string]string{
	"network_mode": "network", "pid": "processes", "ipc": "shared memory", "userns_mode": "users", "uts": "host name", "cgroup": "control groups",
}

func (f *composeFile) service(name string, svc map[string]any) {
	note := func(area, format string, args ...any) { f.note(area, "%s: "+format, append([]any{name}, args...)...) }
	for _, key := range sortedMapKeys(svc) {
		v := svc[key]
		if v == nil || slices.Contains(harmlessService, key) || strings.HasPrefix(key, "x-") {
			continue
		}
		switch key {
		case "privileged":
			if !isFalse(v) {
				note(AreaSystem, "runs privileged, so it can take over Docker and often the computer%s", variableNote(v))
			}
		case "network_mode", "pid", "ipc", "userns_mode", "uts", "cgroup":
			f.namespace(note, key, v)
		case "cap_add":
			if caps := strList(v); len(caps) > 0 {
				note(AreaSystem, "adds capabilities %s", strings.Join(caps, ", "))
			}
		case "devices":
			if devs := describeList(v); len(devs) > 0 {
				note(AreaSystem, "uses devices %s", strings.Join(devs, ", "))
			}
		case "security_opt":
			for _, opt := range strList(v) {
				if opt != "no-new-privileges" && opt != "no-new-privileges:true" && opt != "no-new-privileges=true" {
					note(AreaSystem, "changes or turns off a protection (%s)", opt)
				}
			}
		case "volumes":
			f.mounts(note, v)
		case "env_file", "label_file":
			f.envFiles(note, v)
		case "extends":
			f.extends(note, v)
		case "build":
			f.build(note, v)
		case "ports":
			f.publish(name, v)
		case "deploy":
			if holdsKey(v, "devices") || holdsKey(v, "generic_resources") {
				note(AreaSystem, "uses devices of your computer (deploy)")
			}
		case "logging":
			if d := mapString(v, "driver"); !slices.Contains([]string{"", "json-file", "local", "none"}, d) {
				note(AreaSystem, "sends its logs with %s", d)
			}
		case "volumes_from":
			for _, from := range strList(v) {
				if strings.HasPrefix(from, "container:") || strings.Contains(from, "$") {
					note(AreaFiles, "uses the volumes of another container (%s)", from)
				}
			}
		case "post_start", "pre_stop":
			if list, ok := v.([]any); ok && !slices.ContainsFunc(list, func(h any) bool {
				m, ok := h.(map[string]any)
				return !ok || m["privileged"] != nil && !isFalse(m["privileged"])
			}) {
				continue
			}
			note(AreaSystem, "runs a privileged command (%s)", key)
		case "use_api_socket":
			if !isFalse(v) {
				note(AreaSystem, "can control Docker, and often the computer (use_api_socket)")
			}
		case "provider":
			note(AreaSystem, "asks Docker Compose to run a program on your computer (provider: %s)", mapString(v, "type"))
		default:
			note(AreaSystem, "uses %s, which can reach outside the container or which Urumi does not know", key)
		}
	}
}

func (f *composeFile) namespace(note func(area, format string, args ...any), key string, v any) {
	area := AreaSystem
	if key == "network_mode" {
		area = AreaNetwork
	}
	s, _ := v.(string)
	switch {
	case s == "host" || strings.Contains(s, "$"):
		note(area, "uses the computer's %s (%s: %s)%s", namespaceWords[key], key, s, variableNote(v))
	case s == "", s == "none", s == "private", s == "shareable", strings.HasPrefix(s, "service:"), key == "network_mode" && (s == "bridge" || s == "default"):
	default:
		note(area, "shares the %s of something outside the lab (%s: %s)", namespaceWords[key], key, s)
	}
}

func (f *composeFile) mounts(note func(area, format string, args ...any), v any) {
	list, ok := v.([]any)
	if !ok {
		note(AreaFiles, "has volumes written in a way that Urumi does not know")
		return
	}
	for _, item := range list {
		src, kind := mountSource(item)
		switch {
		case kind == "other":
			note(AreaSystem, "uses a kind of mount that Urumi does not know (%s)", src)
		case kind != "bind":
		case strings.HasSuffix(src, ".sock") || strings.Contains(src, `\pipe\`):
			note(AreaSystem, "uses Docker's socket (%s) or another program's, so it can control Docker and often the computer", src)
		case f.outside(src):
			note(AreaFiles, "mounts %s from your computer", src)
		}
	}
}

// mountSource returns the host side of a mount and its kind: bind, volume or other.
func mountSource(item any) (string, string) {
	switch m := item.(type) {
	case string:
		if len(m) > 2 && m[1] == ':' && (m[2] == '\\' || m[2] == '/') && strings.Count(m, ":") > 1 {
			return m[:2+strings.Index(m[2:], ":")], "bind" // C:\folder:/folder
		}
		src, _, ok := strings.Cut(m, ":")
		if ok && (strings.HasPrefix(src, ".") || strings.HasPrefix(src, "/") || strings.HasPrefix(src, `\`) || strings.ContainsAny(src, "$~")) {
			return src, "bind"
		}
		if strings.Contains(m, "$") {
			return m, "bind" // the variable may hold the colon too
		}
		return src, "volume"
	case map[string]any:
		src, _ := m["source"].(string)
		switch t, _ := m["type"].(string); t {
		case "bind", "npipe":
			return src, "bind"
		case "volume", "tmpfs", "image":
			return src, "volume"
		default:
			return t, "other"
		}
	}
	return fmt.Sprint(item), "other"
}

func (f *composeFile) envFiles(note func(area, format string, args ...any), v any) {
	list, ok := v.([]any)
	if !ok {
		list = []any{v}
	}
	for _, e := range list {
		p, _ := e.(string)
		if p == "" {
			p = mapString(e, "path")
		}
		if p == "" || f.outside(p) {
			note(AreaFiles, "reads environment file %s from your computer", p)
			continue
		}
		f.envFile(f.path(p))
	}
}

func (f *composeFile) extends(note func(area, format string, args ...any), v any) {
	file := mapString(v, "file")
	if file == "" {
		return // another service of this file
	}
	if f.outside(file) {
		note(AreaFiles, "extends %s from your computer, which Urumi does not check", file)
		return
	}
	f.file(f.path(file), "")
}

func (f *composeFile) include(v any) {
	list, ok := v.([]any)
	if !ok {
		list = []any{v}
	}
	for _, e := range list {
		m, _ := e.(map[string]any)
		paths := strList(e)
		if m != nil {
			paths = strList(m["path"])
		}
		base := mapString(e, "project_directory")
		files := append(append([]string{}, paths...), strList(m["env_file"])...)
		if base != "" {
			files = append(files, base)
		}
		if len(paths) == 0 || slices.ContainsFunc(files, func(p string) bool { return strings.Contains(p, "://") || f.outside(p) }) {
			f.note(AreaSystem, "includes Compose files from outside the pack, which Urumi does not check: %s", strings.Join(files, ", "))
			continue
		}
		dir := filepath.Dir(f.path(paths[0]))
		if base != "" {
			dir = f.path(base)
		}
		for _, p := range strList(m["env_file"]) {
			f.envFile(f.path(p))
		}
		for _, p := range paths {
			f.file(f.path(p), dir)
		}
	}
}

func (f *composeFile) volume(name string, m map[string]any) {
	opts, _ := m["driver_opts"].(map[string]any)
	device := mapString(opts, "device")
	kind := mapString(opts, "type")
	if ext := m["external"]; ext != nil && !isFalse(ext) || mapString(m, "name") != "" {
		f.note(AreaFiles, "volume %s: may use a Docker volume that you already have", name)
	}
	if d := mapString(m, "driver"); d != "" && d != "local" {
		f.note(AreaFiles, "volume %s: uses the volume driver %s", name, d)
	}
	switch {
	case len(opts) == 0 || kind == "tmpfs":
	case device == "":
		f.note(AreaFiles, "volume %s: has options that Urumi does not know", name)
	case !slices.Contains([]string{"", "none", "bind"}, kind) || f.outside(device):
		f.note(AreaFiles, "volume %s: is %s on your computer or network", name, device)
	}
	f.unknown("volume "+name, m, "driver", "driver_opts", "external", "labels", "name")
}

func (f *composeFile) network(name string, m map[string]any) {
	if ext := m["external"]; ext != nil && !isFalse(ext) {
		f.note(AreaNetwork, "network %s: joins a Docker network that you already have", name)
	}
	if d := mapString(m, "driver"); !slices.Contains([]string{"", "bridge", "overlay", "none"}, d) {
		f.note(AreaNetwork, "network %s: uses the network driver %s, which can join your computer's network", name, d)
	}
	if opts, _ := m["driver_opts"].(map[string]any); len(opts) > 0 {
		f.note(AreaNetwork, "network %s: changes how Docker connects it (%s)", name, strings.Join(sortedMapKeys(opts), ", "))
	}
	f.unknown("network "+name, m, "driver", "driver_opts", "external", "labels", "name", "attachable", "enable_ipv4", "enable_ipv6", "internal", "ipam")
}

func (f *composeFile) fileSource(kind, name string, m map[string]any) {
	if p := mapString(m, "file"); p != "" && f.outside(p) {
		f.note(AreaFiles, "%s %s: reads %s from your computer", kind, name, p)
	}
	if v := mapString(m, "environment"); v != "" {
		f.env = append(f.env, v)
	}
	f.unknown(kind+" "+name, m, "file", "environment", "content", "external", "name", "labels")
}

func (f *composeFile) unknown(what string, m map[string]any, known ...string) {
	for _, key := range sortedMapKeys(m) {
		if !slices.Contains(known, key) && !strings.HasPrefix(key, "x-") {
			f.note(AreaSystem, "%s: uses %s, which Urumi does not know", what, key)
		}
	}
}

// harmlessBuild are the build settings that take nothing from the computer.
var harmlessBuild = []string{
	"args", "cache_from", "dockerfile_inline", "extra_hosts", "isolation", "labels", "no_cache", "no_cache_filter",
	"platforms", "provenance", "pull", "sbom", "secrets", "shm_size", "tags", "target", "ulimits",
}

// build lists what an image build takes from the computer: a build folder or extra folders outside the
// pack, which Docker copies into the build, a Dockerfile from elsewhere, the SSH agent or keys, and extra
// rights. A build folder given as a URL, such as a Git repository, is downloaded instead.
func (f *composeFile) build(note func(area, format string, args ...any), v any) {
	local := func(src string) bool {
		return src != "" && !strings.Contains(src, "://") && !strings.HasPrefix(src, "git@")
	}
	b, _ := v.(map[string]any)
	context := mapString(b, "context")
	if s, ok := v.(string); ok {
		context = s
	}
	if context == "" {
		context = "."
	}
	if local(context) && f.outside(context) {
		note(AreaFiles, "builds its image from %s on your computer, which Docker copies into the build", context)
	}
	for _, key := range sortedMapKeys(b) {
		v := b[key]
		if v == nil || slices.Contains(harmlessBuild, key) || strings.HasPrefix(key, "x-") {
			continue
		}
		switch key {
		case "context":
		case "dockerfile":
			df, _ := v.(string)
			full := df
			if !filepath.IsAbs(df) {
				full = filepath.Join(context, df)
			}
			if local(context) && (f.outside(full) || strings.ContainsAny(df, "$~")) && !f.outside(context) {
				note(AreaFiles, "builds with the Dockerfile %s from your computer", df)
			} else if filepath.IsAbs(df) && f.outside(df) {
				note(AreaFiles, "builds with the Dockerfile %s from your computer", df)
			}
		case "additional_contexts":
			for _, src := range pairValues(v) {
				src = strings.TrimPrefix(src, "oci-layout://")
				if local(src) && !strings.HasPrefix(src, "service:") && f.outside(src) {
					note(AreaFiles, "copies %s from your computer into its image build", src)
				}
			}
		case "ssh":
			if s, ok := v.([]any); !ok || len(s) > 0 {
				note(AreaSystem, "passes your SSH agent or keys into its image build")
				f.addEnv("SSH_AUTH_SOCK")
			}
		case "privileged":
			if !isFalse(v) {
				note(AreaSystem, "builds its image with full access to Docker%s", variableNote(v))
			}
		case "network":
			if s, _ := v.(string); s != "none" && s != "default" {
				note(AreaNetwork, "builds its image on your computer's network or another container's (network: %v)", v)
			}
		case "entitlements":
			note(AreaSystem, "builds its image with extra rights (%s)", strings.Join(strList(v), ", "))
		default:
			note(AreaSystem, "builds its image with %s, which can reach outside the build or which Urumi does not know", key)
		}
	}
}

// publish lists ports that Docker opens on more than this computer's own address.
func (f *composeFile) publish(name string, v any) {
	list, ok := v.([]any)
	if !ok {
		list = []any{v}
	}
	for _, item := range list {
		host, text := "", fmt.Sprint(item)
		switch p := item.(type) {
		case string:
			if i := strings.LastIndex(p, ":"); i >= 0 {
				if j := strings.LastIndex(p[:i], ":"); j >= 0 {
					host = strings.Trim(p[:j], "[]")
				}
			}
		case map[string]any:
			host = mapString(p, "host_ip")
			text = fmt.Sprintf("%v:%v", orAny(p["published"], "any"), p["target"])
		}
		if !strings.HasPrefix(host, "127.") && host != "::1" && host != "localhost" {
			f.ports = append(f.ports, name+": "+text)
		}
	}
}

func orAny(v any, other string) any {
	if v == nil {
		return other
	}
	return v
}

func (f *composeFile) path(p string) string {
	if filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(f.base, p)
}

// outside reports whether src may be outside the pack. Links are followed, as Docker does.
func (f *composeFile) outside(src string) bool {
	if strings.ContainsAny(src, "$~") || strings.HasPrefix(src, `\`) || !filepath.IsAbs(src) && len(src) > 1 && src[1] == ':' {
		return true
	}
	src = filepath.Clean(f.path(src))
	in := func(root, p string) bool {
		rel, err := filepath.Rel(root, p)
		return err == nil && filepath.IsLocal(rel)
	}
	if !in(f.pack, src) {
		return true
	}
	root, err := filepath.EvalSymlinks(f.pack)
	if err != nil {
		return false // nothing is there to follow
	}
	// The last parts may not exist yet, so follow links in the part that does.
	for p := src; ; p = filepath.Dir(p) {
		if real, err := filepath.EvalSymlinks(p); err == nil {
			return !in(root, real)
		}
		if info, err := os.Lstat(p); err == nil && info.Mode()&os.ModeSymlink != 0 {
			return true // a link to something that isn't there
		}
		if p == f.pack || filepath.Dir(p) == p {
			return false
		}
	}
}

var composeVariable = regexp.MustCompile(`\$\{?([A-Za-z_][A-Za-z0-9_]*)`)

// harmlessEnv are variables that say nothing secret about the person.
var harmlessEnv = []string{"HOME", "LANG", "LOGNAME", "PATH", "PWD", "TMPDIR", "TZ", "USER"}

func (r *composeReader) addEnv(names ...string) {
	for _, name := range names {
		if name != "" && !slices.Contains(harmlessEnv, name) && !strings.HasPrefix(name, "COMPOSE_") {
			r.env = append(r.env, name)
		}
	}
}

func (r *composeReader) scan(text string) {
	for _, m := range composeVariable.FindAllStringSubmatch(strings.ReplaceAll(text, "$$", ""), -1) {
		r.addEnv(m[1])
	}
}

// variables collects the environment variables that Compose fills in: ${NAME} in any value, and names
// without a value under environment and args.
func (r *composeReader) variables(v any) {
	switch t := v.(type) {
	case string:
		r.scan(t)
	case []any:
		for _, x := range t {
			r.variables(x)
		}
	case map[string]any:
		for key, x := range t {
			if key == "environment" || key == "args" {
				r.passed(x)
			}
			r.variables(x)
		}
	}
}

func (r *composeReader) passed(v any) {
	switch t := v.(type) {
	case []any:
		for _, x := range t {
			if s, ok := x.(string); ok && !strings.ContainsAny(s, "=$") {
				r.addEnv(strings.TrimSpace(s))
			}
		}
	case map[string]any:
		for name, x := range t {
			if x == nil {
				r.addEnv(name)
			}
		}
	}
}

// envFile collects the variables that an environment file takes from Compose's environment.
func (r *composeReader) envFile(path string) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return
	}
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "export "))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if !strings.ContainsAny(line, "=:") {
			r.addEnv(line)
			continue
		}
		r.scan(line)
	}
}

func isFalse(v any) bool {
	b, ok := v.(bool)
	return ok && !b
}

func variableNote(v any) string {
	if s, ok := v.(string); ok && strings.Contains(s, "$") {
		return ", depending on a variable"
	}
	return ""
}

func mapString(v any, key string) string {
	m, _ := v.(map[string]any)
	s, _ := m[key].(string)
	return s
}

// holdsKey reports whether key is set anywhere in v.
func holdsKey(v any, key string) bool {
	switch t := v.(type) {
	case map[string]any:
		for k, x := range t {
			if k == key && x != nil || holdsKey(x, key) {
				return true
			}
		}
	case []any:
		return slices.ContainsFunc(t, func(x any) bool { return holdsKey(x, key) })
	}
	return false
}

// pairValues returns the values of a map, or of a list of name=value.
func pairValues(v any) []string {
	var out []string
	switch t := v.(type) {
	case map[string]any:
		for _, k := range sortedMapKeys(t) {
			if s, ok := t[k].(string); ok {
				out = append(out, s)
			}
		}
	case []any:
		for _, s := range strList(t) {
			if _, val, ok := strings.Cut(s, "="); ok {
				out = append(out, val)
			}
		}
	}
	return out
}

func describeList(v any) []string {
	list, ok := v.([]any)
	if !ok {
		return []string{fmt.Sprint(v)}
	}
	var out []string
	for _, x := range list {
		if src := mapString(x, "source"); src != "" {
			out = append(out, src)
			continue
		}
		out = append(out, fmt.Sprint(x))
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
			if x != nil {
				out = append(out, fmt.Sprint(x))
			}
		}
		return out
	}
	return nil
}
