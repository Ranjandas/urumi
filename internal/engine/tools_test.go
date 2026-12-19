//go:build darwin || linux

package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Ranjandas/urumi/internal/sandbox"
	"github.com/Ranjandas/urumi/internal/toolcache"
	"github.com/Ranjandas/urumi/pkg/driver"
	"github.com/Ranjandas/urumi/pkg/schema"
)

// writeVersionedProgram writes a program that prints its version.
func writeVersionedProgram(t *testing.T, dir, name, version string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\necho \""+name+" v"+version+"\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

// toolServer serves one tool over HTTPS and returns the tool as a pack declares it, and a cache that
// downloads from it.
func toolServer(t *testing.T, name, version string) (schema.ToolSpec, *toolcache.Cache, *int) {
	t.Helper()
	body := []byte("#!/bin/sh\necho \"" + name + " v" + version + "\"\n")
	hits := 0
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	sum := sha256.Sum256(body)
	tool := schema.ToolSpec{
		Name:    name,
		Version: version,
		Files: map[string]schema.ToolFile{
			toolcache.Platform(): {URL: srv.URL + "/" + name, SHA256: hex.EncodeToString(sum[:]), Size: int64(len(body))},
		},
	}
	cache := toolcache.New(filepath.Join(t.TempDir(), "tools"))
	cache.Client = srv.Client()
	t.Cleanup(func() {
		// The cache is read-only; let the test remove it.
		_ = filepath.Walk(cache.Dir, func(p string, fi os.FileInfo, err error) error {
			if err == nil && fi.IsDir() {
				_ = os.Chmod(p, 0o755)
			}
			return nil
		})
	})
	return tool, cache, &hits
}

func TestToolsInPreflight(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	bin := filepath.Join(home, "local", "bin")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+"/usr/bin:/bin")

	run := func(t *testing.T, prof schema.ProfileSpec, cache *toolcache.Cache) driver.PreflightResult {
		t.Helper()
		results, err := RunPreflight(context.Background(), preflightDriver{}, driver.DriverConfig{Driver: prof.Driver}, t.TempDir(), t.TempDir(), prof, cache)
		if err != nil {
			t.Fatal(err)
		}
		return resultNamed(t, results, "tool."+prof.Tools[0].Name)
	}

	t.Run("not installed: downloads at Start", func(t *testing.T) {
		t.Setenv(sandbox.EnvVar, "")
		tool, cache, _ := toolServer(t, "urumi-tool-a", "1.11.2")
		r := run(t, schema.ProfileSpec{Driver: "exec", Tools: []schema.ToolSpec{tool}}, cache)
		if !r.OK || r.Download == nil || r.Download.Version != "1.11.2" || !strings.Contains(r.Message, "not installed") {
			t.Fatalf("want a download that doesn't block the scenario, got %+v", r)
		}
	})

	t.Run("installed where the sandbox can't run it: downloads, and says why", func(t *testing.T) {
		t.Setenv(sandbox.EnvVar, "")
		tool, cache, _ := toolServer(t, "urumi-tool-b", "1.11.2")
		writeVersionedProgram(t, bin, "urumi-tool-b", "1.11.2")
		r := run(t, schema.ProfileSpec{Driver: "exec", Tools: []schema.ToolSpec{tool}}, cache)
		if !r.OK || r.Download == nil || !strings.Contains(r.Message, bin) || !strings.Contains(r.Message, "sandbox") {
			t.Fatalf("want a download because the sandbox hides the installed copy, got %+v", r)
		}
	})

	t.Run("installed and new enough: the installed copy wins", func(t *testing.T) {
		t.Setenv(sandbox.EnvVar, "off")
		tool, cache, _ := toolServer(t, "urumi-tool-c", "1.11.2")
		tool.MinVersion = "1.6"
		writeVersionedProgram(t, bin, "urumi-tool-c", "1.8.0")
		r := run(t, schema.ProfileSpec{Driver: "exec", Tools: []schema.ToolSpec{tool}}, cache)
		if !r.OK || r.Download != nil || !strings.Contains(r.Message, "1.8.0") {
			t.Fatalf("want the installed copy, got %+v", r)
		}
	})

	t.Run("installed but too old: downloads, and says why", func(t *testing.T) {
		t.Setenv(sandbox.EnvVar, "off")
		tool, cache, _ := toolServer(t, "urumi-tool-d", "1.11.2")
		tool.MinVersion = "1.6"
		writeVersionedProgram(t, bin, "urumi-tool-d", "1.5.0")
		r := run(t, schema.ProfileSpec{Driver: "exec", Tools: []schema.ToolSpec{tool}}, cache)
		if !r.OK || r.Download == nil || !strings.Contains(r.Message, "version 1.5.0 is older than 1.6") {
			t.Fatalf("want a download because the installed copy is too old, got %+v", r)
		}
	})

	t.Run("minVersion defaults to the pinned version", func(t *testing.T) {
		t.Setenv(sandbox.EnvVar, "off")
		tool, cache, _ := toolServer(t, "urumi-tool-e", "1.11.2")
		writeVersionedProgram(t, bin, "urumi-tool-e", "1.10.0")
		r := run(t, schema.ProfileSpec{Driver: "exec", Tools: []schema.ToolSpec{tool}}, cache)
		if r.Download == nil || !strings.Contains(r.Message, "older than 1.11.2") {
			t.Fatalf("want a download, got %+v", r)
		}
	})

	t.Run("no download for this computer: checked as a program", func(t *testing.T) {
		t.Setenv(sandbox.EnvVar, "")
		tool, cache, _ := toolServer(t, "urumi-tool-f", "1.11.2")
		tool.Files = map[string]schema.ToolFile{"plan9/amd64": {}}
		r := run(t, schema.ProfileSpec{Driver: "exec", Tools: []schema.ToolSpec{tool}}, cache)
		if r.OK || !strings.Contains(r.Message, "no download") || r.FixHint == "" {
			t.Fatalf("want a failure that says how to install it, got %+v", r)
		}
	})

	t.Run("downloaded before: uses the cache", func(t *testing.T) {
		t.Setenv(sandbox.EnvVar, "")
		tool, cache, _ := toolServer(t, "urumi-tool-g", "1.11.2")
		if _, err := cache.Fetch(context.Background(), tool.Name, tool.Files[toolcache.Platform()], nil); err != nil {
			t.Fatal(err)
		}
		r := run(t, schema.ProfileSpec{Driver: "exec", Tools: []schema.ToolSpec{tool}}, cache)
		if !r.OK || r.Download != nil || !strings.Contains(r.Message, "Urumi downloaded") {
			t.Fatalf("want the cached copy, got %+v", r)
		}
	})

	t.Run("a tool replaces checks of the same program", func(t *testing.T) {
		t.Setenv(sandbox.EnvVar, "")
		tool, cache, _ := toolServer(t, "urumi-tool-h", "1.11.2")
		prof := schema.ProfileSpec{
			Driver:    "exec",
			Tools:     []schema.ToolSpec{tool},
			Preflight: &schema.ProfilePreflight{Binaries: []schema.BinaryReq{{Name: "urumi-tool-h"}}},
			Processes: []schema.ProcessSpec{{Name: "daemon", Command: []string{"urumi-tool-h", "serve"}}},
		}
		results, err := RunPreflight(context.Background(), preflightDriver{}, driver.DriverConfig{Driver: "exec"}, t.TempDir(), t.TempDir(), prof, cache)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range results {
			if r.Name == "binary.urumi-tool-h" || r.Name == "process.daemon" {
				t.Errorf("the tool is checked again as %s: %+v", r.Name, r)
			}
		}
	})
}

func TestFetchToolsPutsThemFirstOnPath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv(sandbox.EnvVar, "")
	t.Setenv("PATH", "/usr/bin:/bin")
	tool, cache, hits := toolServer(t, "urumi-tool-x", "2.0.0")
	prof := schema.ProfileSpec{Driver: "exec", Tools: []schema.ToolSpec{tool}}

	var progressed bool
	dirs, err := FetchTools(context.Background(), PlanTools(context.Background(), prof, cache), cache, func(name string, done, total int64) {
		progressed = name == "urumi-tool-x" && done == total
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(dirs) != 1 || !progressed {
		t.Fatalf("dirs = %v, progress reported = %v", dirs, progressed)
	}
	// Starting again downloads nothing.
	if _, err := FetchTools(context.Background(), PlanTools(context.Background(), prof, cache), cache, nil); err != nil || *hits != 1 {
		t.Fatalf("second start: err = %v, downloads = %d", err, *hits)
	}

	st := &SessionEnvState{HostEnv: map[string]string{}}
	ApplyToolDirs(st, dirs)
	ApplyToolDirs(st, dirs)
	want := dirs[0] + string(os.PathListSeparator) + "/usr/bin:/bin"
	if st.HostEnv["PATH"] != want {
		t.Fatalf("PATH = %q, want %q", st.HostEnv["PATH"], want)
	}

	// A session with only the variables it allows keeps its own PATH after the tools.
	clean := &SessionEnvState{CleanEnv: true, HostEnv: map[string]string{"PATH": "/opt/x"}}
	ApplyToolDirs(clean, dirs)
	if clean.HostEnv["PATH"] != dirs[0]+string(os.PathListSeparator)+"/opt/x" {
		t.Fatalf("clean PATH = %q", clean.HostEnv["PATH"])
	}

	// Hooks that set PATH don't push the tools off it.
	UpdateAfterPreStartHooks(st, prof, map[string]string{"PATH": "/hook/bin"})
	if !strings.HasPrefix(st.HostEnv["PATH"], dirs[0]+string(os.PathListSeparator)+"/hook/bin") {
		t.Fatalf("PATH after hooks = %q", st.HostEnv["PATH"])
	}

	// A session Urumi picks up again gets the tools it recorded.
	state := t.TempDir()
	if err := sandbox.RecordTools(state, dirs); err != nil {
		t.Fatal(err)
	}
	again, err := PrepareSessionEnvPass1(state, "s1", "p", t.TempDir(), "local", "30m", prof)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(again.HostEnv["PATH"], dirs[0]) {
		t.Fatalf("PATH after picking the session up again = %q", again.HostEnv["PATH"])
	}
}

func TestFormatSize(t *testing.T) {
	for n, want := range map[int64]string{512: "512 bytes", 2048: "2 KB", 3 << 20: "3.0 MB", 27262976: "26 MB", 3 << 30: "3.0 GB"} {
		if got := toolcache.FormatSize(n); got != want {
			t.Errorf("FormatSize(%d) = %q, want %q", n, got, want)
		}
	}
}
