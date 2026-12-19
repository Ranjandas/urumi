package plugin_test

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	pkgdriver "github.com/Ranjandas/urumi/pkg/driver"
	"github.com/Ranjandas/urumi/pkg/driver/plugin"
)

const helperEnvKey = "URUMI_TEST_PLUGIN_HELPER"

func TestPluginHelperProcess(t *testing.T) {
	if os.Getenv(helperEnvKey) != "1" {
		return
	}
	rootDir := os.Getenv("URUMI_TEST_PLUGIN_FS_ROOT")
	plugin.Serve(&mockPluginDriver{fsRoot: rootDir})
	os.Exit(0)
}

func TestGRPCPluginFullLifecycle(t *testing.T) {
	rootDir := t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run=^TestPluginHelperProcess$")
	cmd.Env = append(os.Environ(),
		helperEnvKey+"=1",
		"URUMI_TEST_PLUGIN_FS_ROOT="+rootDir,
	)

	managed, err := plugin.LaunchCmd(cmd, "mock-plugin")
	if err != nil {
		t.Fatalf("LaunchCmd: %v", err)
	}
	defer managed.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	meta, err := managed.Metadata(ctx)
	if err != nil {
		t.Fatalf("Metadata: %v", err)
	}
	if meta.Name != "mock" || meta.Version != "1.2.3" || meta.Builtin || !meta.HasCapability(pkgdriver.CapabilityCleanEnv) {
		t.Fatalf("unexpected metadata: %+v", meta)
	}

	preflight, err := managed.Preflight(ctx, pkgdriver.DriverConfig{Driver: "mock"})
	if err != nil || len(preflight) != 1 || !preflight[0].OK {
		t.Fatalf("unexpected preflight: %+v err=%v", preflight, err)
	}

	var provLogs []string
	sess := pkgdriver.SessionContext{SessionID: "sess-1", PackID: "pack-1", Profile: "mock"}
	provRes, err := managed.Provision(ctx, sess, pkgdriver.DriverConfig{Driver: "mock"}, func(line string) {
		provLogs = append(provLogs, line)
	})
	if err != nil {
		t.Fatalf("Provision: %v", err)
	}
	if len(provLogs) != 2 || provRes.Outputs["cluster"] != "demo" {
		t.Fatalf("unexpected provision logs=%v res=%+v", provLogs, provRes)
	}

	st, err := managed.Status(ctx, sess)
	if err != nil || !st.Ready || st.Phase != "ready" {
		t.Fatalf("unexpected status: %+v err=%v", st, err)
	}

	targets, err := managed.Targets(ctx, sess)
	if err != nil || len(targets) != 1 || targets[0].ID != "node" {
		t.Fatalf("unexpected targets: %+v err=%v", targets, err)
	}

	execRes, err := managed.Exec(ctx, targets[0], pkgdriver.ExecRequest{Cmd: "kubectl get nodes"})
	if err != nil || execRes.ExitCode != 0 || execRes.Stdout != "ran:kubectl get nodes" {
		t.Fatalf("unexpected exec result: %+v err=%v", execRes, err)
	}

	ptySess, err := managed.OpenPTY(ctx, targets[0], pkgdriver.PTYOptions{Rows: 24, Cols: 80})
	if err != nil {
		t.Fatalf("OpenPTY: %v", err)
	}
	if err := ptySess.Resize(40, 120); err != nil {
		t.Fatalf("Resize: %v", err)
	}
	if _, err := io.WriteString(ptySess, "hello\n"); err != nil {
		t.Fatalf("Write hello: %v", err)
	}
	if _, err := io.WriteString(ptySess, "exit\n"); err != nil {
		t.Fatalf("Write exit: %v", err)
	}
	out, _ := io.ReadAll(ptySess)
	if err := ptySess.Wait(); err != nil {
		t.Fatalf("Wait: %v", err)
	}
	_ = ptySess.Close()
	if !strings.Contains(string(out), "echo:hello") || !strings.Contains(string(out), "resized:40x120") {
		t.Fatalf("unexpected PTY output: %q", string(out))
	}

	fs, err := managed.FileSystem(ctx, targets[0])
	if err != nil {
		t.Fatalf("FileSystem: %v", err)
	}
	if err := fs.MkdirAll(ctx, "/manifests"); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := fs.WriteFile(ctx, "/manifests/pod.yaml", []byte("kind: Pod\n"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	stat, err := fs.Stat(ctx, "/manifests/pod.yaml")
	if err != nil || stat.Size != 10 {
		t.Fatalf("Stat: %+v err=%v", stat, err)
	}
	entries, err := fs.List(ctx, "/manifests")
	if err != nil || len(entries) != 1 || entries[0].Name != "pod.yaml" {
		t.Fatalf("List: %+v err=%v", entries, err)
	}
	data, err := fs.ReadFile(ctx, "/manifests/pod.yaml")
	if err != nil || string(data) != "kind: Pod\n" {
		t.Fatalf("ReadFile: %q err=%v", string(data), err)
	}

	mover, ok := fs.(pkgdriver.FileMover)
	if !ok {
		t.Fatal("expected the plugin file system to implement FileMover")
	}
	if err := fs.WriteFile(ctx, "/manifests/svc.yaml", []byte("kind: Service\n"), 0o644); err != nil {
		t.Fatalf("WriteFile svc: %v", err)
	}
	if err := mover.Rename(ctx, "/manifests/svc.yaml", "/manifests/pod.yaml"); !errors.Is(err, os.ErrExist) {
		t.Fatalf("expected os.ErrExist through gRPC, got %v", err)
	}
	if err := mover.Rename(ctx, "/manifests/svc.yaml", "/manifests/service.yaml"); err != nil {
		t.Fatalf("Rename: %v", err)
	}
	if err := mover.Remove(ctx, "/manifests/service.yaml"); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if err := mover.Remove(ctx, "/manifests/service.yaml"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected os.ErrNotExist through gRPC, got %v", err)
	}
	if err := mover.Remove(ctx, "/"); !errors.Is(err, pkgdriver.ErrRootPath) {
		t.Fatalf("expected ErrRootPath through gRPC, got %v", err)
	}

	var tdLogs []string
	if err := managed.Teardown(ctx, sess, func(line string) { tdLogs = append(tdLogs, line) }); err != nil {
		t.Fatalf("Teardown: %v", err)
	}
	if len(tdLogs) != 1 || tdLogs[0] != "tearing down sess-1" {
		t.Fatalf("unexpected teardown logs: %v", tdLogs)
	}

	orphans, err := managed.DiscoverOrphans(ctx)
	if err != nil || len(orphans) != 1 || orphans[0].ID != "mock-orphan-1" {
		t.Fatalf("unexpected orphans: %+v err=%v", orphans, err)
	}
}

type mockPluginDriver struct {
	fsRoot string
}

func (m *mockPluginDriver) Metadata(_ context.Context) (pkgdriver.DriverMetadata, error) {
	return pkgdriver.DriverMetadata{
		Name:         "mock",
		Version:      "1.2.3",
		Builtin:      true,
		Description:  "mock plugin",
		Capabilities: []string{pkgdriver.CapabilityCleanEnv},
	}, nil
}

func (m *mockPluginDriver) Preflight(_ context.Context, _ pkgdriver.DriverConfig) ([]pkgdriver.PreflightResult, error) {
	return []pkgdriver.PreflightResult{{Name: "mock", OK: true, Message: "ok"}}, nil
}

func (m *mockPluginDriver) Provision(_ context.Context, _ pkgdriver.SessionContext, _ pkgdriver.DriverConfig, log pkgdriver.LogSink) (*pkgdriver.ProvisionResult, error) {
	log("step 1")
	log("step 2")
	return &pkgdriver.ProvisionResult{
		Targets: map[string]pkgdriver.TargetEndpoint{
			"node": {ID: "node", Label: "Mock Node", Host: "127.0.0.1"},
		},
		Outputs: map[string]any{"cluster": "demo"},
	}, nil
}

func (m *mockPluginDriver) Status(_ context.Context, _ pkgdriver.SessionContext) (*pkgdriver.EnvironmentStatus, error) {
	return &pkgdriver.EnvironmentStatus{Ready: true, Phase: "ready"}, nil
}

func (m *mockPluginDriver) Targets(_ context.Context, _ pkgdriver.SessionContext) ([]pkgdriver.TargetEndpoint, error) {
	return []pkgdriver.TargetEndpoint{{ID: "node", Label: "Mock Node", Host: "127.0.0.1"}}, nil
}

func (m *mockPluginDriver) Exec(_ context.Context, _ pkgdriver.TargetEndpoint, req pkgdriver.ExecRequest) (*pkgdriver.ExecResult, error) {
	return &pkgdriver.ExecResult{Stdout: "ran:" + req.Cmd, ExitCode: 0}, nil
}

func (m *mockPluginDriver) OpenPTY(_ context.Context, _ pkgdriver.TargetEndpoint, _ pkgdriver.PTYOptions) (pkgdriver.PTYSession, error) {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	sess := &mockPTY{inR: inR, inW: inW, outR: outR, outW: outW, done: make(chan struct{})}
	go sess.serve()
	return sess, nil
}

func (m *mockPluginDriver) FileSystem(_ context.Context, _ pkgdriver.TargetEndpoint) (pkgdriver.TargetFS, error) {
	return &mockFS{root: m.fsRoot}, nil
}

func (m *mockPluginDriver) Teardown(_ context.Context, sess pkgdriver.SessionContext, log pkgdriver.LogSink) error {
	log("tearing down " + sess.SessionID)
	return nil
}

func (m *mockPluginDriver) DiscoverOrphans(_ context.Context) ([]pkgdriver.OrphanResource, error) {
	return []pkgdriver.OrphanResource{{Driver: "mock", SessionID: "1", ID: "mock-orphan-1", Kind: "cluster", Name: "c1"}}, nil
}

type mockPTY struct {
	inR  *io.PipeReader
	inW  *io.PipeWriter
	outR *io.PipeReader
	outW *io.PipeWriter
	mu   sync.Mutex
	done chan struct{}
}

func (p *mockPTY) serve() {
	defer close(p.done)
	defer func() { _ = p.outW.Close() }()
	sc := bufio.NewScanner(p.inR)
	for sc.Scan() {
		line := sc.Text()
		if line == "exit" {
			return
		}
		p.mu.Lock()
		_, _ = fmt.Fprintf(p.outW, "echo:%s\n", line)
		p.mu.Unlock()
	}
}

func (p *mockPTY) Read(b []byte) (int, error)  { return p.outR.Read(b) }
func (p *mockPTY) Write(b []byte) (int, error) { return p.inW.Write(b) }
func (p *mockPTY) Resize(rows, cols uint16) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	_, err := fmt.Fprintf(p.outW, "resized:%dx%d\n", rows, cols)
	return err
}
func (p *mockPTY) Close() error {
	_ = p.inW.Close()
	_ = p.inR.Close()
	return nil
}
func (p *mockPTY) Wait() error {
	<-p.done
	return nil
}

type mockFS struct {
	root string
}

func (f *mockFS) resolve(rel string) string {
	return filepath.Join(f.root, filepath.Clean("/"+strings.TrimPrefix(rel, "/")))
}

func (f *mockFS) List(_ context.Context, path string) ([]pkgdriver.FileEntry, error) {
	entries, err := os.ReadDir(f.resolve(path))
	if err != nil {
		return nil, err
	}
	var out []pkgdriver.FileEntry
	for _, e := range entries {
		info, _ := e.Info()
		out = append(out, pkgdriver.FileEntry{
			Name:  e.Name(),
			Path:  filepath.ToSlash(filepath.Join(path, e.Name())),
			IsDir: e.IsDir(),
			Size:  info.Size(),
			Mode:  info.Mode().String(),
		})
	}
	return out, nil
}

func (f *mockFS) Stat(_ context.Context, path string) (*pkgdriver.FileStat, error) {
	info, err := os.Stat(f.resolve(path))
	if err != nil {
		return nil, err
	}
	return &pkgdriver.FileStat{Path: path, IsDir: info.IsDir(), Size: info.Size(), Mode: info.Mode().String()}, nil
}

func (f *mockFS) ReadFile(_ context.Context, path string) ([]byte, error) {
	return os.ReadFile(f.resolve(path))
}

func (f *mockFS) WriteFile(_ context.Context, path string, data []byte, perm uint32) error {
	full := f.resolve(path)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return err
	}
	return os.WriteFile(full, data, os.FileMode(perm))
}

func (f *mockFS) MkdirAll(_ context.Context, path string) error {
	return os.MkdirAll(f.resolve(path), 0o755)
}

func (f *mockFS) Remove(_ context.Context, path string) error {
	full := f.resolve(path)
	if full == f.root {
		return pkgdriver.ErrRootPath
	}
	if _, err := os.Lstat(full); err != nil {
		return err
	}
	return os.RemoveAll(full)
}

func (f *mockFS) Rename(_ context.Context, from, to string) error {
	dst := f.resolve(to)
	if _, err := os.Lstat(dst); err == nil {
		return fmt.Errorf("%q: %w", to, os.ErrExist)
	}
	return os.Rename(f.resolve(from), dst)
}
