package engine

import (
	"bytes"
	"fmt"
	"os"
	"path"
	"path/filepath"

	"github.com/Ranjandas/urumi/internal/tmpl"
	"github.com/Ranjandas/urumi/pkg/schema"
)

// TargetInfo captures resolved runtime connection details for a provisioned target.
type TargetInfo struct {
	ID         string            `json:"id"`
	Label      string            `json:"label"`
	Host       string            `json:"host"`
	PublicHost string            `json:"publicHost,omitempty"`
	Ports      map[string]int    `json:"ports,omitempty"`
	URLs       map[string]string `json:"urls,omitempty"`
	Metadata   map[string]any    `json:"metadata,omitempty"`
}

// ProvisionResult represents the unified topology returned by any driver.
type ProvisionResult struct {
	Targets map[string]TargetInfo `json:"targets"`
	Outputs map[string]any        `json:"outputs"`
}

// RuntimeContext holds the frozen session topology and hook variables for template rendering.
type RuntimeContext struct {
	Session map[string]any        `json:"session"`
	Targets map[string]TargetInfo `json:"targets"`
	Outputs map[string]any        `json:"outputs"`
	Vars    map[string]string     `json:"vars"`
}

// RenderedQuestion contains what a candidate may see of a question, with all template expressions
// resolved.
type RenderedQuestion struct {
	ID             string  `json:"id"`
	Type           string  `json:"type"`
	Domain         string  `json:"domain"`
	Title          string  `json:"title"`
	Weight         float64 `json:"weight"`
	Target         string  `json:"target,omitempty"`
	ConnectionHint string  `json:"connectionHint,omitempty"`
	PromptMarkdown string  `json:"promptMarkdown"`
	// PromptDir is the prompt file's folder in the pack, with forward slashes. Pictures in the prompt are
	// relative to it; pictures in hints and the connection hint are relative to the pack's root.
	PromptDir string                  `json:"promptDir,omitempty"`
	Hints     []string                `json:"hints,omitempty"`
	Steps     []string                `json:"steps,omitempty"`
	Options   []schema.QuestionOption `json:"options,omitempty"`
}

// RenderedScenario contains the post-provision rendered topology brief and questions.
type RenderedScenario struct {
	TopologyMarkdown string `json:"topologyMarkdown,omitempty"`
	// TopologyDir is the Lab Brief's folder in the pack, with forward slashes.
	TopologyDir string             `json:"topologyDir,omitempty"`
	Questions   []RenderedQuestion `json:"questions"`
}

func (rc RuntimeContext) templateData() map[string]any {
	targetsMap := make(map[string]any, len(rc.Targets))
	for id, t := range rc.Targets {
		targetsMap[id] = map[string]any{
			"id":         t.ID,
			"label":      t.Label,
			"host":       t.Host,
			"publicHost": t.PublicHost,
			"ports":      t.Ports,
			"urls":       t.URLs,
			"metadata":   t.Metadata,
		}
	}
	outputsMap := rc.Outputs
	if outputsMap == nil {
		outputsMap = map[string]any{}
	}
	varsMap := rc.Vars
	if varsMap == nil {
		varsMap = map[string]string{}
	}
	sessMap := rc.Session
	if sessMap == nil {
		sessMap = map[string]any{}
	}
	return map[string]any{
		"session": sessMap,
		"targets": targetsMap,
		"outputs": outputsMap,
		"vars":    varsMap,
	}
}

// RenderTemplate renders a Go template string using RuntimeContext with missingkey=error.
func RenderTemplate(name, raw string, rc RuntimeContext) (string, error) {
	if !tmpl.Has(raw) {
		return raw, nil
	}
	t, err := tmpl.Parse(name, raw)
	if err != nil {
		return "", fmt.Errorf("parse template %s: %w", name, err)
	}
	var buf bytes.Buffer
	if err := t.Option("missingkey=error").Execute(&buf, rc.templateData()); err != nil {
		return "", fmt.Errorf("render template %s: %w", name, err)
	}
	return buf.String(), nil
}

// RenderScenario renders topologyFile, question prompts, hints, steps, and check templates.
func RenderScenario(packDir string, p *schema.Scenario, profileName string, rc RuntimeContext) (*RenderedScenario, error) {
	absPack, err := filepath.Abs(packDir)
	if err != nil {
		return nil, fmt.Errorf("resolve pack dir: %w", err)
	}

	if profileName == "" {
		profileName = p.Infrastructure.DefaultProfile
	}
	prof, ok := p.Infrastructure.Profiles[profileName]
	if !ok {
		return nil, fmt.Errorf("unknown profile %q", profileName)
	}

	out := &RenderedScenario{
		Questions: make([]RenderedQuestion, 0, len(p.Questions)),
	}

	if prof.TopologyFile != "" {
		rawTopo, err := os.ReadFile(filepath.Join(absPack, prof.TopologyFile))
		if err != nil {
			return nil, fmt.Errorf("read topologyFile %q: %w", prof.TopologyFile, err)
		}
		renderedTopo, err := RenderTemplate("topologyFile", string(rawTopo), rc)
		if err != nil {
			return nil, err
		}
		out.TopologyMarkdown = renderedTopo
		out.TopologyDir = path.Dir(filepath.ToSlash(prof.TopologyFile))
	}

	for _, q := range p.Questions {
		rawPrompt, err := os.ReadFile(filepath.Join(absPack, q.PromptFile))
		if err != nil {
			return nil, fmt.Errorf("read promptFile %q for %s: %w", q.PromptFile, q.ID, err)
		}
		promptMD, err := RenderTemplate(q.ID+".promptFile", string(rawPrompt), rc)
		if err != nil {
			return nil, err
		}
		connHint, err := RenderTemplate(q.ID+".connectionHint", q.ConnectionHint, rc)
		if err != nil {
			return nil, err
		}

		hints := make([]string, 0, len(q.Hints))
		for hi, h := range q.Hints {
			rh, err := RenderTemplate(fmt.Sprintf("%s.hints[%d]", q.ID, hi), h, rc)
			if err != nil {
				return nil, err
			}
			hints = append(hints, rh)
		}

		steps := make([]string, 0, len(q.Steps))
		for si, s := range q.Steps {
			rs, err := RenderTemplate(fmt.Sprintf("%s.steps[%d]", q.ID, si), s, rc)
			if err != nil {
				return nil, err
			}
			steps = append(steps, rs)
		}

		// Render the checks only to report template errors. They hold the expected answers, so they
		// must never be part of the result, which is sent to the browser.
		if q.Grading != nil {
			for _, chk := range q.Grading.Checks {
				if _, err := renderCheck(q.ID, chk, rc); err != nil {
					return nil, err
				}
			}
		}

		out.Questions = append(out.Questions, RenderedQuestion{
			ID:             q.ID,
			Type:           q.Type,
			Domain:         q.Domain,
			Title:          q.Title,
			Weight:         q.Weight,
			Target:         q.Target,
			ConnectionHint: connHint,
			PromptMarkdown: promptMD,
			PromptDir:      path.Dir(filepath.ToSlash(q.PromptFile)),
			Hints:          hints,
			Steps:          steps,
			Options:        q.Options,
		})
	}

	return out, nil
}

func renderCheck(qID string, chk schema.CheckSpec, rc RuntimeContext) (schema.CheckSpec, error) {
	prefix := qID + ".checks." + chk.ID
	var err error
	if chk.Description, err = RenderTemplate(prefix+".description", chk.Description, rc); err != nil {
		return chk, err
	}
	if chk.Cmd, err = RenderTemplate(prefix+".cmd", chk.Cmd, rc); err != nil {
		return chk, err
	}
	if chk.Path, err = RenderTemplate(prefix+".path", chk.Path, rc); err != nil {
		return chk, err
	}
	if chk.URL, err = RenderTemplate(prefix+".url", chk.URL, rc); err != nil {
		return chk, err
	}
	if chk.Body, err = RenderTemplate(prefix+".body", chk.Body, rc); err != nil {
		return chk, err
	}
	if chk.Headers != nil {
		hdrs := make(map[string]string, len(chk.Headers))
		for k, v := range chk.Headers {
			rv, err := RenderTemplate(prefix+".headers."+k, v, rc)
			if err != nil {
				return chk, err
			}
			hdrs[k] = rv
		}
		chk.Headers = hdrs
	}
	if chk.Assert != nil {
		renderedAssert, err := renderAnyValue(prefix+".assert", chk.Assert, rc)
		if err != nil {
			return chk, err
		}
		if m, ok := renderedAssert.(map[string]any); ok {
			chk.Assert = m
		}
	}
	return chk, nil
}

func renderAnyValue(prefix string, val any, rc RuntimeContext) (any, error) {
	switch v := val.(type) {
	case string:
		return RenderTemplate(prefix, v, rc)
	case []any:
		out := make([]any, len(v))
		for i, elem := range v {
			re, err := renderAnyValue(fmt.Sprintf("%s[%d]", prefix, i), elem, rc)
			if err != nil {
				return nil, err
			}
			out[i] = re
		}
		return out, nil
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, elem := range v {
			re, err := renderAnyValue(prefix+"."+k, elem, rc)
			if err != nil {
				return nil, err
			}
			out[k] = re
		}
		return out, nil
	default:
		return val, nil
	}
}
