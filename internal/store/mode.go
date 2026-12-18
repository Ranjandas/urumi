package store

// The two ways to run a scenario.
const (
	// ModeStrict runs the clock with no checks, no hints and no kept lab.
	ModeStrict = "strict"
	// ModePractice allows checks, hints and keeping the lab, as the scenario permits.
	ModePractice = "practice"
)

// legacyModeExam is what strict mode was called before urumi.dev/v1beta1. Sessions and reports saved then still
// say it.
const legacyModeExam = "exam"

// NormalizeMode returns the current name of a stored mode, so sessions and reports saved under the old name read
// the same as new ones.
func NormalizeMode(mode string) string {
	if mode == legacyModeExam {
		return ModeStrict
	}
	return mode
}
