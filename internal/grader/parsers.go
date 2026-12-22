package grader

import (
	"bufio"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/BurntSushi/toml"
	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
	"gopkg.in/yaml.v3"
)

// IsSupportedParseFormat reports whether format is recognized by ParseContent.
func IsSupportedParseFormat(format string) bool {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "", "raw", "text", "json", "yaml", "yml", "toml", "hcl", "tf", "tfvars", "ini", "lines":
		return true
	default:
		return false
	}
}

// ParseContent decodes raw text into Go maps/slices according to format.
func ParseContent(format, raw string) (any, error) {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "", "raw", "text":
		return raw, nil
	case "json":
		var v any
		if err := json.Unmarshal([]byte(raw), &v); err != nil {
			return nil, fmt.Errorf("parse json: %w", err)
		}
		return normalizeParsedValue(v), nil
	case "yaml", "yml":
		var v any
		if err := yaml.Unmarshal([]byte(raw), &v); err != nil {
			return nil, fmt.Errorf("parse yaml: %w", err)
		}
		return normalizeParsedValue(v), nil
	case "toml":
		var v any
		if _, err := toml.Decode(raw, &v); err != nil {
			return nil, fmt.Errorf("parse toml: %w", err)
		}
		return normalizeParsedValue(v), nil
	case "hcl", "tf", "tfvars":
		return parseHCL(raw)
	case "ini":
		return parseINI(raw), nil
	case "lines":
		return parseLines(raw), nil
	default:
		return nil, fmt.Errorf("unsupported parse format %q", format)
	}
}

func parseLines(raw string) []any {
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	normalized = strings.TrimSuffix(normalized, "\n")
	if normalized == "" {
		return []any{}
	}
	parts := strings.Split(normalized, "\n")
	out := make([]any, len(parts))
	for i, p := range parts {
		out[i] = p
	}
	return out
}

// parseINI reads sections and keys. A file may have a top-level key and a section with the same name. The section
// is used then, because it holds more.
func parseINI(raw string) map[string]any {
	root := make(map[string]any)
	section := ""
	sectionMap := func() map[string]any {
		m, ok := root[section].(map[string]any)
		if !ok {
			m = make(map[string]any)
			root[section] = m
		}
		return m
	}
	scanner := bufio.NewScanner(strings.NewReader(raw))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section = strings.TrimSpace(line[1 : len(line)-1])
			if section != "" {
				sectionMap()
			}
			continue
		}
		eq := strings.IndexByte(line, '=')
		if eq < 0 {
			continue
		}
		key := strings.TrimSpace(line[:eq])
		val := strings.TrimSpace(line[eq+1:])
		val = strings.Trim(val, `"'`)
		if section != "" {
			sectionMap()[key] = val
		} else if _, isSection := root[key].(map[string]any); !isSection {
			root[key] = val
		}
	}
	return root
}

func parseHCL(raw string) (map[string]any, error) {
	src := []byte(raw)
	file, diags := hclsyntax.ParseConfig(src, "probe.hcl", hcl.Pos{Line: 1, Column: 1})
	if diags.HasErrors() {
		return nil, fmt.Errorf("parse hcl: %s", diags.Error())
	}
	body, ok := file.Body.(*hclsyntax.Body)
	if !ok {
		return map[string]any{}, nil
	}
	return hclBodyToMap(body, src), nil
}

func hclBodyToMap(body *hclsyntax.Body, src []byte) map[string]any {
	out := make(map[string]any)
	for name, attr := range body.Attributes {
		val, diags := attr.Expr.Value(nil)
		if diags.HasErrors() {
			out[name] = strings.TrimSpace(string(attr.Expr.Range().SliceBytes(src)))
			continue
		}
		out[name] = ctyValueToGo(val)
	}
	for _, blk := range body.Blocks {
		blockMap := hclBodyToMap(blk.Body, src)
		insertHCLBlock(out, blk.Type, blk.Labels, blockMap)
	}
	return out
}

func insertHCLBlock(root map[string]any, blockType string, labels []string, val map[string]any) {
	if len(labels) == 0 {
		if existing, ok := root[blockType]; ok {
			switch cur := existing.(type) {
			case []any:
				root[blockType] = append(cur, val)
			default:
				root[blockType] = []any{cur, val}
			}
			return
		}
		root[blockType] = val
		return
	}

	curMap := ensureSubMap(root, blockType)
	for i := 0; i < len(labels)-1; i++ {
		curMap = ensureSubMap(curMap, labels[i])
	}
	last := labels[len(labels)-1]
	curMap[last] = val
}

func ensureSubMap(parent map[string]any, key string) map[string]any {
	if existing, ok := parent[key]; ok {
		if m, isMap := existing.(map[string]any); isMap {
			return m
		}
	}
	m := make(map[string]any)
	parent[key] = m
	return m
}

func ctyValueToGo(v cty.Value) any {
	if v.IsNull() || !v.IsKnown() {
		return nil
	}
	t := v.Type()
	switch {
	case t == cty.String:
		return v.AsString()
	case t == cty.Bool:
		return v.True()
	case t == cty.Number:
		bf := v.AsBigFloat()
		if i, acc := bf.Int64(); acc == 0 {
			return int(i)
		}
		f, _ := bf.Float64()
		return f
	case t.IsListType() || t.IsTupleType() || t.IsSetType():
		it := v.ElementIterator()
		var out []any
		for it.Next() {
			_, elem := it.Element()
			out = append(out, ctyValueToGo(elem))
		}
		return out
	case t.IsMapType() || t.IsObjectType():
		it := v.ElementIterator()
		out := make(map[string]any)
		for it.Next() {
			k, elem := it.Element()
			out[k.AsString()] = ctyValueToGo(elem)
		}
		return out
	default:
		return v.GoString()
	}
}

func normalizeParsedValue(v any) any {
	switch x := v.(type) {
	case map[any]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[fmt.Sprint(k)] = normalizeParsedValue(val)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[k] = normalizeParsedValue(val)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = normalizeParsedValue(item)
		}
		return out
	case []string:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = item
		}
		return out
	default:
		return v
	}
}
