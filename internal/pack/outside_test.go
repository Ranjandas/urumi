package pack

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/Ranjandas/urumi/pkg/schema"
)

func TestWarnOutsidePaths(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "pack")
	for name, body := range map[string]string{
		"../secret.txt":      "x",
		"prompts/q1.md":      "x",
		"infra/compose.yaml": "services:\n  a:\n    build: ../app\n    volumes: [\"../../home:/x\"] # ../../not-this\n",
	} {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for link, target := range map[string]string{
		"prompts/out.md": "../../secret.txt", "inside.md": "prompts/q1.md", "gone": "../nowhere", "abs": "/etc/hosts",
	} {
		if err := os.Symlink(target, filepath.Join(dir, link)); err != nil {
			t.Skip("needs symbolic links")
		}
	}
	p := &schema.Scenario{}
	p.Infrastructure.Profiles = map[string]schema.ProfileSpec{"d": {
		Driver: "docker-compose",
		Config: map[string]any{"file": "infra/compose.yaml", "extra": []any{"../shared"}, "version": "1..2"},
		Hooks:  schema.HookGroups{PreStart: []schema.HookSpec{{Run: "sh ./x.sh && cat ../up"}, {Where: "target", Run: "cat ../up"}}},
	}}
	var warnings []Issue
	warnOutsidePaths(dir, p, &warnings)
	var got []string
	for _, w := range warnings {
		got = append(got, w.Path)
	}
	slices.Sort(got)
	want := []string{"abs", "gone", "infra/compose.yaml:4", "infrastructure.profiles.d.config.extra[0]", "infrastructure.profiles.d.hooks.pre_start[0].run", "prompts/out.md"}
	if !slices.Equal(got, want) {
		t.Fatalf("warnings for %q\nwant %q\n%+v", got, want, warnings)
	}
}
