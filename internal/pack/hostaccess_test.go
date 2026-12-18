package pack

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Ranjandas/urumi/pkg/schema"
)

func TestReviewForBundledPacks(t *testing.T) {
	cases := []struct {
		dir, profile string
		sandboxOn    bool
		state, why   string
		want         []string // each must appear in some item's text or details
		none         bool
	}{
		{dir: "../../packs/linux-ops-mini", state: StateContained, why: WhyContainers, none: true},
		{dir: "../../packs/kubernetes-ops-mini", profile: "minikube", state: StateContained, why: WhyContainers, none: true},
		{dir: "../../packs/kubernetes-ops-mini", profile: "docker", state: StateMore, why: WhyContainers, want: []string{"cluster: runs privileged"}},
		{dir: "../../packs/smoke-local", profile: "exec", state: StateUnsandboxed, why: WhyComputer, want: []string{
			"scripts that run as you", "up: ./infra/up.sh", "Opens a terminal", "<vars.WORKSPACE>",
			"after start, Seed smoke workspace", "Grading runs commands", "<outputs.workdir>/.smoke-secret",
			"see only these of your environment variables", "any file you can", "connect to the internet",
			"sandbox is off on this computer",
		}},
		{dir: "../../packs/smoke-local", profile: "exec", sandboxOn: true, state: StateContained, why: WhySandbox, want: []string{
			"scripts that run as you", "Urumi's sandbox", "only the lab's own folders", "only to this computer", "can't reach Docker",
		}},
	}
	for _, c := range cases {
		p, err := Load(c.dir)
		if err != nil {
			t.Fatal(err)
		}
		rv := Review(c.dir, p, c.profile, c.sandboxOn)
		name := fmt.Sprintf("%s %s (sandbox on: %v)", c.dir, c.profile, c.sandboxOn)
		if rv.State != c.state || rv.Why != c.why {
			t.Errorf("%s: state %s/%s, want %s/%s", name, rv.State, rv.Why, c.state, c.why)
		}
		if c.none {
			if len(rv.Items) != 0 {
				t.Errorf("%s: want nothing, got %+v", name, rv.Items)
			}
			// The app reads both lists, so an empty review must send [] rather than null.
			js, _ := json.Marshal(rv)
			if !strings.Contains(string(js), `"items":[]`) || !strings.Contains(string(js), `"areas":[]`) {
				t.Errorf("%s: empty review must send empty lists, got %s", name, js)
			}
			continue
		}
		var all []string
		for _, it := range rv.Items {
			if it.Area == "" || it.Level == "" {
				t.Errorf("%s: item without area or level: %+v", name, it)
			}
			all = append(all, it.Text)
			all = append(all, it.Details...)
		}
		text := strings.Join(all, "\n")
		for _, it := range rv.Items {
			if !c.sandboxOn && it.Area == AreaNetwork && strings.Contains(it.Text, "internet") && it.Level != LevelHigh {
				t.Errorf("%s: an open network while commands can read any file must be high risk", name)
			}
		}
		for _, w := range c.want {
			if !strings.Contains(text, w) {
				t.Errorf("%s: missing %q in:\n%s", name, w, text)
			}
		}
		if len(rv.Areas) == 0 {
			t.Errorf("%s: no areas", name)
		}
		if rv.State == StateMore && len(rv.Asks) == 0 {
			t.Errorf("%s: asks for more, but doesn't say what", name)
		}
	}
}

// TestReviewOfSandboxSettings checks the state, the asks and the area grants for each setting a profile
// can have.
func TestReviewOfSandboxSettings(t *testing.T) {
	scenario := func(spec *schema.SandboxSpec) *schema.Scenario {
		return &schema.Scenario{Infrastructure: schema.Infrastructure{
			DefaultProfile: "local",
			Profiles: map[string]schema.ProfileSpec{"local": {
				Driver:  "exec",
				Config:  map[string]any{"up": "./up.sh"},
				Sandbox: spec,
			}},
		}}
	}
	cases := []struct {
		name      string
		spec      *schema.SandboxSpec
		sandboxOn bool
		state     string
		why       string
		asks      []string
		grants    map[string]string
		high      []string // areas whose riskiest level must be high
	}{
		{"defaults", nil, true, StateContained, WhySandbox, nil,
			map[string]string{AreaPrograms: GrantLimited, AreaFiles: GrantLimited, AreaNetwork: GrantLimited, AreaSystem: GrantBlocked, AreaEnv: GrantAllowed}, nil},
		{"internet", &schema.SandboxSpec{Network: "internet"}, true, StateMore, WhySandbox, []string{"use the internet"},
			map[string]string{AreaNetwork: GrantAllowed, AreaFiles: GrantLimited}, []string{AreaEnv}},
		{"read", &schema.SandboxSpec{Read: []string{"~/.kube/config"}}, true, StateMore, WhySandbox, []string{"read ~/.kube/config"},
			map[string]string{AreaNetwork: GrantLimited, AreaFiles: GrantLimited}, nil},
		{"read and internet", &schema.SandboxSpec{Network: "internet", Read: []string{"~/.kube/config"}}, true, StateMore, WhySandbox,
			[]string{"use the internet", "read ~/.kube/config"}, map[string]string{AreaNetwork: GrantAllowed}, []string{AreaFiles, AreaNetwork}},
		{"docker", &schema.SandboxSpec{Docker: true}, true, StateMore, WhySandbox, []string{"use Docker"},
			map[string]string{AreaSystem: GrantAllowed}, []string{AreaSystem}},
		{"off", &schema.SandboxSpec{Off: true}, true, StateUnsandboxed, WhyPack, nil,
			map[string]string{AreaFiles: GrantAllowed, AreaNetwork: GrantAllowed, AreaSystem: GrantAllowed}, []string{AreaPrograms, AreaFiles, AreaNetwork}},
		{"sandbox off on the computer", nil, false, StateUnsandboxed, WhyComputer, nil,
			map[string]string{AreaFiles: GrantAllowed}, []string{AreaFiles, AreaNetwork}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rv := Review(t.TempDir(), scenario(c.spec), "", c.sandboxOn)
			if rv.State != c.state || rv.Why != c.why {
				t.Errorf("state %s/%s, want %s/%s", rv.State, rv.Why, c.state, c.why)
			}
			if !slices.Equal(rv.Asks, c.asks) {
				t.Errorf("asks %q, want %q", rv.Asks, c.asks)
			}
			got := map[string]AreaGrant{}
			for _, a := range rv.Areas {
				got[a.Area] = a
			}
			for area, grant := range c.grants {
				if got[area].Grant != grant {
					t.Errorf("%s: %q, want %q", area, got[area].Grant, grant)
				}
			}
			for _, area := range c.high {
				if got[area].Level != LevelHigh {
					t.Errorf("%s: level %q, want high", area, got[area].Level)
				}
			}
		})
	}
}

func TestGrantCovers(t *testing.T) {
	agreed := Grant{Internet: true, Read: []string{"~/.kube/config"}}
	cases := []struct {
		asked Grant
		want  bool
	}{
		{Grant{}, true},
		{Grant{Internet: true}, true},
		{Grant{Read: []string{"~/.kube/config"}}, true},
		{Grant{Read: []string{"~/.ssh"}}, false},
		{Grant{Docker: true}, false},
		{Grant{Off: true}, false},
	}
	for _, c := range cases {
		if got := agreed.Covers(c.asked); got != c.want {
			t.Errorf("%+v covers %+v = %v, want %v", agreed, c.asked, got, c.want)
		}
	}
	if !(Grant{Off: true}).Covers(Grant{Docker: true, Internet: true}) {
		t.Error("agreeing to no sandbox must cover everything")
	}
	if m := agreed.Merge(Grant{Docker: true, Read: []string{"~/.kube/config", "~/.aws"}}); !m.Docker || len(m.Read) != 2 || !m.Internet {
		t.Errorf("merge = %+v", m)
	}
}

func TestValidateSandboxSettings(t *testing.T) {
	cases := []struct {
		spec         schema.SandboxSpec
		issue, warns bool
	}{
		{schema.SandboxSpec{Network: "internet", Read: []string{"~/.kube/config", "/etc/ssl/certs"}}, false, false},
		{schema.SandboxSpec{Network: "wan"}, true, false},
		{schema.SandboxSpec{Read: []string{"~"}}, true, false},
		{schema.SandboxSpec{Read: []string{"~/"}}, true, false},
		{schema.SandboxSpec{Read: []string{"/"}}, true, false},
		{schema.SandboxSpec{Read: []string{".kube/config"}}, true, false},
		{schema.SandboxSpec{Read: []string{"~/.kube/*"}}, true, false},
		{schema.SandboxSpec{Read: []string{"$HOME/.kube"}}, true, false},
		{schema.SandboxSpec{Read: []string{"~/../other"}}, true, false},
		{schema.SandboxSpec{Docker: true}, false, true},
		{schema.SandboxSpec{Off: true}, false, true},
	}
	for _, c := range cases {
		var issues, warnings []Issue
		spec := c.spec
		checkSandboxSpec("sandbox", &spec, &issues, &warnings)
		if (len(issues) > 0) != c.issue || (len(warnings) > 0) != c.warns {
			t.Errorf("%+v: issues %v, warnings %v", c.spec, issues, warnings)
		}
	}
}

func TestComposeHostReach(t *testing.T) {
	pack := t.TempDir()
	if err := os.MkdirAll(filepath.Join(pack, "infra"), 0o755); err != nil {
		t.Fatal(err)
	}
	compose := `services:
  ok:
    image: x
    build:
      context: ..
      dockerfile: infra/Dockerfile
      additional_contexts:
        img: docker-image://alpine
        lib: ../lib
    volumes:
      - ../hooks:/opt/hooks:ro
      - data:/data
      - /anonymous
  okgit:
    build: https://github.com/example/app.git
  builder:
    build:
      context: ~/src
      dockerfile: /tmp/Dockerfile
      additional_contexts: ["home=../../..", "svc=service:ok"]
      ssh: [default]
  short:
    build: ../../elsewhere
  ext:
    extends:
      file: ../../base.yml
      service: x
  bad:
    image: x
    privileged: true
    network_mode: host
    pid: host
    cap_add: [SYS_ADMIN]
    devices: ["/dev/kvm"]
    security_opt: ["seccomp=unconfined"]
    env_file: ../../outside.env
    volumes:
      - /var/run/docker.sock:/var/run/docker.sock
      - ~/.ssh:/root/.ssh:ro
      - ${HOME}:/h
      - ../../up:/up
      - type: bind
        source: /etc
        target: /etc2
secrets:
  key:
    file: /home/me/.aws/credentials
  token:
    environment: GITHUB_TOKEN
volumes:
  data: {}
  homevol:
    driver_opts: {type: none, o: bind, device: /Users/me}
`
	if err := os.WriteFile(filepath.Join(pack, "infra", "compose.yaml"), []byte(compose), 0o644); err != nil {
		t.Fatal(err)
	}
	found := strings.Join(composeHostReach(pack, "./infra/compose.yaml"), "\n")
	for _, w := range []string{
		"bad: runs privileged", "network (network_mode: host)", "processes (pid: host)", "capabilities SYS_ADMIN",
		"devices /dev/kvm", "seccomp=unconfined", "environment file ../../outside.env", "Docker's socket",
		"mounts ~/.ssh", "mounts ${HOME}", "mounts ../../up", "mounts /etc", "secret key: reads /home/me/.aws/credentials",
		"volume homevol: is /Users/me",
		"builder: builds its image from ~/src", "builder: builds with the Dockerfile /tmp/Dockerfile",
		"builder: copies ../../.. from your computer", "builder: passes your SSH agent",
		"short: builds its image from ../../elsewhere", "ext: extends ../../base.yml",
		"secret token: reads your environment variable GITHUB_TOKEN",
	} {
		if !strings.Contains(found, w) {
			t.Errorf("missing %q in:\n%s", w, found)
		}
	}
	areas := map[string]bool{}
	for _, it := range composeHostItems(pack, "./infra/compose.yaml") {
		if it.Level != LevelHigh || it.ask == "" {
			t.Errorf("%s item is not high risk with an ask: %+v", it.Area, it)
		}
		areas[it.Area] = true
	}
	for _, a := range []string{AreaSystem, AreaFiles, AreaEnv, AreaNetwork} {
		if !areas[a] {
			t.Errorf("no %s item", a)
		}
	}
	if strings.Contains(found, "ok:") || strings.Contains(found, "okgit:") || strings.Contains(found, "service:ok") {
		t.Errorf("flagged a folder inside the pack or a named volume:\n%s", found)
	}
}
