package tmpl

import (
	"strings"
	"testing"
)

var roots = []string{"outputs", "session", "targets", "vars"}

// These are the formats that the delimiters were chosen for: packs teach tools
// that use them, so they must come out unchanged.
func TestOtherToolsTemplatesAreUnchanged(t *testing.T) {
	for name, s := range map[string]string{
		"docker":     `docker inspect --format '{{.State.Running}}' web`,
		"kubectl":    `kubectl get po -o go-template='{{range .items}}{{.metadata.name}}{{"\n"}}{{end}}'`,
		"helm":       `image: "{{ .Values.image.repository }}:{{ .Values.image.tag | default .Chart.AppVersion }}"`,
		"vaultagent": "{{- with secret \"secret/data/app\" -}}\npw={{ .Data.data.password }}\n{{- end -}}",
		"shell":      `echo "${HOME}/${X:-a}" $${Y} ${#A[@]} $((1+2)) "$1"`,
		"hcl":        `name = "web-${var.env}-${each.key}" # %{ if true }x%{ endif } $${literal}`,
		"awk":        `awk '{print $1}{{x=1}}'`,
	} {
		tpl, err := Parse(name, s+" ${{ .outputs.v }}")
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		var b strings.Builder
		if err := tpl.Execute(&b, map[string]any{"outputs": map[string]any{"v": "ok"}}); err != nil || b.String() != s+" ok" {
			t.Errorf("%s: got %q, %v", name, b.String(), err)
		}
		if old := MissingDollar(s); old != "" {
			t.Errorf("%s: %q taken for an old Urumi value", name, old)
		}
	}
}

func TestEscape(t *testing.T) {
	tpl, err := Parse("x", `${{ "${{" }} github.ref }}`)
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	if err := tpl.Execute(&b, nil); err != nil || b.String() != "${{ github.ref }}" {
		t.Errorf("got %q, %v", b.String(), err)
	}
}

func TestMissingDollar(t *testing.T) {
	for s, want := range map[string]string{
		`cd {{ .outputs.dir }}`:                  `{{ .outputs.dir }}`,
		`{{ index .outputs "a-b" }}`:             `{{ index .outputs "a-b" }}`,
		`${{ .outputs.a }} {{- .ports.http -}}`:  `{{- .ports.http -}}`,
		`${{ .outputs.dir }} ${{ .session.id }}`: ``,
	} {
		if got := MissingDollar(s); got != want {
			t.Errorf("MissingDollar(%q) = %q, want %q", s, got, want)
		}
	}
}

func TestCheckRoots(t *testing.T) {
	for s, ok := range map[string]bool{
		`${{ .outputs.a }}`: true,
		`${{ if eq .vars.A "x" }}${{ .targets.t.host }}${{ end }}`: true,
		`${{ range .outputs.list }}${{ .name }}${{ end }}`:         true,
		`${{ .State.Running }}`:                                    false,
		`${{ if .vars.A }}${{ else }}${{ .oops }}${{ end }}`:       false,
		`${{ printf "%s" (index .output "a") }}`:                   false,
	} {
		tpl, err := Parse("x", s)
		if err != nil {
			t.Fatal(err)
		}
		if err := CheckRoots(tpl, roots); (err == nil) != ok {
			t.Errorf("CheckRoots(%q) = %v", s, err)
		}
	}
}
