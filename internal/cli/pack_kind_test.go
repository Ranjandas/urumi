package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const cliScenario = `apiVersion: urumi.dev/v1beta1
kind: Scenario
metadata:
  id: ID
  title: Scenario ID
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

const cliPack = `apiVersion: urumi.dev/v1beta1
kind: Pack
metadata:
  id: cli-pack
  title: CLI Pack
  version: 0.1.0
`

func writeCLIFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// cliPackFixture is a pack with the scenarios alpha (in labs/alpha) and beta (in beta).
func cliPackFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	writeCLIFile(t, filepath.Join(root, "urumi.yaml"), cliPack)
	for id, sub := range map[string]string{"alpha": "labs/alpha", "beta": "beta"} {
		writeCLIFile(t, filepath.Join(root, sub, "urumi.yaml"), strings.ReplaceAll(cliScenario, "ID", id))
		writeCLIFile(t, filepath.Join(root, sub, "q1.md"), "Question")
	}
	return root
}

func runCLI(args ...string) (string, error) {
	cmd := NewRootCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), err
}

func TestPackValidateCLIValidatesAWholePack(t *testing.T) {
	root := cliPackFixture(t)
	out, err := runCLI("pack", "validate", root)
	if err != nil {
		t.Fatalf("pack validate: %v\n%s", err, out)
	}
	for _, want := range []string{"PASS", "(cli-pack v0.1.0)", "ok   labs/alpha (alpha v0.1.0)", "ok   beta (beta v0.1.0)"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}

	if err := os.Remove(filepath.Join(root, "beta", "q1.md")); err != nil {
		t.Fatal(err)
	}
	out, err = runCLI("pack", "validate", root)
	if err == nil || !strings.Contains(out, "FAIL beta") || !strings.Contains(out, "[beta/") {
		t.Errorf("a broken scenario in the pack: %v\n%s", err, out)
	}
}

func TestResolveScenarioDir(t *testing.T) {
	root := cliPackFixture(t)
	if _, err := resolveScenarioDir(root, ""); err == nil || !strings.Contains(err.Error(), "is a pack. Choose a scenario to test with --scenario") ||
		!strings.Contains(err.Error(), "alpha (labs/alpha)") || !strings.Contains(err.Error(), "beta (beta)") {
		t.Errorf("a pack without --scenario: %v", err)
	}
	if dir, err := resolveScenarioDir(root, "alpha"); err != nil || dir != filepath.Join(root, "labs", "alpha") {
		t.Errorf("--scenario alpha = %q, %v", dir, err)
	}
	if _, err := resolveScenarioDir(root, "gamma"); err == nil || !strings.Contains(err.Error(), `has no scenario "gamma"`) {
		t.Errorf("--scenario gamma: %v", err)
	}
	beta := filepath.Join(root, "beta")
	if dir, err := resolveScenarioDir(beta, ""); err != nil || dir != beta {
		t.Errorf("a scenario folder = %q, %v", dir, err)
	}
	if dir, err := resolveScenarioDir(beta, "beta"); err != nil || dir != beta {
		t.Errorf("a scenario folder with its own ID = %q, %v", dir, err)
	}
	if _, err := resolveScenarioDir(beta, "alpha"); err == nil || !strings.Contains(err.Error(), `is the scenario "beta", not "alpha"`) {
		t.Errorf("a scenario folder with another ID: %v", err)
	}
	empty := t.TempDir()
	writeCLIFile(t, filepath.Join(empty, "urumi.yaml"), cliPack)
	if _, err := resolveScenarioDir(empty, ""); err == nil || !strings.Contains(err.Error(), "no scenarios to test") {
		t.Errorf("an empty pack: %v", err)
	}
}

func TestPackTestCLIRefusesAPackWithoutAScenario(t *testing.T) {
	root := cliPackFixture(t)
	out, err := runCLI("pack", "test", root, "--trust")
	if err == nil || !strings.Contains(err.Error(), "--scenario") {
		t.Errorf("pack test <pack>: %v\n%s", err, out)
	}
}
