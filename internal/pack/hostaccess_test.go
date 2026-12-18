package pack

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHostAccessForBundledPacks(t *testing.T) {
	cases := []struct {
		dir, profile string
		want         []string // each must appear in some item's text or details
		none         bool
	}{
		{dir: "../../packs/linux-ops-mini", none: true},
		{dir: "../../packs/kubernetes-ops-mini", profile: "minikube", none: true},
		{dir: "../../packs/kubernetes-ops-mini", profile: "docker", want: []string{"cluster: runs privileged"}},
		{dir: "../../packs/smoke-local", profile: "exec", want: []string{
			"scripts that run as you", "up: ./infra/up.sh", "Opens a terminal", "<vars.WORKSPACE>",
			"after start, Seed smoke workspace", "Grading runs commands", "<outputs.workdir>/.smoke-secret",
			"see only these of your environment variables", "any file you can", "connect to the internet",
		}},
	}
	for _, c := range cases {
		p, err := Load(c.dir)
		if err != nil {
			t.Fatal(err)
		}
		items := HostAccess(c.dir, p, c.profile)
		if c.none {
			if len(items) != 0 {
				t.Errorf("%s %s: want nothing, got %+v", c.dir, c.profile, items)
			}
			continue
		}
		var all []string
		for _, it := range items {
			if it.Area == "" || it.Level == "" {
				t.Errorf("%s %s: item without area or level: %+v", c.dir, c.profile, it)
			}
			all = append(all, it.Text)
			all = append(all, it.Details...)
		}
		text := strings.Join(all, "\n")
		for _, it := range items {
			if it.Area == AreaNetwork && strings.Contains(it.Text, "internet") && it.Level != LevelHigh {
				t.Errorf("%s %s: an open network while commands can read any file must be high risk", c.dir, c.profile)
			}
		}
		for _, w := range c.want {
			if !strings.Contains(text, w) {
				t.Errorf("%s %s: missing %q in:\n%s", c.dir, c.profile, w, text)
			}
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
    volumes:
      - ../hooks:/opt/hooks:ro
      - data:/data
      - /anonymous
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
	} {
		if !strings.Contains(found, w) {
			t.Errorf("missing %q in:\n%s", w, found)
		}
	}
	if strings.Contains(found, "ok:") {
		t.Errorf("flagged a folder inside the pack or a named volume:\n%s", found)
	}
}
