package server

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"
)

func TestRunningSessionListsItsTerminalsForAReturningPage(t *testing.T) {
	smokeDir, err := filepath.Abs(filepath.Join("..", "..", "packs", "smoke-local"))
	if err != nil {
		t.Fatal(err)
	}
	srv, baseURL, _ := newTestServer(t, []string{filepath.Dir(smokeDir)})
	sid := createActiveSmokeSession(t, baseURL, srv.Token())
	base := baseURL + "/api/sessions/" + sid

	running := func() bool {
		t.Helper()
		status, raw := apiCall(t, srv.Token(), http.MethodGet, baseURL+"/api/sessions", "")
		if status != http.StatusOK {
			t.Fatalf("list sessions: %d %s", status, raw)
		}
		var payload struct {
			Sessions []struct {
				ID      string `json:"id"`
				Running bool   `json:"running"`
			} `json:"sessions"`
		}
		if err := json.Unmarshal(raw, &payload); err != nil {
			t.Fatal(err)
		}
		for _, s := range payload.Sessions {
			if s.ID == sid {
				return s.Running
			}
		}
		t.Fatalf("session %s not listed", sid)
		return false
	}
	if !running() {
		t.Fatal("a session this process runs is not marked running")
	}

	for _, term := range []string{"first", "second"} {
		if status, raw := apiCall(t, srv.Token(), http.MethodPost, base+"/targets/workstation/terminals", `{"termId":"`+term+`"}`); status != http.StatusCreated {
			t.Fatalf("create terminal %s: %d %s", term, status, raw)
		}
	}
	status, raw := apiCall(t, srv.Token(), http.MethodGet, base+"/terminals", "")
	if status != http.StatusOK {
		t.Fatalf("list terminals: %d %s", status, raw)
	}
	var listed struct {
		Terminals []OpenTerminal `json:"terminals"`
	}
	if err := json.Unmarshal(raw, &listed); err != nil {
		t.Fatal(err)
	}
	want := []OpenTerminal{{TargetID: "workstation", TermID: "first"}, {TargetID: "workstation", TermID: "second"}}
	if len(listed.Terminals) != 2 || listed.Terminals[0] != want[0] || listed.Terminals[1] != want[1] {
		t.Fatalf("terminals = %+v, want %+v", listed.Terminals, want)
	}

	if status, raw := apiCall(t, srv.Token(), http.MethodPost, base+"/submit", "{}"); status != http.StatusOK {
		t.Fatalf("submit: %d %s", status, raw)
	}
	if running() {
		t.Fatal("a submitted session is still marked running")
	}
	if status, raw := apiCall(t, srv.Token(), http.MethodGet, baseURL+"/api/sessions/missing/terminals", ""); status != http.StatusNotFound {
		t.Fatalf("terminals of a missing session: %d %s", status, raw)
	}
}
