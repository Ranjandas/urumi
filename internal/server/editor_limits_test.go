package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Ranjandas/urumi/internal/driver"
	"github.com/Ranjandas/urumi/internal/engine"
	"github.com/Ranjandas/urumi/internal/store"
	pkgdriver "github.com/Ranjandas/urumi/pkg/driver"
)

// limitsDriver serves a local folder and refuses terminals until the new host key is trusted.
type limitsDriver struct {
	mockFSDriver
	trusted string
}

func (d *limitsDriver) OpenPTY(context.Context, pkgdriver.TargetEndpoint, pkgdriver.PTYOptions) (pkgdriver.PTYSession, error) {
	return nil, fmt.Errorf("open: %w", &pkgdriver.HostKeyChangedError{TargetID: "t1", Want: "SHA256:old", Got: "SHA256:new"})
}

func (d *limitsDriver) TrustHostKey(_ pkgdriver.TargetEndpoint, fingerprint string) error {
	d.trusted = fingerprint
	return nil
}

func TestEditorLimitsAndHostKeys(t *testing.T) {
	srv, baseURL, _ := newTestServer(t, nil)
	root := t.TempDir()
	fs, err := driver.NewLocalFS(root)
	if err != nil {
		t.Fatal(err)
	}
	drv := &limitsDriver{mockFSDriver: mockFSDriver{fs: fs}}
	if err := srv.drivers.Register(drv); err != nil {
		t.Fatal(err)
	}
	topo := sessionTopology{Targets: orderedTargets{{ID: "t1", Host: "127.0.0.1"}}}
	topo.Targets[0].Transport.Type = "ssh"
	topoJSON, _ := json.Marshal(topo)
	if err := srv.store.CreateSession(context.Background(), &store.SessionRecord{
		ID: "sess-limits", PackID: "mock", PackVersion: "1.0.0", Profile: "mock", Driver: "mock-nonexclusive",
		Mode: "practice", State: string(engine.StateActive), DurationSeconds: 600, RemainingSeconds: 600, TopologyJSON: string(topoJSON),
	}); err != nil {
		t.Fatal(err)
	}
	call := func(method, endpoint string, body any) (int, map[string]any) {
		t.Helper()
		raw, _ := json.Marshal(body)
		req, _ := http.NewRequest(method, baseURL+"/api/sessions/sess-limits/targets/t1/"+endpoint, bytes.NewReader(raw))
		req.Header.Set("Authorization", "Bearer "+srv.Token())
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		out := map[string]any{}
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}

	for name, data := range map[string][]byte{
		"cert.der": {0xff, 0xfe, 1}, "nul.bin": {'a', 0, 'b'}, "text.txt": []byte("é\n"), "big.txt": make([]byte, maxEditorFile+1),
	} {
		if err := os.WriteFile(filepath.Join(root, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for name, binary := range map[string]bool{"cert.der": true, "nul.bin": true, "text.txt": false} {
		if status, body := call(http.MethodGet, "fs/read?path="+name, nil); status != 200 || body["binary"] != binary {
			t.Errorf("%s: status %d, binary = %v, want %v", name, status, body["binary"], binary)
		}
	}
	if status, body := call(http.MethodGet, "fs/read?path=big.txt", nil); status != 413 || !strings.Contains(fmt.Sprint(body["error"]), "5 MB") {
		t.Errorf("large read: %d %v", status, body)
	}
	if status, _ := call(http.MethodPut, "fs/write", map[string]string{"path": "a.txt", "content": strings.Repeat("\"\n", 1<<20)}); status != 200 {
		t.Errorf("saving 2 MB: status %d", status)
	}
	if status, body := call(http.MethodPut, "fs/write", map[string]string{"path": "a.txt", "content": strings.Repeat("a", maxEditorFile+1)}); status != 413 {
		t.Errorf("saving too much: %d %v", status, body)
	}

	if status, body := call(http.MethodPost, "terminals", map[string]any{}); status != 409 || body["code"] != "host_key_changed" || body["fingerprint"] != "SHA256:new" {
		t.Errorf("changed host key: %d %v", status, body)
	}
	if status, _ := call(http.MethodPost, "trust-host-key", map[string]string{}); status != 400 {
		t.Errorf("trusting no key: status %d", status)
	}
	if status, _ := call(http.MethodPost, "trust-host-key", map[string]string{"fingerprint": "SHA256:new"}); status != 200 || drv.trusted != "SHA256:new" {
		t.Errorf("trust: status %d, trusted %q", status, drv.trusted)
	}
}

func TestNoisyBuildKeepsStepChanges(t *testing.T) {
	srv, _, _ := newTestServer(t, nil)
	ls := &liveSession{}
	ch, unsubscribe := srv.subscribe("s1")
	defer unsubscribe()

	srv.recordBuildEvent(ls, "s1", "step", "provision", map[string]string{"status": "active"})
	for i := range 3 * maxBuildLogLines {
		srv.recordBuildEvent(ls, "s1", "log", "", map[string]int{"line": i})
	}
	srv.recordBuildEvent(ls, "s1", "step", "provision", map[string]string{"status": "done"})

	replay := ls.buildLog.replay()
	if len(replay) != 1+maxBuildLogLines || !strings.Contains(replay[0].data, "done") {
		t.Fatalf("replay has %d events and starts with %+v", len(replay), replay[0])
	}
	if want := fmt.Sprintf(`{"line":%d}`, 3*maxBuildLogLines-1); replay[len(replay)-1].data != want {
		t.Errorf("last line = %s, want %s", replay[len(replay)-1].data, want)
	}
	var last sseEvent
	for len(ch) > 0 {
		last = <-ch
	}
	if last.event != "step" {
		t.Errorf("a slow page missed the step change; its last event was %+v", last)
	}
}
