package agent

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

// Schema is a compiled JSON Schema. It implements the subset the addon's
// result schemas need (type, enum, required, properties,
// additionalProperties, items, minItems, maxItems, minLength, maxLength,
// pattern, minimum, maximum) and refuses to compile anything else, so a
// schema author never believes a constraint is enforced when it is not.
// A dependency such as a full draft 2020-12 validator would buy $ref and
// combinators nobody here uses, at the price of a large module in the
// runner.
type Schema struct{ root *node }

type node struct {
	types     []string
	enum      []any
	required  []string
	props     map[string]*node
	addlAllow bool // additionalProperties: true or absent
	addl      *node
	items     *node
	minItems  *int
	maxItems  *int
	minLen    *int
	maxLen    *int
	pattern   *regexp.Regexp
	min, max  *float64
}

// annotations are accepted and ignored: they describe, they do not constrain.
var annotations = map[string]bool{
	"$schema": true, "$id": true, "title": true, "description": true, "default": true,
	"examples": true, "format": true, "$comment": true,
}

// CompileSchema parses a schema document.
func CompileSchema(raw json.RawMessage) (*Schema, error) {
	var doc any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("agent: schema is not valid JSON: %w", err)
	}
	n, err := compileNode(doc, "$")
	if err != nil {
		return nil, err
	}
	return &Schema{root: n}, nil
}

func compileNode(v any, at string) (*node, error) {
	m, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("agent: schema at %s must be an object", at)
	}
	n := &node{addlAllow: true}
	for k, val := range m {
		var err error
		switch k {
		case "type":
			n.types, err = typeList(val, at)
		case "enum":
			arr, ok := val.([]any)
			if !ok || len(arr) == 0 {
				return nil, fmt.Errorf("agent: schema at %s: enum must be a non-empty array", at)
			}
			n.enum = arr
		case "required":
			arr, ok := val.([]any)
			if !ok {
				return nil, fmt.Errorf("agent: schema at %s: required must be an array", at)
			}
			for _, e := range arr {
				s, ok := e.(string)
				if !ok {
					return nil, fmt.Errorf("agent: schema at %s: required entries must be strings", at)
				}
				n.required = append(n.required, s)
			}
		case "properties":
			props, ok := val.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("agent: schema at %s: properties must be an object", at)
			}
			n.props = make(map[string]*node, len(props))
			for name, pv := range props {
				if n.props[name], err = compileNode(pv, at+"."+name); err != nil {
					return nil, err
				}
			}
		case "additionalProperties":
			switch x := val.(type) {
			case bool:
				n.addlAllow = x
			default:
				n.addl, err = compileNode(val, at+".*")
			}
		case "items":
			n.items, err = compileNode(val, at+"[]")
		case "minItems":
			n.minItems, err = intKeyword(val, k, at)
		case "maxItems":
			n.maxItems, err = intKeyword(val, k, at)
		case "minLength":
			n.minLen, err = intKeyword(val, k, at)
		case "maxLength":
			n.maxLen, err = intKeyword(val, k, at)
		case "pattern":
			s, ok := val.(string)
			if !ok {
				return nil, fmt.Errorf("agent: schema at %s: pattern must be a string", at)
			}
			if n.pattern, err = regexp.Compile(s); err != nil {
				return nil, fmt.Errorf("agent: schema at %s: pattern: %w", at, err)
			}
		case "minimum":
			n.min, err = floatKeyword(val, k, at)
		case "maximum":
			n.max, err = floatKeyword(val, k, at)
		default:
			if !annotations[k] {
				return nil, fmt.Errorf("agent: schema at %s uses unsupported keyword %q", at, k)
			}
		}
		if err != nil {
			return nil, err
		}
	}
	sort.Strings(n.required)
	return n, nil
}

func typeList(v any, at string) ([]string, error) {
	valid := map[string]bool{"object": true, "array": true, "string": true, "integer": true, "number": true, "boolean": true, "null": true}
	var out []string
	switch x := v.(type) {
	case string:
		out = []string{x}
	case []any:
		for _, e := range x {
			s, ok := e.(string)
			if !ok {
				return nil, fmt.Errorf("agent: schema at %s: type entries must be strings", at)
			}
			out = append(out, s)
		}
	default:
		return nil, fmt.Errorf("agent: schema at %s: type must be a string or array", at)
	}
	for _, t := range out {
		if !valid[t] {
			return nil, fmt.Errorf("agent: schema at %s: unknown type %q", at, t)
		}
	}
	return out, nil
}

func intKeyword(v any, key, at string) (*int, error) {
	num, ok := v.(json.Number)
	if ok {
		if i, err := num.Int64(); err == nil && i >= 0 {
			n := int(i)
			return &n, nil
		}
	}
	return nil, fmt.Errorf("agent: schema at %s: %s must be a non-negative integer", at, key)
}

func floatKeyword(v any, key, at string) (*float64, error) {
	if num, ok := v.(json.Number); ok {
		if f, err := num.Float64(); err == nil {
			return &f, nil
		}
	}
	return nil, fmt.Errorf("agent: schema at %s: %s must be a number", at, key)
}

// ValidationError lists every violation found, so the model can fix them in
// one retry instead of discovering them one at a time.
type ValidationError struct{ Problems []string }

func (e *ValidationError) Error() string { return strings.Join(e.Problems, "; ") }

const maxProblems = 12

// Validate checks a JSON document. A non-nil error is a *ValidationError, or
// a plain error when doc is not JSON at all.
func (s *Schema) Validate(doc []byte) error {
	var v any
	dec := json.NewDecoder(bytes.NewReader(doc))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		return fmt.Errorf("not valid JSON: %w", err)
	}
	if dec.More() {
		return fmt.Errorf("not valid JSON: trailing data after the first value")
	}
	var probs []string
	validate(s.root, v, "$", &probs)
	if len(probs) == 0 {
		return nil
	}
	if len(probs) > maxProblems {
		probs = append(probs[:maxProblems], fmt.Sprintf("and %d more", len(probs)-maxProblems))
	}
	return &ValidationError{Problems: probs}
}

func typeName(v any) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case bool:
		return "boolean"
	case string:
		return "string"
	case json.Number:
		if isInteger(x) {
			return "integer"
		}
		return "number"
	case []any:
		return "array"
	case map[string]any:
		return "object"
	default:
		return fmt.Sprintf("%T", v)
	}
}

func isInteger(n json.Number) bool {
	if _, err := n.Int64(); err == nil {
		return true
	}
	f, err := n.Float64()
	return err == nil && !math.IsInf(f, 0) && f == math.Trunc(f)
}

func typeMatches(allowed []string, v any) bool {
	got := typeName(v)
	for _, t := range allowed {
		if t == got || (t == "number" && got == "integer") {
			return true
		}
	}
	return false
}

func validate(n *node, v any, at string, probs *[]string) {
	add := func(format string, a ...any) {
		if len(*probs) <= maxProblems+100 {
			*probs = append(*probs, at+": "+fmt.Sprintf(format, a...))
		}
	}
	if len(n.types) > 0 && !typeMatches(n.types, v) {
		add("expected %s, got %s", strings.Join(n.types, " or "), typeName(v))
		return
	}
	if len(n.enum) > 0 && !inEnum(n.enum, v) {
		add("must be one of %s", enumText(n.enum))
	}
	switch x := v.(type) {
	case string:
		count := utf8.RuneCountInString(x)
		if n.minLen != nil && count < *n.minLen {
			add("must have at least %d characters, has %d", *n.minLen, count)
		}
		if n.maxLen != nil && count > *n.maxLen {
			add("must have at most %d characters, has %d", *n.maxLen, count)
		}
		if n.pattern != nil && !n.pattern.MatchString(x) {
			add("does not match pattern %s", n.pattern)
		}
	case json.Number:
		f, _ := x.Float64()
		if n.min != nil && f < *n.min {
			add("must be at least %v", *n.min)
		}
		if n.max != nil && f > *n.max {
			add("must be at most %v", *n.max)
		}
	case []any:
		if n.minItems != nil && len(x) < *n.minItems {
			add("must have at least %d items, has %d", *n.minItems, len(x))
		}
		if n.maxItems != nil && len(x) > *n.maxItems {
			add("must have at most %d items, has %d", *n.maxItems, len(x))
		}
		if n.items != nil {
			for i, e := range x {
				validate(n.items, e, fmt.Sprintf("%s[%d]", at, i), probs)
			}
		}
	case map[string]any:
		for _, r := range n.required {
			if _, ok := x[r]; !ok {
				add("missing required property %q", r)
			}
		}
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			switch {
			case n.props[k] != nil:
				validate(n.props[k], x[k], at+"."+k, probs)
			case n.addl != nil:
				validate(n.addl, x[k], at+"."+k, probs)
			case !n.addlAllow:
				add("unexpected property %q", k)
			}
		}
	}
}

func inEnum(enum []any, v any) bool {
	for _, e := range enum {
		if reflect.DeepEqual(e, v) {
			return true
		}
	}
	return false
}

func enumText(enum []any) string {
	parts := make([]string, len(enum))
	for i, e := range enum {
		b, _ := json.Marshal(e)
		parts[i] = string(b)
	}
	return strings.Join(parts, ", ")
}
