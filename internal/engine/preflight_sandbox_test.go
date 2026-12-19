//go:build darwin || linux

package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Ranjandas/urumi/internal/sandbox"
	"github.com/Ranjandas/urumi/pkg/driver"
	"github.com/Ranjandas/urumi/pkg/schema"
)

func writeProgram(t *testing.T, dir, name string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

func resultNamed(t *testing.T, results []driver.PreflightResult, name string) driver.PreflightResult {
	t.Helper()
	for _, r := range results {
		if r.Name == name {
			return r
		}
	}
	t.Fatalf("no result %q in %+v", name, results)
	return driver.PreflightResult{}
}

// A program in the home folder is on the person's PATH, but the sandbox can't run it. The check on
// the scenario page must say so, instead of passing and letting the lab fail at Start (#90).
func TestPreflightCatchesProgramsTheSandboxHides(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv(sandbox.EnvVar, "")
	bin := filepath.Join(home, "local", "bin")
	writeProgram(t, bin, "urumi-test-tool")
	writeProgram(t, bin, "urumi-test-daemon")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+"/usr/bin:/bin")

	local := func() schema.ProfileSpec {
		return schema.ProfileSpec{
			Driver:    "exec",
			Preflight: &schema.ProfilePreflight{Binaries: []schema.BinaryReq{{Name: "urumi-test-tool"}}},
			Processes: []schema.ProcessSpec{{Name: "daemon", Command: []string{"urumi-test-daemon", "serve"}}},
		}
	}
	run := func(prof schema.ProfileSpec, pf *schema.Preflight) []driver.PreflightResult {
		t.Helper()
		results, err := RunPreflight(context.Background(), preflightDriver{}, driver.DriverConfig{Driver: prof.Driver, Preflight: pf}, t.TempDir(), t.TempDir(), prof, nil)
		if err != nil {
			t.Fatal(err)
		}
		return results
	}

	t.Run("a local profile's program and process", func(t *testing.T) {
		results := run(local(), nil)
		for _, name := range []string{"binary.urumi-test-tool", "process.daemon"} {
			r := resultNamed(t, results, name)
			if r.OK {
				t.Errorf("%s passed, but the sandbox can't run it: %+v", name, r)
			}
			if !strings.Contains(r.Message, bin) || !strings.Contains(r.Message, "sandbox") {
				t.Errorf("%s should say where it is and that the sandbox can't run it: %q", name, r.Message)
			}
			if !strings.Contains(r.FixHint, "home folder") {
				t.Errorf("%s should say where to install it instead: %q", name, r.FixHint)
			}
		}
	})

	t.Run("a process whose program is also listed is reported once", func(t *testing.T) {
		prof := local()
		prof.Preflight.Binaries = append(prof.Preflight.Binaries, schema.BinaryReq{Name: "urumi-test-daemon"})
		results := run(prof, nil)
		if r := resultNamed(t, results, "binary.urumi-test-daemon"); r.OK {
			t.Errorf("passed, but the sandbox can't run it: %+v", r)
		}
		for _, r := range results {
			if r.Name == "process.daemon" {
				t.Errorf("the process repeats the binary's result: %+v", r)
			}
		}
	})

	t.Run("a scenario-wide program, for a local profile", func(t *testing.T) {
		prof := local()
		prof.Preflight = nil
		results := run(prof, &schema.Preflight{Binaries: []schema.BinaryReq{{Name: "urumi-test-tool"}}})
		if r := resultNamed(t, results, "binary.urumi-test-tool"); r.OK {
			t.Errorf("passed, but the sandbox can't run it: %+v", r)
		}
	})

	t.Run("a missing program says it is missing", func(t *testing.T) {
		prof := local()
		prof.Preflight.Binaries = []schema.BinaryReq{{Name: "urumi-test-not-installed"}}
		r := resultNamed(t, run(prof, nil), "binary.urumi-test-not-installed")
		if r.OK || !strings.Contains(r.Message, "not found") {
			t.Errorf("want a not-found failure, got %+v", r)
		}
	})

	t.Run("with the sandbox off", func(t *testing.T) {
		t.Setenv(sandbox.EnvVar, "off")
		results := run(local(), nil)
		for _, name := range []string{"binary.urumi-test-tool", "process.daemon"} {
			if r := resultNamed(t, results, name); !r.OK {
				t.Errorf("%s failed, but nothing hides it: %+v", name, r)
			}
		}
	})

	t.Run("a profile that turns the sandbox off", func(t *testing.T) {
		prof := local()
		prof.Sandbox = &schema.SandboxSpec{Off: true}
		results := run(prof, nil)
		for _, name := range []string{"binary.urumi-test-tool", "process.daemon"} {
			if r := resultNamed(t, results, name); !r.OK {
				t.Errorf("%s failed, but this profile runs without the sandbox: %+v", name, r)
			}
		}
	})

	t.Run("a container profile looks programs up as before", func(t *testing.T) {
		prof := schema.ProfileSpec{Driver: "docker-compose"}
		results := run(prof, &schema.Preflight{Binaries: []schema.BinaryReq{{Name: "urumi-test-tool"}}})
		if r := resultNamed(t, results, "binary.urumi-test-tool"); !r.OK {
			t.Errorf("failed, but a container profile doesn't run it in the sandbox: %+v", r)
		}
	})

	t.Run("a process named by its path in the pack", func(t *testing.T) {
		packDir := filepath.Join(home, "packs", "p")
		writeProgram(t, filepath.Join(packDir, "bin"), "run")
		prof := schema.ProfileSpec{Driver: "exec", Processes: []schema.ProcessSpec{{Name: "run", Command: []string{"./bin/run"}}}}
		if r := resultNamed(t, PreflightProcesses(packDir, prof), "process.run"); !r.OK {
			t.Errorf("a pack's own program can run in the sandbox, even when the pack is in the home folder: %+v", r)
		}
	})
}

func TestProfilePreflightAddsToTheScenarioWideOne(t *testing.T) {
	scenario := &schema.Preflight{Binaries: []schema.BinaryReq{{Name: "git"}, {Name: "tofu", MinVersion: "1.6"}}}
	profile := &schema.ProfilePreflight{Binaries: []schema.BinaryReq{{Name: "tofu", MinVersion: "1.11"}, {Name: "gopherstack"}}}

	got := preflightBinaries(scenario, profile)
	var names []string
	for _, b := range got {
		names = append(names, b.Name+"@"+b.MinVersion)
	}
	if want := "tofu@1.11 gopherstack@ git@"; strings.Join(names, " ") != want {
		t.Errorf("got %q, want %q: the profile's tofu replaces the scenario's", strings.Join(names, " "), want)
	}
	if got := preflightBinaries(nil, nil); len(got) != 0 {
		t.Errorf("no preflight should ask for nothing, got %+v", got)
	}
	if got := preflightBinaries(scenario, nil); len(got) != 2 {
		t.Errorf("a profile without preflight keeps the scenario's, got %+v", got)
	}
}
