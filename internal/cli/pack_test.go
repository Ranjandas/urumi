package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Ranjandas/urumi/internal/pack"
)

func TestPackValidateCLI(t *testing.T) {
	dir := t.TempDir()
	manifest := `apiVersion: urumi.dev/v1beta1
kind: Scenario
metadata:
  id: cli-pack
  title: CLI Pack
  version: 0.1.0
settings:
  duration: 30m
  passingScore: 70
infrastructure:
  defaultProfile: local
  profiles:
    local:
      driver: exec
      targets:
        - id: host
          label: Host
          transport:
            type: local-pty
          capabilities:
            terminal: true
domains:
  - id: core
    title: Core
questions:
  - id: q1
    type: single_choice
    domain: core
    title: Q1
    weight: 100
    promptFile: ./q1.md
    options:
      - id: a
        text: Yes
      - id: b
        text: No
    answer:
      correct: ["a"]
`
	if err := os.WriteFile(filepath.Join(dir, "urumi.yaml"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "q1.md"), []byte("Question"), 0o600); err != nil {
		t.Fatal(err)
	}

	cmd := NewRootCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"pack", "validate", dir, "--json"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("expected pack validate to succeed, got: %v\n%s", err, out.String())
	}

	var rep pack.ValidationReport
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if !rep.Valid || rep.PackID != "cli-pack" {
		t.Fatalf("unexpected report: %+v", rep)
	}

	// Missing promptFile should fail with non-zero error
	_ = os.Remove(filepath.Join(dir, "q1.md"))
	cmd2 := NewRootCmd()
	var out2 bytes.Buffer
	cmd2.SetOut(&out2)
	cmd2.SetArgs([]string{"pack", "validate", dir})
	if err := cmd2.Execute(); err == nil {
		t.Fatal("expected pack validate to fail when q1.md is missing")
	}
	if !strings.Contains(out2.String(), "FAIL") {
		t.Fatalf("expected FAIL summary, got:\n%s", out2.String())
	}
}

func TestPackAndCatalogCLIWorkflow(t *testing.T) {
	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "urumi.db")
	packDir := filepath.Join(tmp, "my-cli-pack")
	_ = os.MkdirAll(packDir, 0o755)
	_ = os.WriteFile(filepath.Join(packDir, "q1.md"), []byte("Question"), 0o600)
	_ = os.WriteFile(filepath.Join(packDir, "urumi.yaml"), []byte(`apiVersion: urumi.dev/v1beta1
kind: Scenario
metadata:
  id: my-cli-pack
  title: My CLI Pack
  version: 0.2.0
settings:
  duration: 15m
  passingScore: 70
infrastructure:
  defaultProfile: local
  profiles:
    local:
      driver: exec
      targets:
        - id: host
          label: Host
          transport:
            type: local-pty
          capabilities:
            terminal: true
domains:
  - id: core
    title: Core
questions:
  - id: q1
    type: single_choice
    domain: core
    title: Q1
    weight: 100
    promptFile: ./q1.md
    options:
      - id: a
        text: Yes
      - id: b
        text: No
    answer:
      correct: ["a"]
`), 0o600)

	catPath := filepath.Join(tmp, "catalog.json")
	_ = os.WriteFile(catPath, []byte(`{
  "apiVersion": "urumi.dev/v1beta1",
  "kind": "Catalog",
  "metadata": { "name": "Local Catalog" },
  "packs": [
    { "id": "my-cli-pack", "title": "My CLI Pack", "version": "0.2.0", "source": "`+packDir+`" }
  ]
}`), 0o600)

	runCLI := func(args ...string) string {
		c := NewRootCmd()
		var out bytes.Buffer
		c.SetOut(&out)
		c.SetArgs(args)
		if err := c.Execute(); err != nil {
			t.Fatalf("urumi %v failed: %v", args, err)
		}
		return out.String()
	}

	out := runCLI("catalog", "add", catPath, "--db", dbPath)
	if !strings.Contains(out, "Subscribed Local Catalog") {
		t.Fatalf("unexpected catalog add output: %s", out)
	}
	out = runCLI("catalog", "sync", "--db", dbPath)
	if !strings.Contains(out, "Synced Local Catalog") {
		t.Fatalf("unexpected catalog sync output: %s", out)
	}
	out = runCLI("pack", "add", "my-cli-pack", "--db", dbPath)
	if !strings.Contains(out, "Installed my-cli-pack") {
		t.Fatalf("unexpected pack add output: %s", out)
	}
	out = runCLI("pack", "list", "--db", dbPath)
	if !strings.Contains(out, "my-cli-pack") {
		t.Fatalf("expected my-cli-pack in pack list: %s", out)
	}
	out = runCLI("pack", "remove", "my-cli-pack", "--db", dbPath)
	if !strings.Contains(out, "Removed my-cli-pack") {
		t.Fatalf("unexpected pack remove output: %s", out)
	}
}
