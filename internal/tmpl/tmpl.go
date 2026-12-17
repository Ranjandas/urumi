// Package tmpl parses the ${{ }} template values that packs use.
package tmpl

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"text/template"
	"text/template/parse"
)

// Open and Close surround a template value. Docker, Helm, kubectl, Vault Agent
// and Consul Template all use a plain {{ }}, so packs must not.
const (
	Open  = "${{"
	Close = "}}"
)

// Has reports whether text contains a template value.
func Has(text string) bool { return strings.Contains(text, Open) }

// Parse parses text with Urumi's delimiters.
func Parse(name, text string) (*template.Template, error) {
	return template.New(name).Delims(Open, Close).Parse(text)
}

// The [^$] keeps ${{ }} from matching.
var missingDollarRe = regexp.MustCompile(`(?:^|[^$])(\{\{[^{}]*\.(?:outputs|vars|targets|session|ports)\b[^{}]*\}\})`)

// MissingDollar returns the first {{ }} in text that looks like an Urumi template value without
// its $, or "".
func MissingDollar(text string) string {
	if m := missingDollarRe.FindStringSubmatch(text); m != nil {
		return m[1]
	}
	return ""
}

// CheckRoots returns an error if a template reads a top-level value that is not
// in roots, such as .State in a Docker format string.
func CheckRoots(t *template.Template, roots []string) error {
	if t.Tree == nil {
		return nil
	}
	var bad string
	var walk func(parse.Node)
	list := func(l *parse.ListNode) {
		if l != nil {
			for _, n := range l.Nodes {
				walk(n)
			}
		}
	}
	walk = func(n parse.Node) {
		switch n := n.(type) {
		case *parse.ActionNode:
			walk(n.Pipe)
		case *parse.IfNode:
			walk(n.Pipe)
			list(n.List)
			list(n.ElseList)
		// "with" and "range" change what a dot means in their body.
		case *parse.WithNode:
			walk(n.Pipe)
			list(n.ElseList)
		case *parse.RangeNode:
			walk(n.Pipe)
			list(n.ElseList)
		case *parse.PipeNode:
			for _, c := range n.Cmds {
				for _, a := range c.Args {
					walk(a)
				}
			}
		case *parse.ChainNode:
			walk(n.Node)
		case *parse.FieldNode:
			if bad == "" && !slices.Contains(roots, n.Ident[0]) {
				bad = n.Ident[0]
			}
		}
	}
	list(t.Root)
	if bad != "" {
		return fmt.Errorf("unknown value .%s: use one of .%s", bad, strings.Join(roots, ", ."))
	}
	return nil
}
