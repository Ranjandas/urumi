package grader

import "testing"

func TestDecodeReportReadsOldExamModeAsStrict(t *testing.T) {
	for raw, want := range map[string]string{
		`{"schemaVersion":"report.v1","packId":"p","mode":"exam"}`:     "strict",
		`{"schemaVersion":"report.v1","packId":"p","mode":"strict"}`:   "strict",
		`{"schemaVersion":"report.v1","packId":"p","mode":"practice"}`: "practice",
	} {
		rep, err := DecodeReport([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		if rep.Mode != want || rep.PackID != "p" {
			t.Fatalf("DecodeReport(%s) = mode %q pack %q, want %q", raw, rep.Mode, rep.PackID, want)
		}
	}
	if _, err := DecodeReport([]byte(`{`)); err == nil {
		t.Fatal("DecodeReport accepted broken JSON")
	}
}
