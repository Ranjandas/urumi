package pack

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func writeManifest(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func header(kind, id string) string {
	return "apiVersion: urumi.dev/v1beta1\nkind: " + kind + "\nmetadata:\n  id: " + id + "\n  title: " + id + "\n"
}

func TestReadHeader(t *testing.T) {
	root := t.TempDir()
	cases := []struct {
		name    string
		file    string
		body    string
		kind    string
		wantErr string
	}{
		{"scenario", ManifestFileName, header(KindScenario, "a"), KindScenario, ""},
		{"pack", ManifestFileName, header(KindPack, "p"), KindPack, ""},
		{"collection", ManifestFileName, header(KindCollection, "c"), KindCollection, ""},
		{"old exam.yaml", LegacyManifestFileName, "apiVersion: urumi.dev/v1\nkind: ExamPack\n", "", "Rename it to urumi.yaml"},
		{"old kind in urumi.yaml", ManifestFileName, "apiVersion: urumi.dev/v1\nkind: ExamPack\n", "", "old format"},
		{"old apiVersion only", ManifestFileName, "apiVersion: urumi.dev/v1\nkind: Scenario\n", "", "old format"},
		{"future apiVersion", ManifestFileName, "apiVersion: urumi.dev/v2\nkind: Scenario\n", "", `apiVersion "urumi.dev/v2"`},
		{"no kind", ManifestFileName, "apiVersion: urumi.dev/v1beta1\n", "", "has no kind"},
		{"unknown kind", ManifestFileName, "apiVersion: urumi.dev/v1beta1\nkind: Track\n", "", `kind "Track"`},
		{"broken yaml", ManifestFileName, "kind: [", "", "parse urumi.yaml"},
		{"nothing", "", "", "", "no urumi.yaml"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(root, strings.ReplaceAll(tc.name, " ", "-"))
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			if tc.file != "" {
				writeManifest(t, dir, tc.file, tc.body)
			}
			h, err := ReadHeader(dir)
			if tc.wantErr == "" {
				if err != nil || h.Kind != tc.kind {
					t.Fatalf("ReadHeader = %+v, %v; want kind %s", h, err, tc.kind)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("ReadHeader error = %v, want it to contain %q", err, tc.wantErr)
			}
		})
	}
	var legacy *LegacyManifestError
	dir := filepath.Join(root, "old-exam.yaml")
	if _, err := ReadHeader(dir); !errors.As(err, &legacy) {
		t.Fatalf("exam.yaml should give a LegacyManifestError, got %v", err)
	}
	if _, err := ReadHeader(filepath.Join(root, "nothing")); !errors.Is(err, ErrNoManifest) {
		t.Fatalf("an empty folder should give ErrNoManifest, got %v", err)
	}
}

func TestLoadAcceptsOnlyScenarios(t *testing.T) {
	root := t.TempDir()
	good := filepath.Join(root, "good")
	writeManifest(t, good, ManifestFileName, header(KindScenario, "good"))
	if p, err := Load(good); err != nil || p.Metadata.ID != "good" {
		t.Fatalf("Load(scenario) = %+v, %v", p, err)
	}

	for name, body := range map[string]string{
		"a Pack, not a scenario":       header(KindPack, "p"),
		"a Collection, not a scenario": header(KindCollection, "c"),
		"old format":                   "apiVersion: urumi.dev/v1\nkind: ExamPack\nmetadata:\n  id: x\n",
	} {
		dir := filepath.Join(root, strings.ReplaceAll(name, " ", "-"))
		writeManifest(t, dir, ManifestFileName, body)
		var kindErr *KindError
		if _, err := Load(dir); !errors.As(err, &kindErr) || !strings.Contains(err.Error(), name) {
			t.Errorf("Load(%s) error = %v, want a KindError saying %q", dir, err, name)
		}
	}

	old := filepath.Join(root, "legacy")
	writeManifest(t, old, LegacyManifestFileName, "apiVersion: urumi.dev/v1\nkind: ExamPack\n")
	var legacy *LegacyManifestError
	if _, err := Load(old); !errors.As(err, &legacy) {
		t.Fatalf("Load(folder with exam.yaml) = %v, want LegacyManifestError", err)
	}
}

func TestValidateExplainsOldAndWrongManifests(t *testing.T) {
	root := t.TempDir()
	old := filepath.Join(root, "legacy")
	writeManifest(t, old, LegacyManifestFileName, "apiVersion: urumi.dev/v1\nkind: ExamPack\n")
	rep, err := Validate(old)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Valid || len(rep.Issues) != 1 || rep.Issues[0].Path != LegacyManifestFileName || !strings.Contains(rep.Issues[0].Message, "Rename it to urumi.yaml") {
		t.Fatalf("Validate(exam.yaml folder) = %+v", rep)
	}

	oldKind := filepath.Join(root, "old-kind")
	writeManifest(t, oldKind, ManifestFileName, "apiVersion: urumi.dev/v1\nkind: ExamPack\nmetadata:\n  id: x\n")
	rep, err = Validate(oldKind)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Valid || len(rep.Issues) != 1 || !strings.Contains(rep.Issues[0].Message, "kind: Scenario") {
		t.Fatalf("Validate(old kind) = %+v, want one clear issue", rep)
	}
}

func TestFindScenarios(t *testing.T) {
	root := t.TempDir()
	// A scenario at the top level, a pack with scenarios two levels down, a collection, an old exam.yaml folder, a
	// folder with an unknown kind, a hidden folder and one too deep to search.
	writeManifest(t, filepath.Join(root, "solo"), ManifestFileName, header(KindScenario, "solo"))
	writeManifest(t, filepath.Join(root, "bundle"), ManifestFileName, header(KindPack, "bundle"))
	writeManifest(t, filepath.Join(root, "bundle", "scenarios", "one"), ManifestFileName, header(KindScenario, "one"))
	writeManifest(t, filepath.Join(root, "bundle", "scenarios", "two"), ManifestFileName, header(KindScenario, "two"))
	writeManifest(t, filepath.Join(root, "bundle", "paths", "bootcamp"), ManifestFileName, header(KindCollection, "bootcamp"))
	// A scenario inside a scenario's folder is not searched for.
	writeManifest(t, filepath.Join(root, "solo", "nested"), ManifestFileName, header(KindScenario, "nested"))
	writeManifest(t, filepath.Join(root, "legacy"), LegacyManifestFileName, "apiVersion: urumi.dev/v1\nkind: ExamPack\n")
	writeManifest(t, filepath.Join(root, "odd"), ManifestFileName, "apiVersion: urumi.dev/v1beta1\nkind: Track\n")
	writeManifest(t, filepath.Join(root, ".hidden"), ManifestFileName, header(KindScenario, "hidden"))
	writeManifest(t, filepath.Join(root, "a", "b", "c", "deep"), ManifestFileName, header(KindScenario, "deep"))

	res := FindScenarios(root)
	slices.Sort(res.Scenarios)
	want := []string{
		filepath.Join("bundle", "scenarios", "one"),
		filepath.Join("bundle", "scenarios", "two"),
		"solo",
	}
	if !slices.Equal(res.Scenarios, want) {
		t.Fatalf("scenarios = %v, want %v", res.Scenarios, want)
	}
	problems := map[string]string{}
	for _, p := range res.Problems {
		problems[p.Subpath] = p.Err.Error()
	}
	if len(problems) != 2 || !strings.Contains(problems["legacy"], "Rename it to urumi.yaml") || !strings.Contains(problems["odd"], `kind "Track"`) {
		t.Fatalf("problems = %v", problems)
	}
	if res.Incomplete {
		t.Fatal("search should be complete")
	}
}

func TestFindScenariosAtTheRoot(t *testing.T) {
	root := t.TempDir()
	writeManifest(t, root, ManifestFileName, header(KindScenario, "top"))
	writeManifest(t, filepath.Join(root, "inner"), ManifestFileName, header(KindScenario, "inner"))
	if res := FindScenarios(root); !slices.Equal(res.Scenarios, []string{"."}) || len(res.Problems) != 0 {
		t.Fatalf("FindScenarios(scenario folder) = %+v, want only the folder itself", res)
	}
}
