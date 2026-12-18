package pack

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidateRefusesAnEditorOnTheWholeComputer(t *testing.T) {
	src := "../../skills/urumi-exam-author/references/starter-pack"
	raw, err := os.ReadFile(filepath.Join(src, "urumi.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var kept []string
	removed := 0
	for line := range strings.SplitSeq(string(raw), "\n") {
		if strings.Contains(line, "rootPath:") {
			removed++
			continue
		}
		kept = append(kept, line)
	}
	if removed == 0 {
		t.Fatal("the starter pack no longer sets rootPath")
	}
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS(src)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "urumi.yaml"), []byte(strings.Join(kept, "\n")), 0o644); err != nil {
		t.Fatal(err)
	}

	refused := func(path string) bool {
		rep, err := Validate(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range rep.Issues {
			if strings.Contains(w.Message, "whole computer") {
				return true
			}
		}
		return false
	}
	if refused(src) {
		t.Error("refused a pack that sets rootPath")
	}
	if !refused(dir) {
		t.Error("no error for an exec target without rootPath")
	}
}
