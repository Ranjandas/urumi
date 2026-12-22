package grader

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/Ranjandas/urumi/internal/store"
)

// CheckStatus classifies the execution outcome of a grading check or question.
type CheckStatus string

const (
	CheckStatusPassed CheckStatus = "passed"
	CheckStatusFailed CheckStatus = "failed"
	CheckStatusError  CheckStatus = "error"
)

func statusForPassed(passed bool) CheckStatus {
	if passed {
		return CheckStatusPassed
	}
	return CheckStatusFailed
}

// CheckResult captures the execution outcome and diagnostics for a single grading check.
type CheckResult struct {
	CheckID     string      `json:"checkId"`
	Description string      `json:"description,omitempty"`
	Status      CheckStatus `json:"status,omitempty"`
	Passed      bool        `json:"passed"`
	Score       float64     `json:"score"`
	MaxScore    float64     `json:"maxScore"`
	Ran         string      `json:"ran,omitempty"`
	Expected    string      `json:"expected,omitempty"`
	Got         string      `json:"got,omitempty"`
	Error       string      `json:"error,omitempty"`
	// Warning is a mistake in the check itself, for the pack's author. pack test shows it.
	Warning    string `json:"warning,omitempty"`
	DurationMs int64  `json:"durationMs"`
}

// EffectiveStatus returns Status when set, or infers it for persisted pre-status reports.
func (c CheckResult) EffectiveStatus() CheckStatus {
	switch c.Status {
	case CheckStatusPassed, CheckStatusFailed, CheckStatusError:
		return c.Status
	}
	if c.Passed {
		return CheckStatusPassed
	}
	if strings.TrimSpace(c.Error) != "" {
		return CheckStatusError
	}
	return CheckStatusFailed
}

// QuestionResult captures grading results and check breakdowns for one question.
type QuestionResult struct {
	QuestionID       string        `json:"questionId"`
	Title            string        `json:"title"`
	Type             string        `json:"type"`
	Domain           string        `json:"domain"`
	Status           CheckStatus   `json:"status,omitempty"`
	Passed           bool          `json:"passed"`
	Incomplete       bool          `json:"incomplete,omitempty"`
	ErrorCount       int           `json:"errorCount,omitempty"`
	Score            float64       `json:"score"`
	MaxScore         float64       `json:"maxScore"`
	SuggestedTimeSec int           `json:"suggestedTimeSec,omitempty"`
	TimeSpentSec     int           `json:"timeSpentSec,omitempty"`
	Explanation      string        `json:"explanation,omitempty"`
	Checks           []CheckResult `json:"checks,omitempty"`
}

// IsIncomplete reports whether any check in this question errored instead of completing.
func (q QuestionResult) IsIncomplete() bool {
	if q.Incomplete || q.ErrorCount > 0 || q.Status == CheckStatusError {
		return true
	}
	for _, c := range q.Checks {
		if c.EffectiveStatus() == CheckStatusError {
			return true
		}
	}
	return false
}

// EffectiveStatus returns the rolled-up status of this question.
func (q QuestionResult) EffectiveStatus() CheckStatus {
	if q.IsIncomplete() {
		return CheckStatusError
	}
	if q.Passed || q.Status == CheckStatusPassed {
		return CheckStatusPassed
	}
	return CheckStatusFailed
}

// DomainScore aggregates earned and maximum points for a single scenario domain.
type DomainScore struct {
	DomainID   string  `json:"domainId"`
	Title      string  `json:"title"`
	Score      float64 `json:"score"`
	MaxScore   float64 `json:"maxScore"`
	Percentage float64 `json:"percentage"`
}

// Report is the canonical report.v1 grading artifact for a completed session.
type Report struct {
	SchemaVersion string `json:"schemaVersion"`
	SessionID     string `json:"sessionId,omitempty"`
	// PackID is the installed pack. A scenario is known by PackID and ScenarioID together.
	PackID    string `json:"packId"`
	PackTitle string `json:"packTitle,omitempty"`
	// ScenarioID, ScenarioTitle and ScenarioVersion are the scenario's, from its urumi.yaml.
	ScenarioID      string `json:"scenarioId"`
	ScenarioTitle   string `json:"scenarioTitle"`
	ScenarioVersion string `json:"scenarioVersion,omitempty"`
	// ScenarioHash identifies the scenario's files when the session started.
	ScenarioHash string `json:"scenarioHash,omitempty"`
	Mode         string `json:"mode,omitempty"`
	// DurationSec is the time limit. TimeTakenSec is the time spent outside breaks, and is more
	// than DurationSec when a practice run went over.
	DurationSec  int              `json:"durationSec,omitempty"`
	TimeTakenSec int              `json:"timeTakenSec,omitempty"`
	PassingScore float64          `json:"passingScore"`
	Passed       bool             `json:"passed"`
	Incomplete   bool             `json:"incomplete,omitempty"`
	ErrorCount   int              `json:"errorCount,omitempty"`
	Score        float64          `json:"score"`
	MaxScore     float64          `json:"maxScore"`
	Percentage   float64          `json:"percentage"`
	Domains      []DomainScore    `json:"domains"`
	Questions    []QuestionResult `json:"questions"`
	GeneratedAt  time.Time        `json:"generatedAt"`
}

// EffectiveErrorCount returns the number of checks that errored across the report.
func (r *Report) EffectiveErrorCount() int {
	if r == nil {
		return 0
	}
	if r.ErrorCount > 0 {
		return r.ErrorCount
	}
	n := 0
	for _, q := range r.Questions {
		if q.ErrorCount > 0 {
			n += q.ErrorCount
			continue
		}
		for _, c := range q.Checks {
			if c.EffectiveStatus() == CheckStatusError {
				n++
			}
		}
	}
	return n
}

// IsIncomplete reports whether one or more checks could not run due to errors.
func (r *Report) IsIncomplete() bool {
	return r != nil && (r.Incomplete || r.EffectiveErrorCount() > 0)
}

// DecodeReport reads a saved report. A report saved before strict mode had its name says "scenario"; it is read as
// strict, so every reader sees the same mode.
func DecodeReport(data []byte) (Report, error) {
	var rep Report
	if err := json.Unmarshal(data, &rep); err != nil {
		return Report{}, err
	}
	rep.Mode = store.NormalizeMode(rep.Mode)
	// A report saved before scenarios had their own ID: its pack was the scenario.
	if rep.ScenarioID == "" {
		var old struct {
			PackHash string `json:"packHash"`
		}
		_ = json.Unmarshal(data, &old)
		rep.ScenarioID, rep.ScenarioTitle, rep.ScenarioHash = rep.PackID, rep.PackTitle, old.PackHash
	}
	return rep, nil
}
