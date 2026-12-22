package pack

import (
	"slices"
	"strings"
	"testing"

	"github.com/Ranjandas/urumi/pkg/schema"
)

func checksReview(driver string, spec *schema.SandboxSpec, g schema.QuestionGrading) HostReview {
	prof := schema.ProfileSpec{Driver: driver, Sandbox: spec, Env: &schema.EnvPolicy{Inherit: "allowlist"}}
	if driver == "exec" {
		prof.Config = map[string]any{"up": "true"}
	}
	return Review("", &schema.Scenario{
		Infrastructure: schema.Infrastructure{DefaultProfile: "d", Profiles: map[string]schema.ProfileSpec{"d": prof}},
		Questions:      []schema.Question{{ID: "q", Grading: &g}},
	}, "", true)
}

func TestReviewOfFilesThatChecksRead(t *testing.T) {
	for path, asks := range map[string]bool{
		"${{ .outputs.workdir }}/f":   false, // kept in the lab when it runs
		"${{ .vars.X }}":              false,
		"/etc/shadow":                 true,
		"relative/f":                  true,
		"<session.workspace>/../../f": true, // looks like a filled-in template, but is a path
	} {
		g := schema.QuestionGrading{EnvFrom: []schema.EnvSource{{Type: " File", Where: "host", Path: path}}}
		rv := checksReview("exec", nil, g)
		if (rv.State == StateMore) != asks || slices.Contains(rv.Checks.Files, path) != asks {
			t.Errorf("%s: state %s, files %q; want asked %v", path, rv.State, rv.Checks.Files, asks)
		}
		if !strings.Contains(details(rv), strings.Trim(readable(path), " ")) {
			t.Errorf("%s isn't shown:\n%s", path, details(rv))
		}
	}
}

func TestHostEnvIsListedWhateverItsTarget(t *testing.T) {
	rv := checksReview("exec", nil, schema.QuestionGrading{EnvFrom: []schema.EnvSource{{Type: "HOST_ENV", Where: "target", Target: "box", Names: []string{"TOKEN"}}}})
	if rv.State != StateMore || !slices.Contains(rv.Checks.Env, "TOKEN") {
		t.Errorf("state %s, env %q", rv.State, rv.Checks.Env)
	}
}

func TestReviewOfWhereChecksConnect(t *testing.T) {
	http := schema.CheckSpec{Probe: "http", URL: "https://example.com/x", Target: "box"}
	level := func(rv HostReview) string {
		for _, it := range rv.Items {
			if slices.Contains(it.Details, http.URL) {
				return it.Level
			}
		}
		return "missing"
	}
	internet := &schema.SandboxSpec{Network: "internet"}
	secret := []schema.EnvSource{{Type: "host_env", Names: []string{"TOKEN"}}}
	for _, driver := range []string{"exec", "docker-compose"} {
		for _, c := range []struct {
			spec  *schema.SandboxSpec
			env   []schema.EnvSource
			level string
			state string
		}{
			{nil, nil, LevelInfo, StateContained},
			{internet, nil, LevelCaution, StateMore},
			{internet, secret, LevelHigh, StateMore},
		} {
			rv := checksReview(driver, c.spec, schema.QuestionGrading{EnvFrom: c.env, Checks: []schema.CheckSpec{http}})
			if level(rv) != c.level || rv.State != c.state {
				t.Errorf("%s, %+v, %v: level %s, state %s; want %s, %s", driver, c.spec, c.env, level(rv), rv.State, c.level, c.state)
			}
			if c.spec != nil && (!rv.Grant.Internet || !slices.Contains(rv.Asks, "use the internet")) {
				t.Errorf("%s: not asked for the internet: %v, %+v", driver, rv.Asks, rv.Grant)
			}
		}
	}
}

func TestTheReviewDoesNotPromiseWhatContainersBreak(t *testing.T) {
	const promise = "can't leave it"
	hostCmd := schema.QuestionGrading{Checks: []schema.CheckSpec{{Probe: "command", Where: "host", Cmd: "true"}}}
	if text := details(checksReview("exec", nil, hostCmd)); !strings.Contains(text, promise) {
		t.Errorf("a local lab lost the sentence:\n%s", text)
	}
	if text := details(checksReview("docker-compose", nil, hostCmd)); strings.Contains(text, promise) {
		t.Errorf("a lab with containers has it:\n%s", text)
	}
}

func TestWarnRefusedChecks(t *testing.T) {
	p := &schema.Scenario{
		Infrastructure: schema.Infrastructure{Profiles: map[string]schema.ProfileSpec{
			"plain": {Driver: "docker-compose"}, "net": {Driver: "docker-compose", Sandbox: &schema.SandboxSpec{Network: "internet"}},
		}},
		Questions: []schema.Question{{Grading: &schema.QuestionGrading{Checks: []schema.CheckSpec{
			{Probe: "http", URL: "https://example.com/"},
			{Probe: "http", URL: "http://127.0.0.1:${{ .outputs.port }}/"},
			{Probe: "http", URL: "${{ .outputs.url }}"},
			{Probe: "port", Host: "192.168.49.2", Port: 1},
			{Probe: "file", Path: "${{ .outputs.workdir }}/../x"},
		}}}},
	}
	var got []Issue
	warnRefusedChecks(p, &got)
	if len(got) != 2 || !strings.Contains(got[0].Message, "profile plain") || !strings.Contains(got[1].Path, "checks[4].path") {
		t.Errorf("warnings: %+v", got)
	}
}

func TestWarnRefusedWebTabs(t *testing.T) {
	makeTarget := func(typ, host string) schema.TargetSpec {
		return schema.TargetSpec{
			ID:           "web",
			Transport:    schema.TransportSpec{Type: typ, Host: host},
			Capabilities: schema.TargetCapabilities{WebTab: true},
		}
	}
	check := func(driver string, spec *schema.SandboxSpec, tgt schema.TargetSpec) []Issue {
		p := &schema.Scenario{
			Infrastructure: schema.Infrastructure{Profiles: map[string]schema.ProfileSpec{
				"p": {Driver: driver, Sandbox: spec, Targets: []schema.TargetSpec{tgt}},
			}},
		}
		var got []Issue
		warnRefusedChecks(p, &got)
		return got
	}

	if got := check("terraform", nil, makeTarget("ssh", "example.com")); len(got) != 1 || got[0].Path != "infrastructure.profiles.p.targets[0].transport.host" {
		t.Errorf("terraform external without internet: %+v", got)
	}
	if got := check("terraform", &schema.SandboxSpec{Network: "internet"}, makeTarget("ssh", "example.com")); len(got) != 0 {
		t.Errorf("terraform external with internet: %+v", got)
	}
	for _, host := range []string{"169.254.169.254", "fd00:ec2::254", "fd20:ce::254", "100.100.100.200", "metadata.google.internal"} {
		for _, spec := range []*schema.SandboxSpec{nil, {Network: "internet"}, {Off: true}} {
			if got := check("terraform", spec, makeTarget("ssh", host)); len(got) != 1 || !strings.Contains(got[0].Message, "always refuses") {
				t.Errorf("metadata %s with %+v: %+v", host, spec, got)
			}
		}
	}
	for _, host := range []string{"127.0.0.1", "192.168.64.2", "${{ .outputs.host }}"} {
		if got := check("terraform", nil, makeTarget("ssh", host)); len(got) != 0 {
			t.Errorf("allowed host %s: %+v", host, got)
		}
	}
	if got := check("docker-compose", nil, makeTarget("ssh", "example.com")); len(got) != 0 {
		t.Errorf("docker-compose profile should not warn: %+v", got)
	}
	if got := check("terraform", nil, makeTarget("http-proxy", "example.com")); len(got) != 0 {
		t.Errorf("http-proxy target should not warn: %+v", got)
	}
}
