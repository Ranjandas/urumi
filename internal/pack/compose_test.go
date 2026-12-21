package pack

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/Ranjandas/urumi/pkg/schema"
)

func composeScenario(t *testing.T, files map[string]string) (string, *schema.Scenario) {
	t.Helper()
	dir := t.TempDir()
	for name, text := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir, &schema.Scenario{Infrastructure: schema.Infrastructure{
		DefaultProfile: "d",
		Profiles:       map[string]schema.ProfileSpec{"d": {Driver: "docker-compose", Config: map[string]any{"file": "infra/c.yaml"}}},
	}}
}

// service is a Compose file with one service that has the given settings.
func service(settings string) map[string]string {
	return map[string]string{"infra/c.yaml": "services:\n  a:\n    image: x\n    " + strings.ReplaceAll(strings.TrimSpace(settings), "\n", "\n    ") + "\n"}
}

func TestComposeSettingsThatReachTheComputer(t *testing.T) {
	inBoth := func(main, other string) map[string]string {
		return map[string]string{"infra/c.yaml": main, "infra/other.yaml": other}
	}
	const privileged = "services:\n  b:\n    image: x\n    privileged: true\n"
	for name, c := range map[string]struct {
		files map[string]string
		area  string
		want  string
	}{
		"extends inside the pack": {inBoth("services:\n  a:\n    extends: {file: other.yaml, service: b}\n", privileged), AreaSystem, "b: runs privileged"},
		"extends, two files deep": {map[string]string{
			"infra/c.yaml":     "services:\n  a:\n    extends: {file: x/mid.yaml, service: m}\n",
			"infra/x/mid.yaml": "services:\n  m:\n    extends: {file: ../last.yaml, service: b}\n",
			"infra/last.yaml":  "services:\n  b:\n    volumes: ['/:/host']\n",
		}, AreaFiles, "mounts / "},
		"include inside the pack":       {inBoth("include: [other.yaml]\nservices:\n  a: {image: x}\n", privileged), AreaSystem, "b: runs privileged"},
		"include from elsewhere":        {map[string]string{"infra/c.yaml": "include:\n  - path: ../../other.yaml\n"}, AreaSystem, "outside the pack"},
		"include a repository":          {map[string]string{"infra/c.yaml": "include: ['https://example.com/x.git']\n"}, AreaSystem, "outside the pack"},
		"a second document":             {map[string]string{"infra/c.yaml": "services:\n  a: {image: x}\n---\n" + privileged}, AreaSystem, "b: runs privileged"},
		"an anchor":                     {map[string]string{"infra/c.yaml": "x-b: &b {privileged: true}\nservices:\n  a:\n    <<: *b\n    image: x\n"}, AreaSystem, "a: runs privileged"},
		"privileged by a variable":      {service("privileged: ${X:-true}"), AreaSystem, "depending on a variable"},
		"privileged as text":            {service(`privileged: "true"`), AreaSystem, "runs privileged"},
		"host network by a variable":    {service("network_mode: ${Y:-host}"), AreaNetwork, "network_mode: ${Y:-host}"},
		"another container's network":   {service("network_mode: container:db"), AreaNetwork, "outside the lab"},
		"another container's processes": {service("pid: container:db"), AreaSystem, "outside the lab"},
		"Docker's API":                  {service("use_api_socket: true"), AreaSystem, "use_api_socket"},
		"a provider":                    {service("provider: {type: ./tool}"), AreaSystem, "provider: ./tool"},
		"a privileged build":            {service("build: {context: ., privileged: true}"), AreaSystem, "full access to Docker"},
		"a build on the host network":   {service("build: {context: ., network: host}"), AreaNetwork, "network: host"},
		"build entitlements":            {service("build: {context: ., entitlements: [security.insecure]}"), AreaSystem, "security.insecure"},
		"a build cache elsewhere":       {service("build: {context: ., cache_to: ['type=local,dest=/x']}"), AreaSystem, "cache_to"},
		"a Dockerfile above the pack":   {service("build: {context: ., dockerfile: ../../x}"), AreaFiles, "Dockerfile ../../x"},
		"SSH agent in a build":          {service("build: {context: ., ssh: [default]}"), AreaEnv, "SSH_AUTH_SOCK"},
		"a graphics card":               {service("gpus: all"), AreaSystem, "gpus"},
		"a deploy device":               {service("deploy: {resources: {reservations: {devices: [{capabilities: [gpu]}]}}}"), AreaSystem, "devices"},
		"a long device":                 {service("devices: [{source: /dev/kvm, target: /dev/kvm}]"), AreaSystem, "/dev/kvm"},
		"a seccomp profile":             {service("security_opt: ['seccomp:./p.json']"), AreaSystem, "seccomp:./p.json"},
		"a runtime":                     {service("runtime: x"), AreaSystem, "runtime"},
		"another container's volumes":   {service("volumes_from: ['container:db']"), AreaFiles, "container:db"},
		"a privileged hook":             {service("post_start: [{command: id, privileged: true}]"), AreaSystem, "post_start"},
		"an unknown setting":            {service("brand_new: 1"), AreaSystem, "brand_new"},
		"an unknown section":            {map[string]string{"infra/c.yaml": "models: {m: {model: x}}\nservices:\n  a: {image: x}\n"}, AreaSystem, "models"},
		"an unknown mount":              {service("volumes: [{type: cluster, source: x, target: /x}]"), AreaSystem, "cluster"},
		"another program's socket":      {service("volumes: ['/run/other.sock:/s']"), AreaSystem, "/run/other.sock"},
		"a Windows folder":              {service(`volumes: ['C:\Users:/u']`), AreaFiles, `C:\Users`},
		"a Windows pipe":                {service(`volumes: ['\\.\pipe\docker_engine:/p']`), AreaSystem, "docker_engine"},
		"a volume you have":             {map[string]string{"infra/c.yaml": "volumes:\n  v: {external: true}\n"}, AreaFiles, "volume v"},
		"a volume by name":              {map[string]string{"infra/c.yaml": "volumes:\n  v: {name: other_db}\n"}, AreaFiles, "volume v"},
		"a network share":               {map[string]string{"infra/c.yaml": "volumes:\n  v: {driver_opts: {type: nfs, o: addr=10.0.0.1, device: ':/x'}}\n"}, AreaFiles, ":/x"},
		"a network you have":            {map[string]string{"infra/c.yaml": "networks:\n  n: {external: true}\n"}, AreaNetwork, "network n"},
		"a macvlan network":             {map[string]string{"infra/c.yaml": "networks:\n  n: {driver: macvlan}\n"}, AreaNetwork, "macvlan"},
		"environment by name":           {service("environment: [TOKEN_A]"), AreaEnv, "TOKEN_A"},
		"environment without value":     {service("environment: {TOKEN_A: }"), AreaEnv, "TOKEN_A"},
		"environment in a value":        {service("command: echo ${TOKEN_A:-${TOKEN_B}}"), AreaEnv, "TOKEN_B"},
		"environment for a build":       {service("build: {context: ., args: [TOKEN_A]}"), AreaEnv, "TOKEN_A"},
		"environment in env_file": {map[string]string{
			"infra/c.yaml": "services:\n  a: {image: x, env_file: a.env}\n", "infra/a.env": "# ${NOT_THIS}\nX=${TOKEN_A}\nTOKEN_B\n",
		}, AreaEnv, "TOKEN_A TOKEN_B"},
		"environment in .env": {map[string]string{
			"infra/c.yaml": "services:\n  a: {image: x}\n", "infra/.env": "X=$TOKEN_A\n",
		}, AreaEnv, "TOKEN_A"},
		"no file":                         {map[string]string{}, AreaSystem, "could not be read"},
		"broken file":                     {map[string]string{"infra/c.yaml": "services: ["}, AreaSystem, "could not be read"},
		"odd keys":                        {map[string]string{"infra/c.yaml": "volumes:\n  v: {driver_opts: {1: x, device: /}}\n"}, AreaSystem, "could not be read"},
		"extends a file that isn't there": {service("extends: {file: gone.yaml, service: b}"), AreaSystem, "gone.yaml could not be read"},
	} {
		t.Run(name, func(t *testing.T) {
			dir, p := composeScenario(t, c.files)
			rv := Review(dir, p, "", true)
			if rv.State != StateMore || len(rv.Asks) == 0 {
				t.Errorf("state %s, asks %v; want the person asked", rv.State, rv.Asks)
			}
			ok := slices.ContainsFunc(rv.Items, func(it HostItem) bool {
				return it.Area == c.area && it.Level == LevelHigh && strings.Contains(strings.Join(it.Details, " "), c.want)
			})
			if !ok {
				t.Errorf("no high-risk %s item with %q in %+v", c.area, c.want, rv.Items)
			}
			if !rv.Grant.Extra() {
				t.Error("nothing is kept about what the person agrees to")
			}
		})
	}
}

func TestComposeSettingsThatStayInTheContainer(t *testing.T) {
	dir, p := composeScenario(t, map[string]string{
		"infra/c.yaml": `name: lab
x-common: &common {init: true, restart: unless-stopped}
services:
  a:
    <<: *common
    build:
      context: ./a
      args: {VERSION: "1"}
      target: final
    environment:
      GREETING: hello
      PRICE: $$5
      WORK: ${URUMI_SESSION_WORKSPACE}
      MINE: ${LAB_COLOUR}
    command: ["sh", "-c", "sleep infinity"]
    healthcheck: {test: ["CMD", "true"]}
    depends_on: [b]
    ports: ["127.0.0.1::8080", "127.0.0.1:9000:9000/tcp", "[::1]:81:81", {target: 80, host_ip: 127.0.0.1}]
    security_opt: ["no-new-privileges:true"]
    privileged: false
    network_mode: service:b
    volumes: [data:/data, ../hooks:/hooks:ro, /anonymous, {type: tmpfs, target: /t}]
    env_file: [a.env]
    logging: {driver: json-file}
    deploy: {resources: {limits: {memory: 1g}}}
    post_start: [{command: ["true"]}]
  b:
    image: x
    networks: [inner]
    extends: {file: base.yaml, service: base}
volumes:
  data:
networks:
  inner: {internal: true}
`,
		"infra/base.yaml": "services:\n  base:\n    image: y\n    cap_drop: [ALL]\n",
		"infra/a.env":     "A=1\n",
	})
	prof := p.Infrastructure.Profiles["d"]
	prof.Env = &schema.EnvPolicy{Set: map[string]string{"LAB_COLOUR": "blue"}}
	p.Infrastructure.Profiles["d"] = prof
	if rv := Review(dir, p, "", true); rv.State != StateContained || len(rv.Items) != 0 || rv.Grant.Extra() {
		t.Errorf("state %s, items %+v, grant %+v; want nothing to say", rv.State, rv.Items, rv.Grant)
	}
}

func TestPortsOpenToTheNetwork(t *testing.T) {
	for _, port := range []string{`"8080:80"`, `"80"`, `80`, `"0.0.0.0:8080:80"`, `"[::]:8080:80"`, `"192.168.1.5:80:80"`, `"${ADDR:-127.0.0.1}:80:80"`, `{target: 80, published: "8080"}`} {
		dir, p := composeScenario(t, service("ports: ["+port+"]"))
		rv := Review(dir, p, "", true)
		if len(rv.Items) == 0 || !slices.ContainsFunc(rv.Items, func(it HostItem) bool { return it.Area == AreaNetwork && it.Level == LevelCaution }) {
			t.Errorf("%s: no caution in %+v", port, rv.Items)
		}
		var warnings []Issue
		warnComposeHostReach(dir, p, &warnings)
		if !slices.ContainsFunc(warnings, func(i Issue) bool { return strings.Contains(i.Message, "publish it on 127.0.0.1") }) {
			t.Errorf("%s: validate says nothing: %v", port, warnings)
		}
	}
}

func TestAMountThroughALinkIsOutside(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("making links needs extra rights on Windows")
	}
	dir, p := composeScenario(t, service("volumes: ['./data:/data', './gone:/gone']"))
	if err := os.Symlink(t.TempDir(), filepath.Join(dir, "infra", "data")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(t.TempDir(), "env"), filepath.Join(dir, "infra", ".env")); err != nil {
		t.Fatal(err)
	}
	rv := Review(dir, p, "", true)
	if text := details(rv); !strings.Contains(text, "mounts ./data") || !strings.Contains(text, "environment file .env") || strings.Contains(text, "./gone") {
		t.Errorf("details:\n%s", text)
	}
}

func details(rv HostReview) string {
	var out []string
	for _, it := range rv.Items {
		out = append(out, it.Text)
		out = append(out, it.Details...)
	}
	return strings.Join(out, "\n")
}

func TestAnUpdateWithNewAccessIsAskedAboutAgain(t *testing.T) {
	grant := func(files map[string]string, q *schema.QuestionGrading) Grant {
		dir, p := composeScenario(t, files)
		if q != nil {
			p.Questions = []schema.Question{{ID: "q", Grading: q}}
		}
		return Review(dir, p, "", true).Grant
	}
	before := grant(service("volumes: ['~/a:/a']"), nil)
	if again := grant(service("volumes: ['~/a:/a']\nhostname: other"), nil); !before.Covers(again) {
		t.Error("an update with no new access asks again")
	}
	if less := grant(service("hostname: other"), nil); !before.Covers(less) {
		t.Error("an update with less access asks again")
	}
	long := strings.Repeat("x", 2*maxDetail)
	creds := func(cmd string) *schema.QuestionGrading {
		return &schema.QuestionGrading{EnvFrom: []schema.EnvSource{{Type: "command", Where: "host", Cmd: cmd}}}
	}
	for name, after := range map[string]Grant{
		"another folder":    grant(service("volumes: ['~/a:/a', '~/b:/b']"), nil),
		"a variable":        grant(service("volumes: ['~/a:/a']\nenvironment: [TOKEN]"), nil),
		"privileged":        grant(service("volumes: ['~/a:/a']\nprivileged: true"), nil),
		"a graded file":     grant(service("volumes: ['~/a:/a']"), &schema.QuestionGrading{Checks: []schema.CheckSpec{{Probe: "file", Where: "host", Path: "/etc/x"}}}),
		"a graded variable": grant(service("volumes: ['~/a:/a']"), &schema.QuestionGrading{EnvFrom: []schema.EnvSource{{Type: "host_env", Names: []string{"T"}}}}),
	} {
		if before.Covers(after) {
			t.Errorf("%s: not asked about", name)
		}
	}
	files := service("hostname: h")
	if grant(files, creds(long+"a")).Covers(grant(files, creds(long+"b"))) {
		t.Error("a command that changed after the part shown is not asked about")
	}
}
