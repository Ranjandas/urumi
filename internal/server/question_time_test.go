package server

import (
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Ranjandas/urumi/internal/grader"
)

func apiCall(t *testing.T, token, method, url, body string) (int, []byte) {
	t.Helper()
	req, err := http.NewRequest(method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	return res.StatusCode, raw
}

func sessionReport(t *testing.T, raw []byte) map[string]int {
	t.Helper()
	var rep grader.ExamReport
	if err := json.Unmarshal(raw, &rep); err != nil {
		t.Fatalf("decode report: %v\n%s", err, raw)
	}
	times := map[string]int{}
	for _, q := range rep.Questions {
		times[q.QuestionID] = q.TimeSpentSec
	}
	return times
}

// A lab question solved in the terminal has no answer, notes or steps, but its time must be reported.
func TestReportIncludesTimeForUnansweredQuestion(t *testing.T) {
	packs, _ := filepath.Abs(filepath.Join("..", "..", "packs"))
	srv, baseURL, _ := newTestServer(t, []string{packs})
	sid := createActiveSmokeSession(t, baseURL, srv.Token())
	base := baseURL + "/api/sessions/" + sid

	if status, _ := apiCall(t, srv.Token(), "POST", base+"/questions/nope/focus", "{}"); status != http.StatusNotFound {
		t.Errorf("focus on unknown question = %d, want 404", status)
	}
	if status, raw := apiCall(t, srv.Token(), "POST", base+"/questions/q01-create-artifact/focus", "{}"); status != http.StatusOK {
		t.Fatalf("focus = %d %s", status, raw)
	}
	time.Sleep(2500 * time.Millisecond)
	if status, raw := apiCall(t, srv.Token(), "POST", base+"/submit", "{}"); status != http.StatusOK {
		t.Fatalf("submit = %d %s", status, raw)
	}
	if status, _ := apiCall(t, srv.Token(), "POST", base+"/questions/q01-create-artifact/focus", "{}"); status != http.StatusConflict {
		t.Errorf("focus after submit = %d, want 409", status)
	}
	_, raw := apiCall(t, srv.Token(), "GET", base+"/report", "")
	times := sessionReport(t, raw)
	if got := times["q01-create-artifact"]; got < 2 || got > 4 {
		t.Errorf("time spent on q01 = %ds, want about 2s", got)
	}
	if got := times["q02-concept-mcq"]; got != 0 {
		t.Errorf("time spent on unopened q02 = %ds, want 0", got)
	}
}
