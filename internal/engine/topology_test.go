package engine

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/Ranjandas/urumi/internal/pack"
)

func TestRenderExamContentSmokePack(t *testing.T) {
	packDir := filepath.Join("..", "..", "packs", "smoke-local")
	p, err := pack.Load(packDir)
	if err != nil {
		t.Fatalf("Load smoke-local: %v", err)
	}

	rc := RuntimeContext{
		Session: map[string]any{"id": "sess-123"},
		Targets: map[string]TargetInfo{
			"workstation": {ID: "workstation", Label: "Local Smoke", Host: "127.0.0.1"},
		},
		Outputs: map[string]any{
			"workdir":         "/tmp/urumi-smoke-sess-123",
			"expected_marker": "urumi-smoke-verified",
		},
		Vars: map[string]string{"SMOKE_SEEDED": "1"},
	}

	rendered, err := RenderExamContent(packDir, p, "exec", rc)
	if err != nil {
		t.Fatalf("RenderExamContent: %v", err)
	}
	if !strings.Contains(rendered.TopologyMarkdown, "/tmp/urumi-smoke-sess-123") {
		t.Fatalf("expected rendered topology markdown to contain workdir, got:\n%s", rendered.TopologyMarkdown)
	}
	if len(rendered.Questions) != 2 {
		t.Fatalf("expected 2 rendered questions, got %d", len(rendered.Questions))
	}
	q1 := rendered.Questions[0]
	if !strings.Contains(q1.ConnectionHint, "/tmp/urumi-smoke-sess-123") {
		t.Fatalf("unexpected rendered connectionHint: %q", q1.ConnectionHint)
	}
	chk, err := renderCheck(q1.ID, p.Questions[0].Grading.Checks[0], rc)
	if err != nil || chk.Path != "/tmp/urumi-smoke-sess-123/artifact.txt" {
		t.Fatalf("unexpected rendered check path: %q, %v", chk.Path, err)
	}
}

func TestRenderTemplateMissingKeyErrors(t *testing.T) {
	rc := RuntimeContext{
		Outputs: map[string]any{"present": "ok"},
	}
	if _, err := RenderTemplate("bad", "Missing ${{ .outputs.nope }}", rc); err == nil {
		t.Fatal("expected missingkey=error to fail on unknown output key")
	}
}
