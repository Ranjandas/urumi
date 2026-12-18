package cli

// scenarioLabel names a session's scenario for lists: pack/scenario, or just the scenario when it is its own pack.
func scenarioLabel(packID, scenarioID string) string {
	if scenarioID == "" || scenarioID == packID {
		return packID
	}
	return packID + "/" + scenarioID
}

// plural picks the word for n things.
func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
