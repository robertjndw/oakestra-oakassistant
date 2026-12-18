package steps

import (
	"encoding/json"
	"math"
	"slices"
	"strings"
)

// The readers below take a step's resolved inputs as the engine hands them
// over: a definition's numbers may arrive as int, int64, float64 or
// json.Number and its lists as []any or []string, depending on whether
// they came from YAML, JSON or an earlier step's output.

// StringInput is the string input name, "" when it is missing or not a
// string.
func StringInput(in map[string]any, name string) string {
	s, _ := in[name].(string)
	return s
}

// BoolInput is the boolean input name, def when it is missing or not a
// boolean.
func BoolInput(in map[string]any, name string, def bool) bool {
	if b, ok := in[name].(bool); ok {
		return b
	}
	return def
}

// Int reads a number as an int, cutting off a fraction.
func Int(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int64:
		return int(n), true
	case float64:
		return int(n), true
	case json.Number:
		i, err := n.Int64()
		return int(i), err == nil
	}
	return 0, false
}

// IntInput is the integer input name as Int reads it, def when it is
// missing or not a number.
func IntInput(in map[string]any, name string, def int) int {
	if n, ok := Int(in[name]); ok {
		return n
	}
	return def
}

// WholeIntInput is IntInput that takes a number with a fraction as missing
// rather than cutting it off.
func WholeIntInput(in map[string]any, name string, def int) int {
	if f, ok := in[name].(float64); ok && f != math.Trunc(f) {
		return def
	}
	return IntInput(in, name, def)
}

// Float reads a number as a float64.
func Float(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	}
	return 0, false
}

// Strings is the strings of a list input, as they are; nil when it holds
// none.
func Strings(v any) []string {
	var out []string
	switch t := v.(type) {
	case []any:
		for _, e := range t {
			if s, ok := e.(string); ok {
				out = append(out, s)
			}
		}
	case []string:
		out = slices.Clone(t)
	}
	return out
}

// NonBlankStrings is Strings without the entries that hold only white
// space; the others keep their spacing.
func NonBlankStrings(v any) []string {
	var out []string
	for _, s := range Strings(v) {
		if strings.TrimSpace(s) != "" {
			out = append(out, s)
		}
	}
	return out
}

// DistinctStrings is Strings trimmed, without blanks and without repeats
// that differ only in case (the first spelling wins), for names a forge
// compares case-insensitively such as labels and logins.
func DistinctStrings(v any) []string {
	var out []string
	for _, s := range Strings(v) {
		s = strings.TrimSpace(s)
		if s == "" || slices.ContainsFunc(out, func(o string) bool { return strings.EqualFold(o, s) }) {
			continue
		}
		out = append(out, s)
	}
	return out
}

// AnyList is a list of strings as template data holds a list, never nil.
func AnyList(in []string) []any {
	out := make([]any, 0, len(in))
	for _, s := range in {
		out = append(out, s)
	}
	return out
}
