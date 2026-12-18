package sandbox_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
)

// unsandboxed lists every function that starts a process without the sandbox, and why. Anything that
// runs a pack's command must go through the sandbox instead. When this test fails for a new function,
// either call sandbox.Wrap, WrapWith or Command in it, or add it here with the reason it is safe.
var unsandboxed = map[string]string{
	// Commands built here are sandboxed by their callers.
	"internal/engine/hooks.go:buildHostHookCmd": "executeHookAttempt sandboxes the command it returns",
	"pkg/driver/script.go:ScriptCommand":        "callers sandbox the command it returns",
	"internal/supervisor/daemon.go:RunDaemon":   "runs commands the supervisor's manager already sandboxed with sandbox.Command",

	// Urumi's own programs and tools, which run with fixed arguments, not the pack's commands.
	"internal/supervisor/manager.go:spawnSupervisor": "starts Urumi's own supervisor helper",
	"internal/engine/preflight.go:binaryVersion":     "a version check: a program name and a few fixed arguments, run in an empty folder",
	"internal/engine/preflight.go:dockerMemory":      "asks Docker for its memory",
	"internal/cli/ui.go:openBrowser":                 "opens the browser",
	"internal/packmgr/fetch.go:git":                  "runs git to download a pack",
	"pkg/driver/plugin/host.go:Launch":               "starts a driver plugin the person installed",

	// Drivers that run Docker, Terraform or a cluster tool. A container lab's commands run in its
	// containers; the Compose file's access to the computer is shown before the exam starts.
	"internal/driver/compose_driver.go:*":   "runs docker compose",
	"internal/driver/container_fs.go:*":     "runs docker exec and docker cp for the editor",
	"internal/driver/terraform_cli.go:*":    "pending: Terraform and OpenTofu labs move into the sandbox in step 6 of #16",
	"cmd/urumi-driver-kind/driver.go:*":     "the kind plugin runs kind, docker and kubectl",
	"cmd/urumi-driver-minikube/driver.go:*": "the minikube plugin runs minikube",

	// Pending.
	// The sandbox itself.
	"internal/sandbox/sandbox_linux.go:*":        "the sandbox's own stages, which start the command locked in",
	"internal/sandbox/sandbox_windows.go:*":      "starts the command in MXC's process container, and checks that MXC and sh can run",
	"internal/packtest/runner.go:runSolveScript": "pending: solution scripts often use Docker, so they move into the sandbox with its permissions in step 4 of #16",
}

func TestEveryProcessGoesThroughTheSandbox(t *testing.T) {
	root := filepath.Join("..", "..")
	seen := map[string]bool{}
	var problems []string
	for _, top := range []string{"internal", "pkg", "cmd"} {
		err := filepath.WalkDir(filepath.Join(root, top), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() && (d.Name() == "testdata" || d.Name() == "node_modules") {
				return filepath.SkipDir
			}
			if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			rel, _ := filepath.Rel(root, path)
			rel = filepath.ToSlash(rel)
			fset := token.NewFileSet()
			file, err := parser.ParseFile(fset, path, nil, 0)
			if err != nil {
				return err
			}
			for _, decl := range file.Decls {
				fn, ok := decl.(*ast.FuncDecl)
				if !ok || fn.Body == nil || !startsProcess(fn.Body) {
					continue
				}
				key := rel + ":" + fn.Name.Name
				if usesSandbox(fn.Body) {
					continue
				}
				if _, ok := unsandboxed[key]; ok {
					seen[key] = true
					continue
				}
				if _, ok := unsandboxed[rel+":*"]; ok {
					seen[rel+":*"] = true
					continue
				}
				problems = append(problems, key+" starts a process without the sandbox")
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	for key := range unsandboxed {
		if !seen[key] {
			problems = append(problems, key+" is listed as unsandboxed, but starts no process: remove it from the list")
		}
	}
	sort.Strings(problems)
	for _, p := range problems {
		t.Error(p)
	}
}

// processStarters are the calls that start or become another program.
var processStarters = map[string][]string{
	"exec":    {"Command", "CommandContext"},
	"os":      {"StartProcess"},
	"syscall": {"ForkExec", "StartProcess", "Exec"},
	"unix":    {"ForkExec", "Exec"},
}

// startsProcess reports whether body calls one of processStarters.
func startsProcess(body *ast.BlockStmt) bool {
	found := false
	ast.Inspect(body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		if sel, ok := call.Fun.(*ast.SelectorExpr); ok {
			if pkg, ok := sel.X.(*ast.Ident); ok && slices.Contains(processStarters[pkg.Name], sel.Sel.Name) {
				found = true
			}
		}
		return !found
	})
	return found
}

// usesSandbox reports whether body calls sandbox.Wrap, sandbox.WrapWith or sandbox.Command.
func usesSandbox(body *ast.BlockStmt) bool {
	found := false
	ast.Inspect(body, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok {
			if pkg, ok := sel.X.(*ast.Ident); ok && pkg.Name == "sandbox" {
				switch sel.Sel.Name {
				case "Wrap", "WrapWith", "Command":
					found = true
				}
			}
		}
		return !found
	})
	return found
}
