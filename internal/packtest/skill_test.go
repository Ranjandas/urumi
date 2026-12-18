package packtest

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	intdriver "github.com/Ranjandas/urumi/internal/driver"
	"github.com/Ranjandas/urumi/internal/pack"
	pkgdriver "github.com/Ranjandas/urumi/pkg/driver"
	"gopkg.in/yaml.v3"
)

func TestUrumiExamAuthorSkillFiles(t *testing.T) {
	skillRoot, err := filepath.Abs(filepath.Join("..", "..", "skills", "urumi-exam-author"))
	if err != nil {
		t.Fatalf("resolve skill root: %v", err)
	}

	raw, err := os.ReadFile(filepath.Join(skillRoot, "SKILL.md"))
	if err != nil {
		t.Fatalf("read SKILL.md: %v", err)
	}
	text := string(raw)
	if !strings.HasPrefix(text, "---\n") {
		t.Fatalf("SKILL.md must begin with YAML frontmatter (---)")
	}
	rest := strings.TrimPrefix(text, "---\n")
	idx := strings.Index(rest, "\n---\n")
	if idx < 0 {
		t.Fatalf("SKILL.md missing closing YAML frontmatter delimiter (---)")
	}

	var fm struct {
		Name        string `yaml:"name"`
		Description string `yaml:"description"`
	}
	if err := yaml.Unmarshal([]byte(rest[:idx]), &fm); err != nil {
		t.Fatalf("parse SKILL.md frontmatter: %v", err)
	}
	if fm.Name != "urumi-exam-author" {
		t.Fatalf("expected frontmatter name %q, got %q", "urumi-exam-author", fm.Name)
	}
	if strings.TrimSpace(fm.Description) == "" {
		t.Fatalf("expected non-empty SKILL.md frontmatter description")
	}

	for _, rel := range []string{
		filepath.Join("references", "schema-cheatsheet.md"),
		filepath.Join("references", "probes-and-envfrom.md"),
		filepath.Join("references", "starter-pack", "urumi.yaml"),
		filepath.Join("references", "starter-pack", "solutions", "solve-all.sh"),
	} {
		if st, err := os.Stat(filepath.Join(skillRoot, rel)); err != nil || st.IsDir() {
			t.Fatalf("expected skill asset %s to exist: %v", rel, err)
		}
	}
}

func TestSkillStarterPackEndToEnd(t *testing.T) {
	starterDir, err := filepath.Abs(filepath.Join("..", "..", "skills", "urumi-exam-author", "references", "starter-pack"))
	if err != nil {
		t.Fatalf("resolve starter-pack: %v", err)
	}

	valRep, err := pack.Validate(starterDir)
	if err != nil {
		t.Fatalf("pack.Validate starter-pack: %v", err)
	}
	if !valRep.Valid {
		t.Fatalf("expected starter-pack to validate cleanly, issues=%+v", valRep.Issues)
	}

	reg := pkgdriver.NewRegistry()
	if err := reg.Register(intdriver.NewExecDriver()); err != nil {
		t.Fatalf("register exec driver: %v", err)
	}

	var logs []string
	rep, err := Run(context.Background(), Options{
		PackDir:  starterDir,
		Profile:  "exec",
		Registry: reg,
		Log:      func(line string) { logs = append(logs, line) },
	})
	if err != nil {
		t.Fatalf("Run starter-pack failed: %v\nlogs:\n%s", err, strings.Join(logs, "\n"))
	}
	if !rep.Passed {
		t.Fatalf("expected starter-pack pack test to pass, reason=%q", rep.FailureReason)
	}
	if rep.BaselineReport == nil || rep.BaselineReport.Passed {
		t.Fatalf("expected failing baseline report, got %+v", rep.BaselineReport)
	}
	if rep.SolvedReport == nil || !rep.SolvedReport.Passed || rep.SolvedReport.Score != rep.SolvedReport.MaxScore {
		t.Fatalf("expected 100%% passing solved report, got %+v", rep.SolvedReport)
	}
}
