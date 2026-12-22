package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Ranjandas/urumi/internal/engine"
	"github.com/Ranjandas/urumi/internal/store"
	"github.com/Ranjandas/urumi/pkg/driver"
)

func createFSTestPack(t *testing.T, rootJail string) string {
	t.Helper()
	packDir := t.TempDir()
	manifest := fmt.Sprintf(`apiVersion: urumi.dev/v1beta1
kind: Scenario
metadata:
  id: fs-test-pack
  title: "TargetFS Test Pack"
  version: "1.0.0"
settings:
  duration: "10m"
  passingScore: 70
  modes:
    practice:
      enabled: true
infrastructure:
  defaultProfile: local
  profiles:
    local:
      driver: exec
      config:
        up: "echo ready"
        down: "echo down"
      targets:
        - id: local
          label: "Local Root"
          default: true
          transport:
            type: local-pty
          capabilities:
            terminal: true
            editor:
              enabled: true
              rootPath: %q
domains:
  - id: core
    title: Core
    weight: 100
questions:
  - id: q1
    type: practical
    domain: core
    title: "Edit file"
    weight: 100
    promptFile: "./q1.md"
    checks:
      - id: c1
        title: "Always true"
        weight: 100
        run: "true"
        assert:
          exitCode: 0
`, rootJail)

	if err := os.WriteFile(filepath.Join(packDir, "q1.md"), []byte("Edit files cleanly.\n"), 0o644); err != nil {
		t.Fatalf("write q1.md: %v", err)
	}
	if err := os.WriteFile(filepath.Join(packDir, "urumi.yaml"), []byte(manifest), 0o644); err != nil {
		t.Fatalf("write urumi.yaml: %v", err)
	}
	return packDir
}

func TestTargetFSRoutesAndTraversalProtection(t *testing.T) {
	jailDir := t.TempDir()
	packDir := createFSTestPack(t, jailDir)
	srv, baseURL, _ := newTestServer(t, []string{packDir})

	doJSON := func(method, endpoint string, body any) (int, []byte) {
		var rdr *bytes.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rdr = bytes.NewReader(b)
		} else {
			rdr = bytes.NewReader(nil)
		}
		req, _ := http.NewRequest(method, baseURL+endpoint, rdr)
		req.Header.Set("Authorization", "Bearer "+srv.Token())
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, endpoint, err)
		}
		defer resp.Body.Close()
		var buf bytes.Buffer
		_, _ = buf.ReadFrom(resp.Body)
		return resp.StatusCode, buf.Bytes()
	}

	status, raw := doJSON(http.MethodPost, "/api/sessions", map[string]any{
		"packId":  "fs-test-pack",
		"profile": "local",
		"mode":    "practice",
	})
	if status != http.StatusCreated {
		t.Fatalf("create session failed: %d %s", status, string(raw))
	}
	var detail struct {
		Session struct {
			ID string `json:"id"`
		} `json:"session"`
	}
	_ = json.Unmarshal(raw, &detail)
	sid := detail.Session.ID

	baseFS := "/api/sessions/" + sid + "/targets/local/fs"

	// Mkdir
	status, raw = doJSON(http.MethodPost, baseFS+"/mkdir", map[string]string{"path": "sub/dir"})
	if status != http.StatusOK {
		t.Fatalf("mkdir failed: %d %s", status, string(raw))
	}

	// Write (PUT and POST)
	status, raw = doJSON(http.MethodPut, baseFS+"/write", map[string]any{
		"path":    "sub/dir/main.tf",
		"content": "resource \"null_resource\" \"test\" {}\n",
	})
	if status != http.StatusOK {
		t.Fatalf("write failed: %d %s", status, string(raw))
	}

	// Read JSON
	status, raw = doJSON(http.MethodGet, baseFS+"/read?path="+url.QueryEscape("sub/dir/main.tf"), nil)
	if status != http.StatusOK || !strings.Contains(string(raw), "null_resource") {
		t.Fatalf("read JSON failed: %d %s", status, string(raw))
	}

	// Read raw bytes
	status, raw = doJSON(http.MethodGet, baseFS+"/read?path="+url.QueryEscape("sub/dir/main.tf")+"&raw=1", nil)
	if status != http.StatusOK || !strings.HasPrefix(string(raw), "resource ") {
		t.Fatalf("read raw failed: %d %s", status, string(raw))
	}

	// List
	status, raw = doJSON(http.MethodGet, baseFS+"/list?path="+url.QueryEscape("sub/dir"), nil)
	if status != http.StatusOK || !strings.Contains(string(raw), `"main.tf"`) {
		t.Fatalf("list failed: %d %s", status, string(raw))
	}

	// CreateOnly must reject existing file with 409 and preserve original content.
	status, raw = doJSON(http.MethodPut, baseFS+"/write", map[string]any{
		"path":       "sub/dir/main.tf",
		"content":    "",
		"createOnly": true,
	})
	if status != http.StatusConflict {
		t.Fatalf("expected 409 Conflict for createOnly on existing file, got %d: %s", status, string(raw))
	}
	status, raw = doJSON(http.MethodGet, baseFS+"/read?path="+url.QueryEscape("sub/dir/main.tf")+"&raw=1", nil)
	if status != http.StatusOK || !strings.HasPrefix(string(raw), "resource ") {
		t.Fatalf("existing file content lost after 409 conflict: %d %q", status, string(raw))
	}

	// CreateOnly succeeds for new nested file.
	status, raw = doJSON(http.MethodPut, baseFS+"/write", map[string]any{
		"path":       "sub/dir/new.tf",
		"content":    "",
		"createOnly": true,
	})
	if status != http.StatusOK {
		t.Fatalf("expected 200 for createOnly on new file, got %d: %s", status, string(raw))
	}

	// Normal save (without createOnly) still overwrites existing file.
	status, raw = doJSON(http.MethodPut, baseFS+"/write", map[string]any{
		"path":    "sub/dir/main.tf",
		"content": "updated = true\n",
	})
	if status != http.StatusOK {
		t.Fatalf("expected 200 overwriting existing file, got %d: %s", status, string(raw))
	}

	// Rename a file, and refuse to rename over one that exists.
	status, raw = doJSON(http.MethodPost, baseFS+"/rename", map[string]string{"from": "sub/dir/new.tf", "to": "sub/dir/renamed.tf"})
	if status != http.StatusOK {
		t.Fatalf("rename failed: %d %s", status, string(raw))
	}
	if _, err := os.Stat(filepath.Join(jailDir, "sub/dir/renamed.tf")); err != nil {
		t.Fatalf("renamed file missing: %v", err)
	}
	status, raw = doJSON(http.MethodPost, baseFS+"/rename", map[string]string{"from": "sub/dir/renamed.tf", "to": "sub/dir/main.tf"})
	if status != http.StatusConflict {
		t.Fatalf("expected 409 renaming onto an existing file, got %d: %s", status, string(raw))
	}
	status, raw = doJSON(http.MethodGet, baseFS+"/read?path="+url.QueryEscape("sub/dir/main.tf")+"&raw=1", nil)
	if status != http.StatusOK || string(raw) != "updated = true\n" {
		t.Fatalf("rename clash changed the existing file: %d %q", status, string(raw))
	}
	status, raw = doJSON(http.MethodPost, baseFS+"/rename", map[string]string{"from": "sub/dir/missing.tf", "to": "sub/dir/other.tf"})
	if status != http.StatusNotFound {
		t.Fatalf("expected 404 renaming a missing file, got %d: %s", status, string(raw))
	}

	// Delete a file, then a folder with everything in it.
	status, raw = doJSON(http.MethodPost, baseFS+"/delete", map[string]string{"path": "sub/dir/renamed.tf"})
	if status != http.StatusOK {
		t.Fatalf("delete file failed: %d %s", status, string(raw))
	}
	if _, err := os.Stat(filepath.Join(jailDir, "sub/dir/renamed.tf")); !os.IsNotExist(err) {
		t.Fatalf("deleted file still there: %v", err)
	}
	status, raw = doJSON(http.MethodPost, baseFS+"/delete", map[string]string{"path": "sub/dir/renamed.tf"})
	if status != http.StatusNotFound {
		t.Fatalf("expected 404 deleting a missing file, got %d: %s", status, string(raw))
	}
	status, raw = doJSON(http.MethodPost, baseFS+"/delete", map[string]string{"path": "sub"})
	if status != http.StatusOK {
		t.Fatalf("delete folder failed: %d %s", status, string(raw))
	}
	if _, err := os.Stat(filepath.Join(jailDir, "sub")); !os.IsNotExist(err) {
		t.Fatalf("deleted folder still there: %v", err)
	}

	// The top folder itself can be neither deleted nor renamed.
	for _, root := range []string{".", "/", jailDir} {
		if code, body := doJSON(http.MethodPost, baseFS+"/delete", map[string]string{"path": root}); code != http.StatusBadRequest {
			t.Fatalf("expected 400 deleting the root %q, got %d: %s", root, code, string(body))
		}
		if code, body := doJSON(http.MethodPost, baseFS+"/rename", map[string]string{"from": root, "to": "elsewhere"}); code != http.StatusBadRequest {
			t.Fatalf("expected 400 renaming the root %q, got %d: %s", root, code, string(body))
		}
	}
	if _, err := os.Stat(jailDir); err != nil {
		t.Fatalf("root folder gone: %v", err)
	}

	// Traversal attempts must return 400 Bad Request across all endpoints.
	traversal := "../../etc/passwd"
	if code, body := doJSON(http.MethodGet, baseFS+"/list?path="+url.QueryEscape(traversal), nil); code != http.StatusBadRequest {
		t.Fatalf("expected 400 on traversal list, got %d: %s", code, string(body))
	}
	if code, body := doJSON(http.MethodGet, baseFS+"/read?path="+url.QueryEscape(traversal), nil); code != http.StatusBadRequest {
		t.Fatalf("expected 400 on traversal read, got %d: %s", code, string(body))
	}
	if code, body := doJSON(http.MethodPost, baseFS+"/write", map[string]any{"path": traversal, "content": "x"}); code != http.StatusBadRequest {
		t.Fatalf("expected 400 on traversal write, got %d: %s", code, string(body))
	}
	if code, body := doJSON(http.MethodPost, baseFS+"/mkdir", map[string]any{"path": traversal}); code != http.StatusBadRequest {
		t.Fatalf("expected 400 on traversal mkdir, got %d: %s", code, string(body))
	}
	if code, body := doJSON(http.MethodPost, baseFS+"/delete", map[string]any{"path": traversal}); code != http.StatusBadRequest {
		t.Fatalf("expected 400 on traversal delete, got %d: %s", code, string(body))
	}
	if code, body := doJSON(http.MethodPost, baseFS+"/rename", map[string]any{"from": "main.tf", "to": traversal}); code != http.StatusBadRequest {
		t.Fatalf("expected 400 on traversal rename target, got %d: %s", code, string(body))
	}
	if code, body := doJSON(http.MethodPost, baseFS+"/rename", map[string]any{"from": traversal, "to": "x"}); code != http.StatusBadRequest {
		t.Fatalf("expected 400 on traversal rename source, got %d: %s", code, string(body))
	}
}

type nonExclusiveTargetFS struct {
	files map[string][]byte
}

func (f *nonExclusiveTargetFS) List(_ context.Context, _ string) ([]driver.FileEntry, error) {
	return nil, nil
}

func (f *nonExclusiveTargetFS) Stat(_ context.Context, path string) (*driver.FileStat, error) {
	data, ok := f.files[path]
	if !ok {
		return nil, os.ErrNotExist
	}
	return &driver.FileStat{Path: path, Size: int64(len(data)), ModAt: time.Now().UTC()}, nil
}

func (f *nonExclusiveTargetFS) ReadFile(_ context.Context, path string) ([]byte, error) {
	data, ok := f.files[path]
	if !ok {
		return nil, os.ErrNotExist
	}
	return data, nil
}

func (f *nonExclusiveTargetFS) WriteFile(_ context.Context, path string, data []byte, _ uint32) error {
	f.files[path] = append([]byte(nil), data...)
	return nil
}

func (f *nonExclusiveTargetFS) MkdirAll(_ context.Context, _ string) error {
	return nil
}

type mockFSDriver struct {
	fs driver.TargetFS
}

func (d *mockFSDriver) Metadata(_ context.Context) (driver.DriverMetadata, error) {
	return driver.DriverMetadata{Name: "mock-nonexclusive", Version: "1.0.0"}, nil
}
func (d *mockFSDriver) Preflight(_ context.Context, _ driver.DriverConfig) ([]driver.PreflightResult, error) {
	return nil, nil
}
func (d *mockFSDriver) Provision(_ context.Context, _ driver.SessionContext, _ driver.DriverConfig, _ driver.LogSink) (*driver.ProvisionResult, error) {
	return nil, nil
}
func (d *mockFSDriver) Status(_ context.Context, _ driver.SessionContext) (*driver.EnvironmentStatus, error) {
	return &driver.EnvironmentStatus{Ready: true, Phase: "ready"}, nil
}
func (d *mockFSDriver) Targets(_ context.Context, _ driver.SessionContext) ([]driver.TargetEndpoint, error) {
	return nil, nil
}
func (d *mockFSDriver) Exec(_ context.Context, _ driver.TargetEndpoint, _ driver.ExecRequest) (*driver.ExecResult, error) {
	return &driver.ExecResult{}, nil
}
func (d *mockFSDriver) OpenPTY(_ context.Context, _ driver.TargetEndpoint, _ driver.PTYOptions) (driver.PTYSession, error) {
	return nil, fmt.Errorf("not supported")
}
func (d *mockFSDriver) FileSystem(_ context.Context, _ driver.TargetEndpoint) (driver.TargetFS, error) {
	return d.fs, nil
}
func (d *mockFSDriver) Teardown(_ context.Context, _ driver.SessionContext, _ driver.LogSink) error {
	return nil
}
func (d *mockFSDriver) DiscoverOrphans(_ context.Context) ([]driver.OrphanResource, error) {
	return nil, nil
}

func TestHandleFSWriteConditions(t *testing.T) {
	srv, baseURL, _ := newTestServer(t, nil)
	mockFS := &nonExclusiveTargetFS{
		files: map[string][]byte{
			"existing.txt": []byte("keep-me\n"),
		},
	}
	if err := srv.drivers.Register(&mockFSDriver{fs: mockFS}); err != nil {
		t.Fatalf("register mock driver: %v", err)
	}
	topo := sessionTopology{
		Targets: orderedTargets{{ID: "t1", Label: "Mock Target", Host: "127.0.0.1"}},
	}
	topoBytes, _ := json.Marshal(topo)
	if err := srv.store.CreateSession(context.Background(), &store.SessionRecord{
		ID:               "sess-mock-fs",
		PackID:           "mock",
		PackVersion:      "1.0.0",
		Profile:          "mock",
		Driver:           "mock-nonexclusive",
		Mode:             "practice",
		State:            string(engine.StateActive),
		DurationSeconds:  600,
		RemainingSeconds: 600,
		TopologyJSON:     string(topoBytes),
	}); err != nil {
		t.Fatalf("create session: %v", err)
	}

	version := func(content string) string { return fileVersion([]byte(content)) }
	saveIf := func(path, content, version string) (int, string) {
		b, _ := json.Marshal(map[string]any{"path": path, "content": content, "ifVersion": version})
		req, _ := http.NewRequest(http.MethodPut, baseURL+"/api/sessions/sess-mock-fs/targets/t1/fs/write", bytes.NewReader(b))
		req.Header.Set("Authorization", "Bearer "+srv.Token())
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var body struct{ Code, Version string }
		_ = json.NewDecoder(resp.Body).Decode(&body)
		return resp.StatusCode, body.Code + body.Version
	}
	mockFS.files["open.txt"] = []byte("one\n")
	if code, got := saveIf("open.txt", "two\n", version("one\n")); code != http.StatusOK || got != version("two\n") {
		t.Errorf("saving an unchanged file gave %d %q", code, got)
	}
	mockFS.files["open.txt"] = []byte("changed by a command\n")
	if code, got := saveIf("open.txt", "three\n", version("two\n")); code != http.StatusConflict || got != "file_changed" {
		t.Errorf("saving over a change gave %d %q", code, got)
	}
	if got := string(mockFS.files["open.txt"]); got != "changed by a command\n" {
		t.Errorf("the change was overwritten with %q", got)
	}
	delete(mockFS.files, "open.txt")
	if code, got := saveIf("open.txt", "three\n", version("two\n")); code != http.StatusConflict || got != "file_changed" {
		t.Errorf("saving a deleted file gave %d %q", code, got)
	}

	putWrite := func(path, content string, createOnly bool) int {
		b, _ := json.Marshal(map[string]any{
			"path":       path,
			"content":    content,
			"createOnly": createOnly,
		})
		req, _ := http.NewRequest(http.MethodPut, baseURL+"/api/sessions/sess-mock-fs/targets/t1/fs/write", bytes.NewReader(b))
		req.Header.Set("Authorization", "Bearer "+srv.Token())
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("put write: %v", err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}

	if code := putWrite("existing.txt", "", true); code != http.StatusConflict {
		t.Fatalf("expected 409 on fallback Stat conflict, got %d", code)
	}
	if got := string(mockFS.files["existing.txt"]); got != "keep-me\n" {
		t.Fatalf("existing file overwritten on fallback conflict: %q", got)
	}

	if code := putWrite("fresh.txt", "hello\n", true); code != http.StatusOK {
		t.Fatalf("expected 200 for new file via fallback, got %d", code)
	}
	if got := string(mockFS.files["fresh.txt"]); got != "hello\n" {
		t.Fatalf("unexpected new file contents: %q", got)
	}
}
