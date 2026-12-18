package cli

import "testing"

func TestScenarioLabel(t *testing.T) {
	for _, tc := range []struct{ pack, scenario, want string }{
		{"ops", "disk-full", "ops/disk-full"},
		{"solo", "solo", "solo"},
		{"old", "", "old"},
	} {
		if got := scenarioLabel(tc.pack, tc.scenario); got != tc.want {
			t.Errorf("scenarioLabel(%q, %q) = %q, want %q", tc.pack, tc.scenario, got, tc.want)
		}
	}
}
