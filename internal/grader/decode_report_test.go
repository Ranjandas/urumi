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

// A report saved before scenarios had their own ID: its pack was the scenario, and its hash was the pack's.
func TestDecodeReportGivesOldReportsTheirScenario(t *testing.T) {
	rep, err := DecodeReport([]byte(`{"schemaVersion":"report.v1","packId":"linux-ops-mini","packTitle":"Linux Operations Mini-Exam","packHash":"sha256:abc"}`))
	if err != nil {
		t.Fatal(err)
	}
	if rep.PackID != "linux-ops-mini" || rep.ScenarioID != "linux-ops-mini" || rep.ScenarioTitle != "Linux Operations Mini-Exam" || rep.ScenarioHash != "sha256:abc" {
		t.Errorf("old report = %+v", rep)
	}

	rep, err = DecodeReport([]byte(`{"schemaVersion":"report.v1","packId":"team-labs","packTitle":"Team Labs","scenarioId":"linux-basics","scenarioTitle":"Linux Basics","scenarioVersion":"1.0.0","scenarioHash":"sha256:def"}`))
	if err != nil {
		t.Fatal(err)
	}
	if rep.PackID != "team-labs" || rep.PackTitle != "Team Labs" || rep.ScenarioID != "linux-basics" || rep.ScenarioTitle != "Linux Basics" || rep.ScenarioVersion != "1.0.0" || rep.ScenarioHash != "sha256:def" {
		t.Errorf("new report = %+v", rep)
	}
}
