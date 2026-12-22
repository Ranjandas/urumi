package grader

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Ranjandas/urumi/pkg/driver"
	"github.com/Ranjandas/urumi/pkg/schema"
)

func TestINISectionWithTheNameOfAKey(t *testing.T) {
	for raw, want := range map[string]map[string]any{
		"a = 1\n[a]\nb = 2":           {"a": map[string]any{"b": "2"}},
		"a = 1\n[a]":                  {"a": map[string]any{}},
		"[a]\nb = 2\n[]\na = 1\n":     {"a": map[string]any{"b": "2"}},
		"[a]\nb = 2\n[c]\n[a]\nd = 3": {"a": map[string]any{"b": "2", "d": "3"}, "c": map[string]any{}},
	} {
		got, err := ParseContent("ini", raw)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%q = %v, %v; want %v", raw, got, err, want)
		}
	}
}

func TestLongLines(t *testing.T) {
	long := strings.Repeat("x", 100<<10)
	ini, err := ParseContent("ini", "[s]\na = "+long+"\nb = 2\n")
	if want := map[string]any{"s": map[string]any{"a": long, "b": "2"}}; err != nil || !reflect.DeepEqual(ini, want) {
		t.Errorf("the INI parser lost part of the file: %v", err)
	}
	if got := parseDotenv("A=" + long + "\nB=2\n"); got["A"] != long || got["B"] != "2" {
		t.Error("the dotenv parser lost part of the file")
	}
}

func TestShortValuesAreSecretOnlyWhenMarked(t *testing.T) {
	yes, no := true, false
	for _, c := range []struct {
		value  string
		secret *bool
		hidden bool
		short  bool
	}{
		{"1", nil, false, true},
		{"abc", nil, false, true},
		{"abcd", nil, true, false},
		{"1", &yes, true, false},
		{"abcd", &yes, true, false},
		{"1", &no, false, false},
		{"abcd", &no, false, false},
	} {
		path := filepath.Join(t.TempDir(), "value")
		if err := os.WriteFile(path, []byte(c.value), 0o600); err != nil {
			t.Fatal(err)
		}
		scrubber := NewScrubber()
		src := schema.EnvSource{Type: "file", Where: "host", Path: path, As: "VALUE", Secret: c.secret}
		pack := &schema.Scenario{
			Metadata: schema.Metadata{ID: "p"},
			Grading:  &schema.GradingConfig{EnvFrom: []schema.EnvSource{src}},
			Questions: []schema.Question{{ID: "q", Type: "lab", Weight: 1, Grading: &schema.QuestionGrading{
				Checks: []schema.CheckSpec{hostCheck("c", "true")},
			}}},
		}
		Grade(t.Context(), Options{PackDir: t.TempDir(), Mode: "practice", Pack: pack, Scrubber: scrubber})
		if hidden := scrubber.ScrubString("got "+c.value) == "got "+RedactedPlaceholder; hidden != c.hidden {
			t.Errorf("%q with secret %v: hidden = %v, want %v", c.value, c.secret, hidden, c.hidden)
		}
		if short := len(scrubber.ShortValues()) > 0; short != c.short {
			t.Errorf("%q with secret %v: reported as short = %v, want %v", c.value, c.secret, short, c.short)
		}
	}
}

func FuzzParseContent(f *testing.F) {
	for _, raw := range []string{"", "a = 1\n[a]\nb = 2", `{"a": [1, null]}`, "a: &x {b: *x}", "resource \"a\" \"b\" {\n c = d.e\n}\nresource \"a\" {}", "[[a]]\nb = 1", "? [a]\n: b"} {
		f.Add(raw)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		for _, format := range []string{"json", "yaml", "toml", "hcl", "ini", "lines"} {
			_, _ = ParseContent(format, raw)
		}
		parseDotenv(raw)
	})
}

func hostCheck(id, cmd string) schema.CheckSpec {
	return schema.CheckSpec{ID: id, Weight: 1, Probe: "command", Where: "host", Cmd: cmd, Assert: map[string]any{"exit_code": 0}}
}

func gradeChecks(t *testing.T, grading schema.QuestionGrading) QuestionResult {
	t.Helper()
	return GradeQuestion(t.Context(), QuestionOptions{
		PackDir:  t.TempDir(),
		Question: schema.Question{ID: "q", Type: "lab", Weight: 10, Grading: &grading},
	})
}

type crashingDriver struct{ driver.Driver }

func (crashingDriver) Exec(context.Context, driver.TargetEndpoint, driver.ExecRequest) (*driver.ExecResult, error) {
	panic("boom")
}

func TestCrashInACheckLeavesTheOthers(t *testing.T) {
	crashing := hostCheck("crash", "true")
	crashing.Where, crashing.Target = "target", "vm"
	withEnv := hostCheck("env", "true")
	withEnv.EnvFrom = []schema.EnvSource{{Type: "command", Where: "target", Target: "vm", Cmd: "x", As: "X"}}
	res := GradeQuestion(t.Context(), QuestionOptions{
		Question: schema.Question{ID: "q", Type: "lab", Weight: 10, Grading: &schema.QuestionGrading{
			Checks: []schema.CheckSpec{crashing, withEnv, hostCheck("fine", "true")},
		}},
		Driver:  crashingDriver{},
		Targets: map[string]driver.TargetEndpoint{"vm": {ID: "vm"}},
	})
	for _, c := range res.Checks[:2] {
		if c.Status != CheckStatusError || c.MaxScore != 1 || !strings.Contains(c.Error, "Urumi crashed") {
			t.Errorf("crashed check = %+v", c)
		}
	}
	if c := res.Checks[2]; !c.Passed {
		t.Errorf("the check after a crash = %+v", c)
	}
}

func TestHangingEnvFromStops(t *testing.T) {
	hang := []schema.EnvSource{{Type: "command", Where: "host", Cmd: "sleep 30", As: "TOKEN"}}
	old := defaultCheckTimeout
	defaultCheckTimeout = 300 * time.Millisecond
	t.Cleanup(func() { defaultCheckTimeout = old })
	question := func(id string, grading schema.QuestionGrading) schema.Question {
		grading.Checks = []schema.CheckSpec{hostCheck("c", "true")}
		return schema.Question{ID: id, Type: "lab", Weight: 1, Grading: &grading}
	}

	start := time.Now()
	rep := Grade(t.Context(), Options{Pack: &schema.Scenario{Questions: []schema.Question{
		question("own-limit", schema.QuestionGrading{Timeout: "200ms", EnvFrom: hang}),
		question("default", schema.QuestionGrading{EnvFrom: hang}),
		question("fine", schema.QuestionGrading{}),
	}}})
	for i, limit := range []string{"200ms", "300ms"} {
		if c := rep.Questions[i].Checks[0]; c.Status != CheckStatusError || !strings.Contains(c.Error, "did not finish within "+limit) {
			t.Errorf("%s: %+v", rep.Questions[i].QuestionID, c)
		}
	}
	if !rep.Questions[2].Passed {
		t.Errorf("a question without envFrom = %+v", rep.Questions[2])
	}

	rep = Grade(t.Context(), Options{Pack: &schema.Scenario{
		Grading:   &schema.GradingConfig{EnvFrom: hang},
		Questions: []schema.Question{question("q", schema.QuestionGrading{})},
	}})
	if c := rep.Questions[0].Checks[0]; !strings.Contains(c.Error, "did not finish within 300ms") {
		t.Errorf("scenario envFrom: %+v", c)
	}
	if took := time.Since(start); took > 10*time.Second {
		t.Errorf("grading took %s", took)
	}
}

func TestScriptScoreStaysWithinItsWeight(t *testing.T) {
	for _, tc := range []struct {
		payload     string
		weight      float64
		score       float64
		wantWarning bool
	}{
		{`{"passed": true}`, 4, 4, false},
		{`{"passed": false}`, 4, 0, false},
		{`{"passed": false, "score": 1}`, 4, 1, false},
		{`{"passed": true, "score": 50, "maxScore": 100}`, 4, 2, false},
		{`{"passed": true, "score": 500, "maxScore": 100}`, 4, 4, true},
		{`{"passed": true, "score": 500}`, 4, 4, true},
		{`{"passed": false, "score": -5, "maxScore": 10}`, 4, 0, true},
		{`{"passed": true, "score": 5, "maxScore": -1}`, 5, 5, false},
		{`{"passed": true}`, 0, 100, false},
	} {
		res := gradeChecks(t, schema.QuestionGrading{Checks: []schema.CheckSpec{
			{ID: "s", Weight: tc.weight, Probe: "script", Where: "host", Run: fmt.Sprintf("echo '%s'", tc.payload)},
		}})
		c, weight := res.Checks[0], tc.weight
		if weight == 0 {
			weight = 100
		}
		if c.Score != tc.score || c.MaxScore != weight || (c.Warning != "") != tc.wantWarning {
			t.Errorf("%s with weight %v: score %v of %v, warning %q", tc.payload, tc.weight, c.Score, c.MaxScore, c.Warning)
		}
		if res.Score < 0 || res.Score > 10 {
			t.Errorf("%s: the question scores %v of 10", tc.payload, res.Score)
		}
	}
}

func TestNothingRunsWithoutTheWorkdir(t *testing.T) {
	dir := t.TempDir()
	ran := filepath.Join(dir, "ran")
	for _, cmd := range []string{"touch " + ran, "false; touch " + ran, "false || touch " + ran, "false\ntouch " + ran} {
		for _, probe := range []string{"command", "script"} {
			chk := schema.CheckSpec{ID: "c", Weight: 1, Probe: probe, Where: "host", Cmd: cmd, Run: cmd, Workdir: filepath.Join(dir, "it's missing"),
				Assert: map[string]any{"exit_code": map[string]any{"neq": 0}}}
			c := gradeChecks(t, schema.QuestionGrading{Checks: []schema.CheckSpec{chk}}).Checks[0]
			if c.Status != CheckStatusFailed || c.MaxScore != 1 || !strings.Contains(c.Got, "it's missing doesn't exist") {
				t.Errorf("%s %q = %+v", probe, cmd, c)
			}
			if _, err := os.Stat(ran); err == nil {
				t.Fatalf("%s %q ran in another folder", probe, cmd)
			}
		}
	}

	// With the folder, the command runs in it, after the source files.
	if err := os.WriteFile(filepath.Join(dir, "env.sh"), []byte("NAME=x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	chk := hostCheck("c", `test "$NAME" = x && test -f env.sh`)
	chk.Workdir, chk.SourceFiles = dir, []string{"./env.sh", "./none.sh"}
	if c := gradeChecks(t, schema.QuestionGrading{Checks: []schema.CheckSpec{chk}}).Checks[0]; !c.Passed {
		t.Errorf("with the folder: %+v", c)
	}
}
