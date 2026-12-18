// Package collection works out a person's progress through a collection, and which steps are open, from their
// session history.
package collection

import (
	"fmt"
	"slices"
	"strings"

	"github.com/Ranjandas/urumi/internal/pack"
	"github.com/Ranjandas/urumi/pkg/schema"
)

// Attempt is one session of a scenario, with what its report says.
type Attempt struct {
	ScenarioID string
	Mode       string
	State      string
	HasReport  bool
	Passed     bool
	Incomplete bool
	Percentage float64
}

// Step states.
const (
	Locked = "locked"
	Open   = "open"
	// Done is a step that was finished but not passed, in a collection that doesn't require passing.
	Done   = "done"
	Passed = "passed"
)

// Best is the best counted result for a step.
type Best struct {
	Passed     bool    `json:"passed"`
	Percentage float64 `json:"percentage"`
}

// StepState is one step of a collection, for one person.
type StepState struct {
	ScenarioID string `json:"scenarioId"`
	State      string `json:"state"`
	// Reason says why a locked step is locked.
	Reason string `json:"reason,omitempty"`
	// Waiting lists the steps a locked step waits for.
	Waiting []string `json:"waiting,omitempty"`
	Best    *Best    `json:"best,omitempty"`
}

// Progress is a person's progress through a collection.
type Progress struct {
	Steps []StepState `json:"steps"`
	// Passed is how many steps were passed, of Total.
	Passed int `json:"passed"`
	Total  int `json:"total"`
}

// counts says whether a session counts towards a collection: a mode it counts, and a saved report from a session
// that was submitted. Abandoned and failed sessions never count.
func counts(p schema.Progression, a Attempt) bool {
	modes := p.CountModes
	if len(modes) == 0 {
		modes = []string{"strict", "practice"}
	}
	return slices.Contains(modes, a.Mode) && a.HasReport && (a.State == "completed" || a.State == "kept")
}

// passed says whether a counted session passed: the report says so, and it isn't incomplete.
func passed(a Attempt) bool { return a.Passed && !a.Incomplete }

// Compute works out each step's state. attempts are all the person's sessions of scenarios in the collection's
// pack. title names a scenario for the reasons.
func Compute(c *schema.Collection, attempts []Attempt, title func(scenarioID string) string) Progress {
	byScenario := map[string][]Attempt{}
	for _, a := range attempts {
		if counts(c.Progression, a) {
			byScenario[a.ScenarioID] = append(byScenario[a.ScenarioID], a)
		}
	}
	finished := map[string]bool{}
	out := Progress{Total: len(c.Scenarios)}
	for _, step := range c.Scenarios {
		var best *Best
		for _, a := range byScenario[step.ID] {
			if passed(a) {
				finished[step.ID] = true
			} else if !c.Progression.RequirePass {
				finished[step.ID] = true
			}
			if a.Incomplete {
				continue
			}
			cand := Best{Passed: passed(a), Percentage: a.Percentage}
			if best == nil || (cand.Passed && !best.Passed) || (cand.Passed == best.Passed && cand.Percentage > best.Percentage) {
				best = &cand
			}
		}
		state := StepState{ScenarioID: step.ID, Best: best}
		if best != nil && best.Passed {
			state.State = Passed
			out.Passed++
		} else if finished[step.ID] {
			state.State = Done
		}
		out.Steps = append(out.Steps, state)
	}
	for i := range out.Steps {
		if out.Steps[i].State != "" {
			continue
		}
		var waiting []string
		for _, req := range pack.StepRequires(c, i) {
			if !finished[req] {
				waiting = append(waiting, req)
			}
		}
		if len(waiting) == 0 {
			out.Steps[i].State = Open
			continue
		}
		verb := "Finish"
		if c.Progression.RequirePass {
			verb = "Pass"
		}
		names := make([]string, len(waiting))
		for j, id := range waiting {
			names[j] = fmt.Sprintf("“%s”", title(id))
		}
		out.Steps[i].State = Locked
		out.Steps[i].Waiting = waiting
		out.Steps[i].Reason = fmt.Sprintf("%s %s first.", verb, joinAnd(names))
	}
	return out
}

func joinAnd(items []string) string {
	switch len(items) {
	case 0:
		return ""
	case 1:
		return items[0]
	default:
		return strings.Join(items[:len(items)-1], ", ") + " and " + items[len(items)-1]
	}
}
