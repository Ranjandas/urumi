package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Ranjandas/urumi/internal/sandbox"
	"github.com/Ranjandas/urumi/internal/store"
)

func TestCleanupToolsRemovesOnlyUnusedTools(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	dbPath := filepath.Join(tmp, "urumi.db")
	declared, inSession, unused := strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("c", 64)

	// An installed pack whose scenario declares one tool, for another platform than this one.
	packDir := filepath.Join(tmp, "packs", "p")
	manifest := strings.Replace(keptLabScenarioYAML, "      driver: exec\n", "      driver: exec\n"+
		"      tools:\n        - name: tofu\n          version: \"1.11.2\"\n          files:\n"+
		"            plan9/amd64: { url: \"https://example.com/tofu\", sha256: "+declared+", size: 10 }\n", 1)
	if err := os.MkdirAll(packDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(packDir, "urumi.yaml"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.UpsertInstalledPack(context.Background(), &store.InstalledPackRecord{ID: "kept-lab", Title: "Kept lab", Version: "1.0.0", SourceType: "local", LocalPath: packDir}); err != nil {
		t.Fatal(err)
	}

	// Three downloaded tools, read-only as the cache keeps them.
	cache := filepath.Join(tmp, "tools")
	for _, sha := range []string{declared, inSession, unused} {
		files := filepath.Join(cache, sha, "files")
		if err := os.MkdirAll(files, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(files, "tool"), []byte("12345"), 0o555); err != nil {
			t.Fatal(err)
		}
		_ = os.Chmod(files, 0o555)
		_ = os.Chmod(filepath.Join(cache, sha), 0o555)
	}
	t.Cleanup(func() {
		_ = filepath.Walk(cache, func(p string, fi os.FileInfo, err error) error {
			if err == nil && fi.IsDir() {
				_ = os.Chmod(p, 0o755)
			}
			return nil
		})
	})
	// A session that uses a tool no installed pack declares any more.
	if err := sandbox.RecordTools(filepath.Join(tmp, "sessions", "s1"), []string{filepath.Join(cache, inSession, "files")}); err != nil {
		t.Fatal(err)
	}

	run := func(args ...string) string {
		t.Helper()
		cmd := newCleanupCmd()
		var out, errOut bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&errOut)
		cmd.SetArgs(append(args, "--tools", "--db", dbPath))
		if err := cmd.Execute(); err != nil {
			t.Fatalf("cleanup %v: %v\n%s%s", args, err, out.String(), errOut.String())
		}
		return out.String()
	}
	exists := func(sha string) bool {
		_, err := os.Stat(filepath.Join(cache, sha))
		return err == nil
	}

	if out := run("--dry-run"); !strings.Contains(out, unused) || strings.Contains(out, declared) || !exists(unused) {
		t.Fatalf("dry run should list only the unused tool and remove nothing:\n%s", out)
	}
	var rep struct {
		Removed []string `json:"removed"`
	}
	if err := json.Unmarshal([]byte(run("--yes", "--json")), &rep); err != nil {
		t.Fatal(err)
	}
	if len(rep.Removed) != 1 || rep.Removed[0] != unused {
		t.Fatalf("removed %v, want only %s", rep.Removed, unused)
	}
	if exists(unused) || !exists(declared) || !exists(inSession) {
		t.Fatalf("after cleanup: unused %v, declared %v, in session %v", exists(unused), exists(declared), exists(inSession))
	}
	if out := run("--yes"); !strings.Contains(out, "No unused tools") {
		t.Fatalf("second run: %s", out)
	}
}
