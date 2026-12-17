package grader

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"cel.dev/cel-go/cel"
)

const celInterruptCheckFrequency uint = 100

// EvaluateAssertions checks every assertion rule in assertMap against probe data.
func EvaluateAssertions(data map[string]any, assertMap map[string]any) (bool, string, string, error) {
	return evaluateAssertions(context.Background(), data, assertMap, nil)
}

// EvaluateAssertionsContext checks every assertion rule in assertMap against probe data,
// respecting ctx cancellation/deadlines during CEL evaluation.
func EvaluateAssertionsContext(ctx context.Context, data map[string]any, assertMap map[string]any) (bool, string, string, error) {
	return evaluateAssertions(ctx, data, assertMap, nil)
}

type evalCtx struct {
	ctx      context.Context
	scrubber *Scrubber
}

func (ec evalCtx) scrub(s string) string {
	if ec.scrubber == nil || s == "" {
		return s
	}
	return ec.scrubber.ScrubString(s)
}

func (ec evalCtx) formatSummary(v any) string {
	return truncateSummary(ec.scrub(fmt.Sprintf("%v", v)), 180)
}

func (ec evalCtx) quote(s string) string {
	return fmt.Sprintf("%q", ec.scrub(s))
}

func (ec evalCtx) formatFieldGot(label string, actual any, exists bool) string {
	if !exists {
		return fmt.Sprintf("%s=<missing>", label)
	}
	return fmt.Sprintf("%s=%s", label, ec.formatSummary(actual))
}

func evaluateAssertions(ctx context.Context, data map[string]any, assertMap map[string]any, scrubber *Scrubber) (bool, string, string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	ec := evalCtx{ctx: ctx, scrubber: scrubber}
	return ec.evaluateAssertions(data, assertMap)
}

func (ec evalCtx) evaluateAssertions(data map[string]any, assertMap map[string]any) (bool, string, string, error) {
	if len(assertMap) == 0 {
		return false, "at least one assertion", "none", fmt.Errorf("check assert block cannot be empty")
	}

	keys := make([]string, 0, len(assertMap))
	for k := range assertMap {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var expectedParts []string
	var gotParts []string

	for _, key := range keys {
		spec := assertMap[key]

		switch key {
		case "cel":
			ok, expStr, gotStr, err := ec.evalCELSpec(data, spec)
			if err != nil {
				return false, expStr, gotStr, err
			}
			expectedParts = append(expectedParts, expStr)
			gotParts = append(gotParts, gotStr)
			if !ok {
				return false, strings.Join(expectedParts, "; "), strings.Join(gotParts, "; "), nil
			}
			continue

		case "all_of":
			items, ok := toMapSlice(spec)
			if !ok {
				return false, "all_of array", ec.formatSummary(spec), fmt.Errorf("all_of must be an array of assertion maps")
			}
			for _, sub := range items {
				passed, expStr, gotStr, err := ec.evaluateAssertions(data, sub)
				if err != nil {
					return false, expStr, gotStr, err
				}
				if !passed {
					return false, fmt.Sprintf("all_of(%s)", expStr), gotStr, nil
				}
			}
			expectedParts = append(expectedParts, fmt.Sprintf("all_of(%d rules)", len(items)))
			gotParts = append(gotParts, "all passed")
			continue

		case "any_of":
			items, ok := toMapSlice(spec)
			if !ok || len(items) == 0 {
				return false, "any_of array", ec.formatSummary(spec), fmt.Errorf("any_of must be a non-empty array of assertion maps")
			}
			var anyPassed bool
			var subExpected []string
			var subGot []string
			for _, sub := range items {
				passed, expStr, gotStr, err := ec.evaluateAssertions(data, sub)
				if err != nil {
					return false, expStr, gotStr, err
				}
				subExpected = append(subExpected, expStr)
				subGot = append(subGot, gotStr)
				if passed {
					anyPassed = true
					break
				}
			}
			if !anyPassed {
				return false, fmt.Sprintf("any_of(%s)", strings.Join(subExpected, " | ")), strings.Join(subGot, " | "), nil
			}
			expectedParts = append(expectedParts, "any_of(...)")
			gotParts = append(gotParts, "matched")
			continue

		case "not":
			sub, ok := toStringMap(spec)
			if !ok {
				return false, "not assertion map", ec.formatSummary(spec), fmt.Errorf("not must be an assertion map")
			}
			passed, expStr, gotStr, err := ec.evaluateAssertions(data, sub)
			if err != nil {
				return false, expStr, gotStr, err
			}
			if passed {
				return false, fmt.Sprintf("not(%s)", expStr), gotStr, nil
			}
			expectedParts = append(expectedParts, fmt.Sprintf("not(%s)", expStr))
			gotParts = append(gotParts, "negated ok")
			continue
		}

		actual, exists := resolveField(data, key)
		matched, expDesc, gotDesc, err := ec.matchValue(actual, exists, key, spec)
		if err != nil {
			return false, expDesc, gotDesc, err
		}
		expectedParts = append(expectedParts, expDesc)
		gotParts = append(gotParts, gotDesc)
		if !matched {
			return false, strings.Join(expectedParts, "; "), strings.Join(gotParts, "; "), nil
		}
	}

	return true, strings.Join(expectedParts, "; "), strings.Join(gotParts, "; "), nil
}

func (ec evalCtx) evalCELSpec(data map[string]any, spec any) (bool, string, string, error) {
	ctx := ec.ctx
	if ctx == nil {
		ctx = context.Background()
	}

	var exprs []string
	switch v := spec.(type) {
	case string:
		exprs = []string{v}
	case []string:
		exprs = v
	case []any:
		for _, item := range v {
			s, ok := item.(string)
			if !ok {
				return false, "cel string expressions", ec.formatSummary(spec), fmt.Errorf("cel entries must be strings")
			}
			exprs = append(exprs, s)
		}
	default:
		return false, "cel expression", ec.formatSummary(spec), fmt.Errorf("cel must be a string or list of strings")
	}

	opts := make([]cel.EnvOption, 0, len(data))
	for k := range data {
		opts = append(opts, cel.Variable(k, cel.DynType))
	}
	env, err := cel.NewEnv(opts...)
	if err != nil {
		return false, "valid cel environment", ec.scrub(err.Error()), err
	}

	for _, expr := range exprs {
		if err := ctx.Err(); err != nil {
			return false, fmt.Sprintf("cel(%s)", ec.scrub(expr)), ec.scrub(err.Error()), err
		}
		ast, issues := env.Compile(expr)
		if issues != nil && issues.Err() != nil {
			return false, fmt.Sprintf("cel(%s)", ec.scrub(expr)), ec.scrub(issues.Err().Error()), fmt.Errorf("compile cel %s: %w", ec.quote(expr), issues.Err())
		}
		prg, err := env.Program(ast, cel.InterruptCheckFrequency(celInterruptCheckFrequency))
		if err != nil {
			return false, fmt.Sprintf("cel(%s)", ec.scrub(expr)), ec.scrub(err.Error()), fmt.Errorf("program cel %s: %w", ec.quote(expr), err)
		}
		out, _, err := prg.ContextEval(ctx, data)
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
				return false, fmt.Sprintf("cel(%s)", ec.scrub(expr)), ec.scrub(err.Error()), err
			}
			return false, fmt.Sprintf("cel(%s)", ec.scrub(expr)), ec.scrub(err.Error()), nil
		}
		b, ok := out.Value().(bool)
		if !ok || !b {
			return false, fmt.Sprintf("cel(%s) == true", ec.scrub(expr)), ec.formatSummary(out.Value()), nil
		}
	}
	return true, fmt.Sprintf("cel(%s)", ec.scrub(strings.Join(exprs, " && "))), "true", nil
}

func (ec evalCtx) matchValue(actual any, exists bool, fieldLabel string, spec any) (bool, string, string, error) {
	if matcherMap, ok := toStringMap(spec); ok {
		return ec.matchWithOperators(actual, exists, fieldLabel, matcherMap)
	}
	if !exists {
		return false, fmt.Sprintf("%s == %s", fieldLabel, ec.formatSummary(spec)), "<missing>", nil
	}
	if valuesEqual(actual, spec) {
		return true, fmt.Sprintf("%s == %s", fieldLabel, ec.formatSummary(spec)), fmt.Sprintf("%s=%s", fieldLabel, ec.formatSummary(actual)), nil
	}
	return false, fmt.Sprintf("%s == %s", fieldLabel, ec.formatSummary(spec)), fmt.Sprintf("%s=%s", fieldLabel, ec.formatSummary(actual)), nil
}

func (ec evalCtx) matchWithOperators(actual any, exists bool, fieldLabel string, ops map[string]any) (bool, string, string, error) {
	keys := make([]string, 0, len(ops))
	for k := range ops {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var expParts []string
	var gotParts []string

	for _, op := range keys {
		arg := ops[op]

		// Support shorthand nested jsonpath maps when key begins with "$."
		if strings.HasPrefix(op, "$.") {
			subVal, subOK := resolveField(actual, op)
			ok, expStr, gotStr, err := ec.matchValue(subVal, subOK, fieldLabel+op[1:], arg)
			if err != nil {
				return false, expStr, gotStr, err
			}
			expParts = append(expParts, expStr)
			gotParts = append(gotParts, gotStr)
			if !ok {
				return false, strings.Join(expParts, "; "), strings.Join(gotParts, "; "), nil
			}
			continue
		}

		switch op {
		case "exists":
			want, ok := arg.(bool)
			if !ok {
				return false, "exists: bool", ec.formatSummary(arg), fmt.Errorf("exists matcher requires boolean")
			}
			// Also support `exists` inside file probe where data["exists"] is itself bool
			actualExists := exists
			if exists {
				if b, isBool := actual.(bool); isBool {
					actualExists = b
				} else if actual == nil {
					actualExists = false
				}
			}
			exp := fmt.Sprintf("%s exists=%v", fieldLabel, want)
			got := fmt.Sprintf("%s exists=%v", fieldLabel, actualExists)
			if actualExists != want {
				return false, exp, got, nil
			}
			expParts = append(expParts, exp)
			gotParts = append(gotParts, got)

		case "eq":
			if !exists || !valuesEqual(actual, arg) {
				return false, fmt.Sprintf("%s == %s", fieldLabel, ec.formatSummary(arg)), ec.formatFieldGot(fieldLabel, actual, exists), nil
			}
			expParts = append(expParts, fmt.Sprintf("%s == %s", fieldLabel, ec.formatSummary(arg)))
			gotParts = append(gotParts, ec.formatFieldGot(fieldLabel, actual, exists))

		case "neq":
			if exists && valuesEqual(actual, arg) {
				return false, fmt.Sprintf("%s != %s", fieldLabel, ec.formatSummary(arg)), ec.formatFieldGot(fieldLabel, actual, exists), nil
			}
			expParts = append(expParts, fmt.Sprintf("%s != %s", fieldLabel, ec.formatSummary(arg)))
			gotParts = append(gotParts, ec.formatFieldGot(fieldLabel, actual, exists))

		case "gt", "gte", "lt", "lte":
			aNum, aOK := toFloat(actual)
			bNum, bOK := toFloat(arg)
			if !exists || !aOK || !bOK {
				return false, fmt.Sprintf("%s %s %s", fieldLabel, op, ec.formatSummary(arg)), ec.formatFieldGot(fieldLabel, actual, exists), nil
			}
			pass := (op == "gt" && aNum > bNum) ||
				(op == "gte" && aNum >= bNum) ||
				(op == "lt" && aNum < bNum) ||
				(op == "lte" && aNum <= bNum)
			if !pass {
				return false, fmt.Sprintf("%s %s %s", fieldLabel, op, ec.formatSummary(arg)), ec.formatFieldGot(fieldLabel, actual, exists), nil
			}
			expParts = append(expParts, fmt.Sprintf("%s %s %s", fieldLabel, op, ec.formatSummary(arg)))
			gotParts = append(gotParts, ec.formatFieldGot(fieldLabel, actual, exists))

		case "between":
			minVal, maxVal, ok := extractRange(arg)
			aNum, aOK := toFloat(actual)
			if !ok {
				return false, "between: [min, max]", ec.formatSummary(arg), fmt.Errorf("between requires [min, max]")
			}
			if !exists || !aOK || aNum < minVal || aNum > maxVal {
				return false, fmt.Sprintf("%s between [%v, %v]", fieldLabel, minVal, maxVal), ec.formatFieldGot(fieldLabel, actual, exists), nil
			}
			expParts = append(expParts, fmt.Sprintf("%s between [%v, %v]", fieldLabel, minVal, maxVal))
			gotParts = append(gotParts, ec.formatFieldGot(fieldLabel, actual, exists))

		case "in", "not_in":
			items, ok := toAnySlice(arg)
			if !ok {
				return false, op + " array", ec.formatSummary(arg), fmt.Errorf("%s requires list", op)
			}
			found := false
			for _, candidate := range items {
				if exists && valuesEqual(actual, candidate) {
					found = true
					break
				}
			}
			if (op == "in" && !found) || (op == "not_in" && found) {
				return false, fmt.Sprintf("%s %s %s", fieldLabel, op, ec.formatSummary(items)), ec.formatFieldGot(fieldLabel, actual, exists), nil
			}
			expParts = append(expParts, fmt.Sprintf("%s %s ...", fieldLabel, op))
			gotParts = append(gotParts, ec.formatFieldGot(fieldLabel, actual, exists))

		case "contains", "not_contains":
			has := containsValue(actual, arg, exists)
			if (op == "contains" && !has) || (op == "not_contains" && has) {
				return false, fmt.Sprintf("%s %s %s", fieldLabel, op, ec.formatSummary(arg)), ec.formatFieldGot(fieldLabel, actual, exists), nil
			}
			expParts = append(expParts, fmt.Sprintf("%s %s %s", fieldLabel, op, ec.formatSummary(arg)))
			gotParts = append(gotParts, ec.formatFieldGot(fieldLabel, actual, exists))

		case "starts_with":
			prefix := fmt.Sprint(arg)
			if !exists || !strings.HasPrefix(fmt.Sprint(actual), prefix) {
				return false, fmt.Sprintf("%s starts_with %s", fieldLabel, ec.quote(prefix)), ec.formatFieldGot(fieldLabel, actual, exists), nil
			}
			expParts = append(expParts, fmt.Sprintf("%s starts_with %s", fieldLabel, ec.quote(prefix)))
			gotParts = append(gotParts, ec.formatFieldGot(fieldLabel, actual, exists))

		case "ends_with":
			suffix := fmt.Sprint(arg)
			if !exists || !strings.HasSuffix(fmt.Sprint(actual), suffix) {
				return false, fmt.Sprintf("%s ends_with %s", fieldLabel, ec.quote(suffix)), ec.formatFieldGot(fieldLabel, actual, exists), nil
			}
			expParts = append(expParts, fmt.Sprintf("%s ends_with %s", fieldLabel, ec.quote(suffix)))
			gotParts = append(gotParts, ec.formatFieldGot(fieldLabel, actual, exists))

		case "matches":
			pat := fmt.Sprint(arg)
			re, err := regexp.Compile(pat)
			if err != nil {
				return false, fmt.Sprintf("valid regex %s", ec.quote(pat)), ec.scrub(err.Error()), fmt.Errorf("invalid regex %s: %w", ec.quote(pat), err)
			}
			if !exists || !re.MatchString(fmt.Sprint(actual)) {
				return false, fmt.Sprintf("%s matches /%s/", fieldLabel, ec.scrub(pat)), ec.formatFieldGot(fieldLabel, actual, exists), nil
			}
			expParts = append(expParts, fmt.Sprintf("%s matches /%s/", fieldLabel, ec.scrub(pat)))
			gotParts = append(gotParts, ec.formatFieldGot(fieldLabel, actual, exists))

		case "empty":
			want, ok := arg.(bool)
			if !ok {
				return false, "empty: bool", ec.formatSummary(arg), fmt.Errorf("empty matcher requires boolean")
			}
			isEmp := valueLen(actual, exists) == 0
			if isEmp != want {
				return false, fmt.Sprintf("%s empty=%v", fieldLabel, want), fmt.Sprintf("len=%d", valueLen(actual, exists)), nil
			}
			expParts = append(expParts, fmt.Sprintf("%s empty=%v", fieldLabel, want))
			gotParts = append(gotParts, fmt.Sprintf("empty=%v", isEmp))

		case "length":
			n := valueLen(actual, exists)
			ok, expStr, gotStr, err := ec.matchValue(n, exists, fieldLabel+".length", arg)
			if err != nil {
				return false, expStr, gotStr, err
			}
			if !ok {
				return false, expStr, gotStr, nil
			}
			expParts = append(expParts, expStr)
			gotParts = append(gotParts, gotStr)

		case "has_key":
			keyName := fmt.Sprint(arg)
			m, isMap := toStringMap(actual)
			_, has := m[keyName]
			if !exists || !isMap || !has {
				return false, fmt.Sprintf("%s has_key %s", fieldLabel, ec.quote(keyName)), ec.formatFieldGot(fieldLabel, actual, exists), nil
			}
			expParts = append(expParts, fmt.Sprintf("%s has_key %s", fieldLabel, ec.quote(keyName)))
			gotParts = append(gotParts, "present")

		case "every", "some":
			items, ok := toAnySlice(actual)
			if !exists || !ok {
				return false, fmt.Sprintf("%s %s [...]", fieldLabel, op), ec.formatFieldGot(fieldLabel, actual, exists), nil
			}
			if op == "every" {
				for idx, elem := range items {
					passed, expStr, gotStr, err := ec.matchValue(elem, true, fmt.Sprintf("%s[%d]", fieldLabel, idx), arg)
					if err != nil {
						return false, expStr, gotStr, err
					}
					if !passed {
						return false, fmt.Sprintf("%s every: %s", fieldLabel, expStr), gotStr, nil
					}
				}
			} else {
				anyHit := false
				for idx, elem := range items {
					passed, _, _, err := ec.matchValue(elem, true, fmt.Sprintf("%s[%d]", fieldLabel, idx), arg)
					if err != nil {
						return false, "", "", err
					}
					if passed {
						anyHit = true
						break
					}
				}
				if !anyHit {
					return false, fmt.Sprintf("%s some %s", fieldLabel, ec.formatSummary(arg)), ec.formatFieldGot(fieldLabel, actual, exists), nil
				}
			}
			expParts = append(expParts, fmt.Sprintf("%s %s(...)", fieldLabel, op))
			gotParts = append(gotParts, "matched")

		case "jsonpath":
			jpSpec, ok := toStringMap(arg)
			if !ok {
				return false, "jsonpath map", ec.formatSummary(arg), fmt.Errorf("jsonpath requires map of expressions or {path, ...}")
			}
			if expr, hasPath := jpSpec["path"].(string); hasPath {
				rest := make(map[string]any, len(jpSpec)-1)
				for rk, rv := range jpSpec {
					if rk != "path" {
						rest[rk] = rv
					}
				}
				targetVal, found := resolveField(actual, expr)
				if len(rest) == 0 {
					rest["exists"] = true
				}
				passed, expStr, gotStr, err := ec.matchWithOperators(targetVal, found, expr, rest)
				if err != nil || !passed {
					return false, expStr, gotStr, err
				}
				expParts = append(expParts, expStr)
				gotParts = append(gotParts, gotStr)
			} else {
				for expr, subSpec := range jpSpec {
					targetVal, found := resolveField(actual, expr)
					passed, expStr, gotStr, err := ec.matchValue(targetVal, found, expr, subSpec)
					if err != nil || !passed {
						return false, expStr, gotStr, err
					}
					expParts = append(expParts, expStr)
					gotParts = append(gotParts, gotStr)
				}
			}

		case "all_of":
			subs, ok := toMapSlice(arg)
			if !ok {
				return false, "all_of array", ec.formatSummary(arg), fmt.Errorf("all_of requires array")
			}
			for _, sub := range subs {
				passed, expStr, gotStr, err := ec.matchWithOperators(actual, exists, fieldLabel, sub)
				if err != nil || !passed {
					return false, expStr, gotStr, err
				}
			}
			expParts = append(expParts, fieldLabel+" all_of")
			gotParts = append(gotParts, "ok")

		case "any_of":
			subs, ok := toMapSlice(arg)
			if !ok || len(subs) == 0 {
				return false, "any_of array", ec.formatSummary(arg), fmt.Errorf("any_of requires non-empty array")
			}
			anyOK := false
			var lastExp, lastGot string
			for _, sub := range subs {
				passed, expStr, gotStr, err := ec.matchWithOperators(actual, exists, fieldLabel, sub)
				if err != nil {
					return false, expStr, gotStr, err
				}
				lastExp, lastGot = expStr, gotStr
				if passed {
					anyOK = true
					break
				}
			}
			if !anyOK {
				return false, fmt.Sprintf("any_of(%s)", lastExp), lastGot, nil
			}
			expParts = append(expParts, fieldLabel+" any_of")
			gotParts = append(gotParts, "ok")

		case "not":
			sub, ok := toStringMap(arg)
			if !ok {
				return false, "not map", ec.formatSummary(arg), fmt.Errorf("not requires assertion map")
			}
			passed, expStr, gotStr, err := ec.matchWithOperators(actual, exists, fieldLabel, sub)
			if err != nil {
				return false, expStr, gotStr, err
			}
			if passed {
				return false, fmt.Sprintf("not(%s)", expStr), gotStr, nil
			}
			expParts = append(expParts, fmt.Sprintf("not(%s)", expStr))
			gotParts = append(gotParts, "ok")

		default:
			// Treat unknown keys inside map as nested field assertions against an object value.
			subVal, subExists := resolveField(actual, op)
			passed, expStr, gotStr, err := ec.matchValue(subVal, subExists, fieldLabel+"."+op, arg)
			if err != nil || !passed {
				return false, expStr, gotStr, err
			}
			expParts = append(expParts, expStr)
			gotParts = append(gotParts, gotStr)
		}
	}

	return true, strings.Join(expParts, "; "), strings.Join(gotParts, "; "), nil
}

func resolveField(root any, rawPath string) (any, bool) {
	if root == nil {
		return nil, false
	}
	path := strings.TrimPrefix(rawPath, "$.")
	path = strings.TrimPrefix(path, "$")
	if path == "" {
		return root, true
	}

	// Support exact direct map key before dotted path traversal (e.g. headers["content-type"]).
	if m, ok := toStringMap(root); ok {
		if val, exists := m[rawPath]; exists {
			return val, true
		}
		if val, exists := m[path]; exists {
			return val, true
		}
	}

	tokens := tokenizePath(path)
	cur := root
	for _, tok := range tokens {
		if idx, err := strconv.Atoi(tok); err == nil {
			slice, ok := toAnySlice(cur)
			if !ok || idx < 0 || idx >= len(slice) {
				return nil, false
			}
			cur = slice[idx]
			continue
		}
		m, ok := toStringMap(cur)
		if !ok {
			return nil, false
		}
		val, exists := m[tok]
		if !exists {
			return nil, false
		}
		cur = val
	}
	return cur, true
}

func tokenizePath(p string) []string {
	var tokens []string
	var cur strings.Builder
	for i := 0; i < len(p); i++ {
		ch := p[i]
		switch ch {
		case '.':
			if cur.Len() > 0 {
				tokens = append(tokens, cur.String())
				cur.Reset()
			}
		case '[':
			if cur.Len() > 0 {
				tokens = append(tokens, cur.String())
				cur.Reset()
			}
		case ']':
			if cur.Len() > 0 {
				tokens = append(tokens, strings.Trim(cur.String(), `"'`))
				cur.Reset()
			}
		default:
			cur.WriteByte(ch)
		}
	}
	if cur.Len() > 0 {
		tokens = append(tokens, cur.String())
	}
	return tokens
}

func containsValue(actual, needle any, exists bool) bool {
	if !exists || actual == nil {
		return false
	}
	if m, ok := toStringMap(actual); ok {
		_, existsKey := m[fmt.Sprint(needle)]
		return existsKey
	}
	if slice, ok := toAnySlice(actual); ok {
		for _, item := range slice {
			if valuesEqual(item, needle) {
				return true
			}
		}
		return false
	}
	return strings.Contains(fmt.Sprint(actual), fmt.Sprint(needle))
}

func valueLen(actual any, exists bool) int {
	if !exists || actual == nil {
		return 0
	}
	if s, ok := actual.(string); ok {
		return len(s)
	}
	rv := reflect.ValueOf(actual)
	switch rv.Kind() {
	case reflect.Slice, reflect.Array, reflect.Map:
		return rv.Len()
	default:
		return len(fmt.Sprint(actual))
	}
}

func valuesEqual(a, b any) bool {
	if af, aNum := toFloat(a); aNum {
		if bf, bNum := toFloat(b); bNum {
			return af == bf
		}
	}
	return reflect.DeepEqual(normalizeParsedValue(a), normalizeParsedValue(b))
}

func toFloat(v any) (float64, bool) {
	switch x := v.(type) {
	case int:
		return float64(x), true
	case int8:
		return float64(x), true
	case int16:
		return float64(x), true
	case int32:
		return float64(x), true
	case int64:
		return float64(x), true
	case uint:
		return float64(x), true
	case uint32:
		return float64(x), true
	case uint64:
		return float64(x), true
	case float32:
		return float64(x), true
	case float64:
		return x, true
	default:
		return 0, false
	}
}

func extractRange(arg any) (float64, float64, bool) {
	if slice, ok := toAnySlice(arg); ok && len(slice) == 2 {
		minV, ok1 := toFloat(slice[0])
		maxV, ok2 := toFloat(slice[1])
		return minV, maxV, ok1 && ok2
	}
	if m, ok := toStringMap(arg); ok {
		minV, ok1 := toFloat(m["min"])
		maxV, ok2 := toFloat(m["max"])
		return minV, maxV, ok1 && ok2
	}
	return 0, 0, false
}

func toStringMap(v any) (map[string]any, bool) {
	switch m := v.(type) {
	case map[string]any:
		return m, true
	case map[string]string:
		out := make(map[string]any, len(m))
		for k, val := range m {
			out[k] = val
		}
		return out, true
	case map[any]any:
		out := make(map[string]any, len(m))
		for k, val := range m {
			out[fmt.Sprint(k)] = val
		}
		return out, true
	default:
		return nil, false
	}
}

func toMapSlice(v any) ([]map[string]any, bool) {
	slice, ok := toAnySlice(v)
	if !ok {
		return nil, false
	}
	out := make([]map[string]any, 0, len(slice))
	for _, item := range slice {
		m, ok := toStringMap(item)
		if !ok {
			return nil, false
		}
		out = append(out, m)
	}
	return out, true
}

func toAnySlice(v any) ([]any, bool) {
	if v == nil {
		return nil, false
	}
	rv := reflect.ValueOf(v)
	if rv.Kind() != reflect.Slice && rv.Kind() != reflect.Array {
		return nil, false
	}
	out := make([]any, rv.Len())
	for i := 0; i < rv.Len(); i++ {
		out[i] = rv.Index(i).Interface()
	}
	return out, true
}

func scrubAndSummarize(scrubber *Scrubber, s string) string {
	if scrubber != nil {
		s = scrubber.ScrubString(s)
	}
	return truncateSummary(s, 180)
}

func truncateSummary(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	end := maxBytes
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end] + "..."
}
