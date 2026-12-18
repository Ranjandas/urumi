package server

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPracticeSettings(t *testing.T) {
	const current = "      allowLiveCheck: true\n      allowHints: true\n      allowKeepAliveOnFinish: true\n"
	tests := []struct {
		name, settings, mode string
		hints                bool
		checkStatus          int
		keepStatus           int
	}{
		{"off", strings.ReplaceAll(current, "true", "false"), "practice", false, http.StatusForbidden, http.StatusForbidden},
		{"left out", "", "practice", true, http.StatusOK, http.StatusOK},
		{"strict mode", current, "strict", false, http.StatusForbidden, 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.CopyFS(filepath.Join(dir, "smoke-local"), os.DirFS(filepath.Join("..", "..", "packs", "smoke-local"))); err != nil {
				t.Fatal(err)
			}
			manifest := filepath.Join(dir, "smoke-local", "urumi.yaml")
			raw, err := os.ReadFile(manifest)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(raw), current) {
				t.Fatal("practice settings not found in smoke-local")
			}
			if err := os.WriteFile(manifest, []byte(strings.Replace(string(raw), current, tc.settings, 1)), 0o644); err != nil {
				t.Fatal(err)
			}

			srv, baseURL, _ := newTestServer(t, []string{dir})
			status, body := apiCall(t, srv.Token(), http.MethodPost, baseURL+"/api/sessions", `{"packId":"smoke-local","profile":"exec","mode":"`+tc.mode+`"}`)
			var created struct {
				Session struct {
					ID string `json:"id"`
				} `json:"session"`
			}
			if err := json.Unmarshal(body, &created); err != nil || created.Session.ID == "" {
				t.Fatalf("create session: %d %s", status, body)
			}
			url := baseURL + "/api/sessions/" + created.Session.ID
			t.Cleanup(func() { apiCall(t, srv.Token(), http.MethodPost, url+"/cancel", "{}") })

			_, body = apiCall(t, srv.Token(), http.MethodGet, url, "")
			if got := strings.Contains(string(body), `"hints":[`); got != tc.hints {
				t.Errorf("hints sent = %v, want %v", got, tc.hints)
			}
			for _, secret := range []string{`"checks"`, `"assert"`, "secret-redaction-probe"} {
				if strings.Contains(string(body), secret) {
					t.Errorf("response reveals grading checks: contains %s", secret)
				}
			}
			if tc.name == "off" && !strings.Contains(string(body), `"allowHints":false`) {
				t.Error("allowHints: false is missing from the response")
			}
			if status, body := apiCall(t, srv.Token(), http.MethodPost, url+"/questions/q01-create-artifact/check", "{}"); status != tc.checkStatus {
				t.Errorf("check: status %d, want %d: %s", status, tc.checkStatus, body)
			}
			if tc.keepStatus != 0 {
				if status, body := apiCall(t, srv.Token(), http.MethodPost, url+"/submit", `{"keepAlive":true}`); status != tc.keepStatus {
					t.Errorf("submit and keep: status %d, want %d: %s", status, tc.keepStatus, body)
				}
			}
			if tc.keepStatus == http.StatusForbidden {
				// A refused request must leave the attempt running.
				if rec, err := srv.store.GetSession(t.Context(), created.Session.ID); err != nil || rec.State != "active" {
					t.Errorf("session after refusal: %+v %v", rec, err)
				}
			}
		})
	}
}
