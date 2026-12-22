package grader

import (
	"maps"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/Ranjandas/urumi/internal/applog"
)

// RedactedPlaceholder replaces any sensitive credential string detected in diagnostics or reports.
const RedactedPlaceholder = "[REDACTED]"

// Scrubber tracks secret values resolved during grading and scrubs every occurrence
// (longest secrets first) from logs, check diagnostics, and exported reports.
type Scrubber struct {
	mu      sync.RWMutex
	secrets map[string]struct{}
	short   map[string]struct{}
}

// minSecretLength is the length from which a value counts as a secret without being marked as one. Hiding a value
// such as 1 everywhere makes results unreadable, and doesn't hide it: the gaps show where it was.
const minSecretLength = 4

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
	applog.Hide(secret)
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

// noteShort remembers that the value called name is shown, because it is short and not marked as a secret.
func (s *Scrubber) noteShort(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.short == nil {
		s.short = make(map[string]struct{})
	}
	s.short[name] = struct{}{}
}

// ShortValues returns the names of the values that are shown because they are short and not marked as secrets.
func (s *Scrubber) ShortValues() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return slices.Sorted(maps.Keys(s.short))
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

// ScrubReport redacts registered secrets across every question in an Report.
func (s *Scrubber) ScrubReport(rep *Report) {
	if rep == nil || s == nil {
		return
	}
	for i := range rep.Questions {
		rep.Questions[i] = s.ScrubQuestionResult(rep.Questions[i])
	}
}
