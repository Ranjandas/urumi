package collection

import (
	"strings"
	"testing"

	"github.com/Ranjandas/urumi/pkg/schema"
)

func steps(ids ...string) []schema.CollectionStep {
	out := make([]schema.CollectionStep, len(ids))
	for i, id := range ids {
		out[i] = schema.CollectionStep{ID: id}
	}
	return out
}

func title(id string) string { return strings.ToUpper(id) }

func pass(id, mode string, pct float64) Attempt {
	return Attempt{ScenarioID: id, Mode: mode, State: "completed", HasReport: true, Passed: true, Percentage: pct}
}

func fail(id, mode string, pct float64) Attempt {
	return Attempt{ScenarioID: id, Mode: mode, State: "completed", HasReport: true, Percentage: pct}
}

func states(p Progress) string {
	var out []string
	for _, s := range p.Steps {
		out = append(out, s.ScenarioID+"="+s.State)
	}
	return strings.Join(out, " ")
}

func TestSequentialUnlocksOnPassing(t *testing.T) {
	c := &schema.Collection{Progression: schema.Progression{Unlock: "sequential", RequirePass: true}, Scenarios: steps("a", "b", "c")}

	p := Compute(c, nil, title)
	if got := states(p); got != "a=open b=locked c=locked" {
		t.Errorf("no history: %s", got)
	}
	if p.Steps[1].Reason != "Pass “A” first." || p.Steps[1].Waiting[0] != "a" {
		t.Errorf("reason = %q, waiting = %v", p.Steps[1].Reason, p.Steps[1].Waiting)
	}

	// A fail doesn't open the next step when passing is required.
	p = Compute(c, []Attempt{fail("a", "strict", 40)}, title)
	if got := states(p); got != "a=open b=locked c=locked" {
		t.Errorf("after a fail: %s", got)
	}
	if p.Steps[0].Best == nil || p.Steps[0].Best.Percentage != 40 {
		t.Errorf("best after a fail = %+v", p.Steps[0].Best)
	}

	p = Compute(c, []Attempt{fail("a", "strict", 40), pass("a", "practice", 80)}, title)
	if got := states(p); got != "a=passed b=open c=locked" || p.Passed != 1 || p.Total != 3 {
		t.Errorf("after a pass: %s (%d of %d)", got, p.Passed, p.Total)
	}
}

func TestFinishingIsEnoughWithoutRequirePass(t *testing.T) {
	c := &schema.Collection{Progression: schema.Progression{Unlock: "sequential"}, Scenarios: steps("a", "b")}
	p := Compute(c, []Attempt{fail("a", "strict", 30)}, title)
	if got := states(p); got != "a=done b=open" {
		t.Errorf("finished but failed: %s", got)
	}
	if p.Passed != 0 {
		t.Errorf("passed = %d", p.Passed)
	}
	c.Scenarios = steps("a", "b", "c")
	if r := Compute(c, nil, title).Steps[2].Reason; r != "Finish “B” first." {
		t.Errorf("reason = %q", r)
	}
}

func TestWhichSessionsCount(t *testing.T) {
	c := &schema.Collection{Progression: schema.Progression{Unlock: "sequential", RequirePass: true, CountModes: []string{"strict"}}, Scenarios: steps("a", "b")}
	for name, a := range map[string]Attempt{
		"a practice pass when only strict counts": pass("a", "practice", 100),
		"an abandoned session":                    {ScenarioID: "a", Mode: "strict", State: "abandoned", HasReport: true, Passed: true},
		"a failed session":                        {ScenarioID: "a", Mode: "strict", State: "failed", HasReport: true, Passed: true},
		"a session without a report":              {ScenarioID: "a", Mode: "strict", State: "completed", Passed: true},
		"an incomplete pass":                      {ScenarioID: "a", Mode: "strict", State: "completed", HasReport: true, Passed: true, Incomplete: true},
		"another scenario":                        pass("z", "strict", 100),
	} {
		if got := states(Compute(c, []Attempt{a}, title)); got != "a=open b=locked" {
			t.Errorf("%s counted: %s", name, got)
		}
	}
	kept := Attempt{ScenarioID: "a", Mode: "strict", State: "kept", HasReport: true, Passed: true, Percentage: 90}
	if got := states(Compute(c, []Attempt{kept}, title)); got != "a=passed b=open" {
		t.Errorf("a kept lab that passed: %s", got)
	}
}

func TestBestResult(t *testing.T) {
	c := &schema.Collection{Scenarios: steps("a")}
	incomplete := Attempt{ScenarioID: "a", Mode: "strict", State: "completed", HasReport: true, Incomplete: true, Percentage: 99}
	best := Compute(c, []Attempt{fail("a", "strict", 95), pass("a", "strict", 70), pass("a", "practice", 85), incomplete}, title).Steps[0].Best
	if best == nil || !best.Passed || best.Percentage != 85 {
		t.Errorf("best = %+v, want the highest pass, ignoring a higher fail and an incomplete report", best)
	}
	if b := Compute(c, []Attempt{incomplete}, title).Steps[0].Best; b != nil {
		t.Errorf("an incomplete report gave a best result: %+v", b)
	}
}

func TestRequiresReplacesTheSequentialRule(t *testing.T) {
	empty := []string{}
	ab := []string{"a", "b"}
	c := &schema.Collection{
		Progression: schema.Progression{Unlock: "sequential", RequirePass: true},
		Scenarios: []schema.CollectionStep{
			{ID: "a"},
			{ID: "b", Requires: &empty}, // open from the start
			{ID: "c", Requires: &ab},
			{ID: "d"}, // after c, by the sequential rule
		},
	}
	p := Compute(c, nil, title)
	if got := states(p); got != "a=open b=open c=locked d=locked" {
		t.Errorf("no history: %s", got)
	}
	if p.Steps[2].Reason != "Pass “A” and “B” first." {
		t.Errorf("reason = %q", p.Steps[2].Reason)
	}
	p = Compute(c, []Attempt{pass("b", "strict", 80)}, title)
	if got := states(p); got != "a=open b=passed c=locked d=locked" || p.Steps[2].Reason != "Pass “A” first." {
		t.Errorf("after b: %s, %q", got, p.Steps[2].Reason)
	}

	// Without sequential unlocks, only the steps that set requires wait.
	c.Progression.Unlock = "none"
	if got := states(Compute(c, nil, title)); got != "a=open b=open c=locked d=open" {
		t.Errorf("unlock none: %s", got)
	}
}

func TestEveryModeCountsByDefault(t *testing.T) {
	c := &schema.Collection{Progression: schema.Progression{Unlock: "sequential", RequirePass: true}, Scenarios: steps("a", "b")}
	if got := states(Compute(c, []Attempt{pass("a", "practice", 75)}, title)); got != "a=passed b=open" {
		t.Errorf("practice pass: %s", got)
	}
}
