package pack

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidateWarnsWhenEditorShowsTheWholeComputer(t *testing.T) {
	src := "../../skills/urumi-exam-author/references/starter-pack"
	raw, err := os.ReadFile(filepath.Join(src, "exam.yaml"))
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
	if err := os.WriteFile(filepath.Join(dir, "exam.yaml"), []byte(strings.Join(kept, "\n")), 0o644); err != nil {
		t.Fatal(err)
	}

	warned := func(path string) bool {
		rep, err := Validate(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range rep.Warnings {
			if strings.Contains(w.Message, "whole computer") {
				return true
			}
		}
		return false
	}
	if warned(src) {
		t.Error("warned about a pack that sets rootPath")
	}
	if !warned(dir) {
		t.Error("no warning for an exec target without rootPath")
	}
}
