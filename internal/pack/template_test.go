package pack

import (
	"strings"
	"testing"

	"github.com/Ranjandas/urumi/pkg/schema"
)

func TestCheckTemplatesCoverEveryRenderedField(t *testing.T) {
	const bad = "${{ .State }}"
	for name, chk := range map[string]schema.CheckSpec{
		"cmd":         {Cmd: bad},
		"body":        {Body: bad},
		"workdir":     {Workdir: bad},
		"host":        {Host: bad},
		"name":        {Name: bad},
		"run":         {Run: bad},
		"headers":     {Headers: map[string]string{"X": bad}},
		"sourceFiles": {SourceFiles: []string{bad}},
		"envFrom":     {EnvFrom: []schema.EnvSource{{Path: bad}}},
		"assert":      {Assert: map[string]any{"any_of": []any{map[string]any{"stdout": bad}}}},
	} {
		var issues []Issue
		validateCheckTemplates(&issues, "c", chk, nil)
		if len(issues) != 1 || !strings.HasPrefix(issues[0].Path, "c."+name) {
			t.Errorf("%s: %+v", name, issues)
		}
	}
}

func TestDockerFormatPassesAndOldValuesAreReported(t *testing.T) {
	outputs := map[string]struct{}{"dir": {}}
	var issues []Issue
	validateTemplateText(&issues, "cmd", "docker inspect --format '{{.State.Running}}' web", outputs)
	if len(issues) != 0 {
		t.Errorf("docker format: %+v", issues)
	}
	validateTemplateText(&issues, "cmd", "ls {{ .outputs.dir }}", outputs)
	if len(issues) != 1 || !strings.Contains(issues[0].Message, "write ${{ .outputs.dir }}") {
		t.Errorf("old value: %+v", issues)
	}
}
