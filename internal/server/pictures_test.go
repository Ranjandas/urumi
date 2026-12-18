package server

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Ranjandas/urumi/internal/engine"
	"github.com/Ranjandas/urumi/internal/store"
)

func TestSessionPictureServesOnlyPicturesTheScenarioShows(t *testing.T) {
	srv, baseURL, _ := newTestServer(t, nil)
	packDir := filepath.Join(t.TempDir(), "shell-warmup")
	copyPackDirForServerTest(t, "../../docs/examples/shell-warmup", packDir)
	prompt := filepath.Join(packDir, "prompts", "q01-greeting.md")
	raw, err := os.ReadFile(prompt)
	if err != nil {
		t.Fatal(err)
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.WriteFile(prompt, append(raw, []byte("\n![The greeting](./greeting.png)\n")...), 0o644))
	must(os.WriteFile(filepath.Join(packDir, "prompts", "greeting.png"), []byte("PNG-DATA"), 0o644))
	must(os.WriteFile(filepath.Join(packDir, "prompts", "other.png"), []byte("OTHER"), 0o644))
	must(os.MkdirAll(filepath.Join(packDir, "solutions"), 0o755))
	must(os.WriteFile(filepath.Join(packDir, "solutions", "answer.png"), []byte("ANSWER"), 0o644))
	must(srv.store.CreateSession(context.Background(), &store.SessionRecord{
		ID: "sess-pictures", PackID: "shell-warmup", PackVersion: "1.0.0", PackDir: packDir,
		Profile: "local", Driver: "exec", Mode: "strict", State: string(engine.StateActive),
	}))

	get := func(picture string, auth bool) (*http.Response, string) {
		t.Helper()
		req, _ := http.NewRequest(http.MethodGet, baseURL+"/api/sessions/sess-pictures/pictures?path="+url.QueryEscape(picture), nil)
		if auth {
			req.Header.Set("Authorization", "Bearer "+srv.Token())
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return resp, string(body)
	}

	resp, body := get("prompts/greeting.png", true)
	if resp.StatusCode != http.StatusOK || body != "PNG-DATA" || resp.Header.Get("Content-Type") != "image/png" {
		t.Fatalf("named picture: %d %q %q", resp.StatusCode, resp.Header.Get("Content-Type"), body)
	}
	if csp := resp.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "sandbox") || !strings.Contains(csp, "default-src 'none'") {
		t.Errorf("picture policy = %q, want a sandbox that runs nothing", csp)
	}
	for _, picture := range []string{"prompts/other.png", "solutions/answer.png", "urumi.yaml", "../x.png"} {
		if resp, body := get(picture, true); resp.StatusCode != http.StatusNotFound {
			t.Errorf("%s: %d %q, want 404", picture, resp.StatusCode, body)
		}
	}
	if resp, _ := get("prompts/greeting.png", false); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("without the token: %d, want 401", resp.StatusCode)
	}
}
