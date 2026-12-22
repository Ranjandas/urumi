package grader

import (
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Ranjandas/urumi/pkg/schema"
)

func TestHTTPCheckWithoutAnAnswerFails(t *testing.T) {
	old := httpWait
	httpWait = 300 * time.Millisecond
	t.Cleanup(func() { httpWait = old })

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	refused := "http://" + ln.Addr().String()
	_ = ln.Close()
	release := make(chan struct{})
	hangs := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	t.Cleanup(hangs.Close)
	t.Cleanup(func() { close(release) })
	cut := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "100")
		_, _ = w.Write([]byte("half"))
	}))
	t.Cleanup(cut.Close)
	untrusted := httptest.NewTLSServer(http.NotFoundHandler())
	t.Cleanup(untrusted.Close)
	works := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) }))
	t.Cleanup(works.Close)

	notOK := map[string]any{"status": map[string]any{"neq": 200}}
	down := map[string]any{"reachable": false}
	for _, tc := range []struct {
		name, url string
		timeout   string
		assert    map[string]any
		want      CheckStatus
		got       string
	}{
		{"refused", refused, "", map[string]any{"status": 200}, CheckStatusFailed, "refused"},
		{"refused, and not a status", refused, "", notOK, CheckStatusFailed, "no answer from"},
		{"refused, CEL", refused, "", map[string]any{"cel": "status != 200"}, CheckStatusFailed, "no answer from"},
		{"refused, as asked", refused, "", down, CheckStatusPassed, ""},
		{"refused, as asked with a path", refused, "", map[string]any{"$.reachable": false}, CheckStatusPassed, ""},
		{"refused, as asked in CEL", refused, "", map[string]any{"cel": []any{"!reachable && status == 0 && error != ''"}}, CheckStatusPassed, ""},
		{"refused, as asked in a rule", refused, "", map[string]any{"any_of": []any{map[string]any{"status": 403}, down}}, CheckStatusPassed, ""},
		{"timeout", hangs.URL, "", map[string]any{"status": 200}, CheckStatusFailed, "took longer than 300ms"},
		{"timeout with a shorter limit", hangs.URL, "200ms", map[string]any{"status": 200}, CheckStatusFailed, "took longer than"},
		{"half an answer", cut.URL, "", map[string]any{"status": 200}, CheckStatusFailed, "unexpected EOF"},
		{"untrusted certificate", untrusted.URL, "", map[string]any{"status": 404}, CheckStatusFailed, "certificate"},
		{"works", works.URL, "", map[string]any{"reachable": true, "error": "", "body": "ok"}, CheckStatusPassed, ""},
		{"works, but should be down", works.URL, "", down, CheckStatusFailed, "reachable=true"},
		{"no scheme", "127.0.0.1:80", "", down, CheckStatusError, ""},
		{"wrong scheme", "ftp://127.0.0.1/", "", down, CheckStatusError, "must start with http"},
		{"no host", "http:///x", "", down, CheckStatusError, "name a host"},
		{"wrong port", "http://127.0.0.1:99999/", "", down, CheckStatusError, "invalid port"},
	} {
		res := gradeChecks(t, schema.QuestionGrading{Timeout: tc.timeout, Checks: []schema.CheckSpec{
			{ID: "c", Weight: 1, Probe: "http", URL: tc.url, Assert: tc.assert},
		}})
		c := res.Checks[0]
		if c.Status != tc.want || !strings.Contains(c.Got, tc.got) || c.Description != "" || c.MaxScore != 1 {
			t.Errorf("%s: %+v; want %s with %q", tc.name, c, tc.want, tc.got)
		}
		if res.Incomplete != (tc.want == CheckStatusError) {
			t.Errorf("%s: incomplete = %v", tc.name, res.Incomplete)
		}
	}
}

func TestHTTPCheckOfANameThatDoesNotExistFails(t *testing.T) {
	c := gradeChecks(t, schema.QuestionGrading{Checks: []schema.CheckSpec{
		{ID: "c", Weight: 1, Probe: "http", URL: "http://no-such-host.invalid/", Assert: map[string]any{"status": 200}},
	}}).Checks[0]
	if c.Status != CheckStatusFailed {
		t.Errorf("%+v", c)
	}
}
