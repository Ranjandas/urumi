package grader

import (
	"sort"
	"strings"
	"sync"
)

// RedactedPlaceholder replaces any sensitive credential string detected in diagnostics or reports.
const RedactedPlaceholder = "[REDACTED]"

// Scrubber tracks secret values resolved during grading and scrubs every occurrence
// (longest secrets first) from logs, check diagnostics, and exported reports.
type Scrubber struct {
	mu      sync.RWMutex
	secrets map[string]struct{}
}

// NewScrubber creates an empty Scrubber.
func NewScrubber() *Scrubber {
	return &Scrubber{
		secrets: make(map[string]struct{}),
	}
}

// Add registers a sensitive value for automatic redaction.
func (s *Scrubber) Add(secret string) {
	if s == nil || secret == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.secrets[secret] = struct{}{}
	if trimmed := strings.TrimSpace(secret); len(trimmed) >= 4 {
		s.secrets[trimmed] = struct{}{}
	}
	if strings.Contains(secret, "\r\n") {
		norm := strings.ReplaceAll(secret, "\r\n", "\n")
		s.secrets[norm] = struct{}{}
		if trimmed := strings.TrimSpace(norm); len(trimmed) >= 4 {
			s.secrets[trimmed] = struct{}{}
		}
	}
}

// ScrubString replaces every registered secret in input with "[REDACTED]".
func (s *Scrubber) ScrubString(input string) string {
	if s == nil || input == "" {
		return input
	}
	s.mu.RLock()
	if len(s.secrets) == 0 {
		s.mu.RUnlock()
		return input
	}
	list := make([]string, 0, len(s.secrets))
	for sec := range s.secrets {
		list = append(list, sec)
	}
	s.mu.RUnlock()

	sort.Slice(list, func(i, j int) bool {
		if len(list[i]) != len(list[j]) {
			return len(list[i]) > len(list[j])
		}
		return list[i] < list[j]
	})

	out := input
	for _, sec := range list {
		out = strings.ReplaceAll(out, sec, RedactedPlaceholder)
	}
	return out
}

// ScrubCheckResult scrubs every text diagnostic field in a CheckResult.
func (s *Scrubber) ScrubCheckResult(cr CheckResult) CheckResult {
	cr.Description = s.ScrubString(cr.Description)
	cr.Ran = s.ScrubString(cr.Ran)
	cr.Expected = s.ScrubString(cr.Expected)
	cr.Got = s.ScrubString(cr.Got)
	cr.Error = s.ScrubString(cr.Error)
	return cr
}

// ScrubQuestionResult scrubs all nested CheckResults and explanation fields.
func (s *Scrubber) ScrubQuestionResult(qr QuestionResult) QuestionResult {
	qr.Explanation = s.ScrubString(qr.Explanation)
	if len(qr.Checks) > 0 {
		out := make([]CheckResult, len(qr.Checks))
		for i, cr := range qr.Checks {
			out[i] = s.ScrubCheckResult(cr)
		}
		qr.Checks = out
	}
	return qr
}

// ScrubReport redacts registered secrets across every question in an ExamReport.
func (s *Scrubber) ScrubReport(rep *ExamReport) {
	if rep == nil || s == nil {
		return
	}
	for i := range rep.Questions {
		rep.Questions[i] = s.ScrubQuestionResult(rep.Questions[i])
	}
}
