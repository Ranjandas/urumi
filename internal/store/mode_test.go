package store

import "testing"

func TestNormalizeMode(t *testing.T) {
	for in, want := range map[string]string{
		"exam":     ModeStrict,
		"strict":   ModeStrict,
		"practice": ModePractice,
		"":         "",
	} {
		if got := NormalizeMode(in); got != want {
			t.Errorf("NormalizeMode(%q) = %q, want %q", in, got, want)
		}
	}
}

// A session saved while strict mode was called exam reads as strict, in every way sessions are read.
func TestOldExamSessionsReadAsStrict(t *testing.T) {
	ctx := t.Context()
	s, err := Open(t.TempDir() + "/urumi.db")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.CreateSession(ctx, &SessionRecord{ID: "old", PackID: "p", Mode: "exam", State: "active"}); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetSession(ctx, "old")
	if err != nil {
		t.Fatal(err)
	}
	if got.Mode != ModeStrict {
		t.Fatalf("GetSession mode = %q, want strict", got.Mode)
	}
	for name, list := range map[string]func() ([]SessionRecord, error){
		"ListSessions":                 func() ([]SessionRecord, error) { return s.ListSessions(ctx) },
		"ListActiveOrOrphanedSessions": func() ([]SessionRecord, error) { return s.ListActiveOrOrphanedSessions(ctx) },
	} {
		recs, err := list()
		if err != nil {
			t.Fatal(err)
		}
		if len(recs) != 1 || recs[0].Mode != ModeStrict {
			t.Fatalf("%s = %+v, want one strict session", name, recs)
		}
	}
}
