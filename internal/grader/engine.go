package grader

import (
	"context"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/Ranjandas/urumi/internal/engine"
	"github.com/Ranjandas/urumi/internal/store"
	"github.com/Ranjandas/urumi/pkg/driver"
	"github.com/Ranjandas/urumi/pkg/schema"
	"github.com/Ranjandas/urumi/pkg/version"
)

// Options configures Grade execution.
type Options struct {
	SessionID string
	// PackID and PackTitle are the installed pack's. Without them, the scenario is its own pack.
	PackID       string
	PackTitle    string
	PackDir      string
	ScenarioHash string
	Mode         string
	// Duration is the scenario's time limit and TimeTaken the time spent outside breaks, in seconds.
	Duration  int
	TimeTaken int
	Pack      *schema.Scenario
	Answers   map[string]store.AnswerRecord
	Runtime   engine.RuntimeContext
	Driver    driver.Driver
	Targets   map[string]driver.TargetEndpoint
	BaseEnv   map[string]string
	CleanEnv  bool
	Scrubber  *Scrubber
}

// Grade evaluates all questions in a pack and rolls up domain and total scores.
func Grade(ctx context.Context, opts Options) *Report {
	p := opts.Pack
	scrubber := opts.Scrubber
	if scrubber == nil {
		scrubber = NewScrubber()
	}

	var scenarioEnv map[string]string
	var scenarioEnvErr error
	if p != nil && p.Grading != nil && len(p.Grading.EnvFrom) > 0 {
		scenarioEnv, scenarioEnvErr = ResolveEnvFromWithOptions(ctx, p.Grading.EnvFrom, opts.Runtime, nil, opts.BaseEnv, opts.CleanEnv, opts.Driver, opts.Targets, scrubber)
	}

	durationSec := 0
	if p != nil {
		if d, err := time.ParseDuration(p.Settings.Duration); err == nil && d > 0 {
			durationSec = int(d.Seconds())
		}
	}

	var totalWeight float64
	for _, q := range p.Questions {
		totalWeight += q.Weight
	}

	var totalScore, totalMax float64
	var errorCount int
	domainScores := make(map[string]*DomainScore, len(p.Domains))
	for _, d := range p.Domains {
		domainScores[d.ID] = &DomainScore{
			DomainID: d.ID,
			Title:    d.Title,
		}
	}

	results := make([]QuestionResult, 0, len(p.Questions))
	for _, q := range p.Questions {
		var ans store.AnswerRecord
		if opts.Answers != nil {
			ans = opts.Answers[q.ID]
		}
		suggestedSec := 0
		if durationSec > 0 && totalWeight > 0 {
			suggestedSec = int(math.Round(float64(durationSec) * (q.Weight / totalWeight)))
		}

		qRes := GradeQuestion(ctx, QuestionOptions{
			PackDir:          opts.PackDir,
			Question:         q,
			Answer:           ans,
			SuggestedTimeSec: suggestedSec,
			Runtime:          opts.Runtime,
			ExtraEnv:         scenarioEnv,
			PreEnvError:      scenarioEnvErr,
			Driver:           opts.Driver,
			Targets:          opts.Targets,
			BaseEnv:          opts.BaseEnv,
			CleanEnv:         opts.CleanEnv,
			Scrubber:         scrubber,
		})
		results = append(results, qRes)
		totalScore += qRes.Score
		totalMax += qRes.MaxScore
		errorCount += qRes.ErrorCount

		ds, ok := domainScores[q.Domain]
		if !ok {
			ds = &DomainScore{DomainID: q.Domain, Title: q.Domain}
			domainScores[q.Domain] = ds
		}
		ds.Score += qRes.Score
		ds.MaxScore += qRes.MaxScore
	}

	domainsOut := make([]DomainScore, 0, len(domainScores))
	for _, d := range p.Domains {
		if ds, ok := domainScores[d.ID]; ok {
			ds.Score = round2(ds.Score)
			ds.MaxScore = round2(ds.MaxScore)
			if ds.MaxScore > 0 {
				ds.Percentage = round2((ds.Score / ds.MaxScore) * 100)
			}
			domainsOut = append(domainsOut, *ds)
			delete(domainScores, d.ID)
		}
	}
	for _, ds := range domainScores {
		ds.Score = round2(ds.Score)
		ds.MaxScore = round2(ds.MaxScore)
		if ds.MaxScore > 0 {
			ds.Percentage = round2((ds.Score / ds.MaxScore) * 100)
		}
		domainsOut = append(domainsOut, *ds)
	}

	totalScore = round2(totalScore)
	totalMax = round2(totalMax)
	pct := 0.0
	if totalMax > 0 {
		pct = round2((totalScore / totalMax) * 100)
	}

	incomplete := errorCount > 0
	if opts.PackID == "" {
		opts.PackID = p.Metadata.ID
	}
	report := &Report{
		SchemaVersion:   version.ReportSchema,
		SessionID:       opts.SessionID,
		PackID:          opts.PackID,
		PackTitle:       opts.PackTitle,
		ScenarioID:      p.Metadata.ID,
		ScenarioTitle:   p.Metadata.Title,
		ScenarioVersion: p.Metadata.Version,
		ScenarioHash:    opts.ScenarioHash,
		Mode:            opts.Mode,
		DurationSec:     opts.Duration,
		TimeTakenSec:    opts.TimeTaken,
		PassingScore:    p.Settings.PassingScore,
		Passed:          !incomplete && pct >= p.Settings.PassingScore,
		Incomplete:      incomplete,
		ErrorCount:      errorCount,
		Score:           totalScore,
		MaxScore:        totalMax,
		Percentage:      pct,
		Domains:         domainsOut,
		Questions:       results,
		GeneratedAt:     time.Now().UTC(),
	}
	scrubber.ScrubReport(report)
	return report
}

// QuestionOptions configures single-question evaluation.
type QuestionOptions struct {
	PackDir          string
	Question         schema.Question
	Answer           store.AnswerRecord
	SuggestedTimeSec int
	Runtime          engine.RuntimeContext
	ExtraEnv         map[string]string
	PreEnvError      error
	Driver           driver.Driver
	Targets          map[string]driver.TargetEndpoint
	BaseEnv          map[string]string
	CleanEnv         bool
	Scrubber         *Scrubber
}

// GradeQuestion evaluates a single lab or objective question with weighted partial credit.
func GradeQuestion(ctx context.Context, opts QuestionOptions) QuestionResult {
	q := opts.Question
	scrubber := opts.Scrubber
	if scrubber == nil {
		scrubber = NewScrubber()
	}

	res := QuestionResult{
		QuestionID:       q.ID,
		Title:            q.Title,
		Type:             q.Type,
		Domain:           q.Domain,
		MaxScore:         q.Weight,
		SuggestedTimeSec: opts.SuggestedTimeSec,
		TimeSpentSec:     opts.Answer.TimeSpentSeconds,
	}
	if q.Answer != nil {
		res.Explanation = q.Answer.Explanation
	}

	switch q.Type {
	case "single_choice", "multi_choice":
		passed, expected, got := gradeChoiceQuestion(q, opts.Answer.Selected)
		res.Passed = passed
		res.Status = statusForPassed(passed)
		if passed {
			res.Score = q.Weight
		}
		res.Checks = []CheckResult{{
			CheckID:     q.ID + ".answer",
			Description: "Selected choice matches canonical answer",
			Status:      res.Status,
			Passed:      passed,
			Score:       res.Score,
			MaxScore:    q.Weight,
			Ran:         "objective choice comparison",
			Expected:    expected,
			Got:         got,
		}}
		return scrubber.ScrubQuestionResult(res)

	case "short_answer":
		passed, expected, got := gradeShortAnswerQuestion(q, opts.Answer.TextAnswer)
		res.Passed = passed
		res.Status = statusForPassed(passed)
		if passed {
			res.Score = q.Weight
		}
		res.Checks = []CheckResult{{
			CheckID:     q.ID + ".answer",
			Description: "Short answer matches accepted values",
			Status:      res.Status,
			Passed:      passed,
			Score:       res.Score,
			MaxScore:    q.Weight,
			Ran:         "objective text comparison",
			Expected:    expected,
			Got:         got,
		}}
		return scrubber.ScrubQuestionResult(res)
	}

	if q.Grading == nil || len(q.Grading.Checks) == 0 {
		res.Status = CheckStatusFailed
		return scrubber.ScrubQuestionResult(res)
	}

	var qTimeout time.Duration
	if q.Grading.Timeout != "" {
		if d, err := time.ParseDuration(q.Grading.Timeout); err == nil && d > 0 {
			qTimeout = d
		}
	}

	qEnv := opts.ExtraEnv
	envErr := opts.PreEnvError
	if envErr == nil && len(q.Grading.EnvFrom) > 0 {
		limit := qTimeout
		if limit <= 0 {
			limit = defaultCheckTimeout
		}
		qEnv, envErr = resolveEnvFrom(ctx, limit, q.Grading.EnvFrom, opts.Runtime, opts.ExtraEnv, opts.BaseEnv, opts.CleanEnv, opts.Driver, opts.Targets, scrubber)
	}

	checks := make([]CheckResult, 0, len(q.Grading.Checks))
	var sumCheckMax, sumCheckEarned float64
	var errorCount int
	allPassed := true

	for _, chk := range q.Grading.Checks {
		var cr CheckResult
		if envErr != nil {
			maxS := chk.Weight
			if maxS <= 0 {
				maxS = 100
			}
			cr = scrubber.ScrubCheckResult(CheckResult{
				CheckID:     chk.ID,
				Description: chk.Description,
				Status:      CheckStatusError,
				MaxScore:    maxS,
				Ran:         chk.Probe,
				Expected:    "required credentials available",
				Got:         envErr.Error(),
				Error:       envErr.Error(),
			})
		} else {
			cr = runCheck(ctx, opts.PackDir, q.Target, qTimeout, chk, opts.Runtime, qEnv, opts.BaseEnv, opts.CleanEnv, opts.Driver, opts.Targets, scrubber)
		}
		checks = append(checks, cr)
		sumCheckMax += cr.MaxScore
		sumCheckEarned += cr.Score
		if cr.EffectiveStatus() == CheckStatusError {
			errorCount++
			allPassed = false
		} else if !cr.Passed {
			allPassed = false
		}
	}

	res.Checks = checks
	res.ErrorCount = errorCount
	res.Incomplete = errorCount > 0
	res.Passed = len(checks) > 0 && allPassed && !res.Incomplete
	switch {
	case res.Incomplete:
		res.Status = CheckStatusError
	case res.Passed:
		res.Status = CheckStatusPassed
	default:
		res.Status = CheckStatusFailed
	}
	if sumCheckMax > 0 {
		res.Score = round2(q.Weight * (sumCheckEarned / sumCheckMax))
	}
	return scrubber.ScrubQuestionResult(res)
}

func gradeChoiceQuestion(q schema.Question, selected []string) (bool, string, string) {
	if q.Answer == nil {
		return false, "answer configured", "missing answer key"
	}
	wantSet := make(map[string]struct{}, len(q.Answer.Correct))
	for _, id := range q.Answer.Correct {
		wantSet[id] = struct{}{}
	}
	gotSet := make(map[string]struct{}, len(selected))
	for _, id := range selected {
		gotSet[id] = struct{}{}
	}
	passed := len(wantSet) == len(gotSet) && len(wantSet) > 0
	if passed {
		for k := range wantSet {
			if _, ok := gotSet[k]; !ok {
				passed = false
				break
			}
		}
	}
	wantSorted := append([]string(nil), q.Answer.Correct...)
	gotSorted := append([]string(nil), selected...)
	sort.Strings(wantSorted)
	sort.Strings(gotSorted)
	return passed, strings.Join(wantSorted, ", "), strings.Join(gotSorted, ", ")
}

func gradeShortAnswerQuestion(q schema.Question, textAnswer string) (bool, string, string) {
	if q.Answer == nil || len(q.Answer.Accepted) == 0 {
		return false, "accepted answers configured", textAnswer
	}
	trimmed := strings.TrimSpace(textAnswer)
	for _, acc := range q.Answer.Accepted {
		if q.Answer.CaseSensitive {
			if trimmed == strings.TrimSpace(acc) {
				return true, strings.Join(q.Answer.Accepted, " | "), trimmed
			}
		} else if strings.EqualFold(trimmed, strings.TrimSpace(acc)) {
			return true, strings.Join(q.Answer.Accepted, " | "), trimmed
		}
	}
	return false, strings.Join(q.Answer.Accepted, " | "), trimmed
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}
