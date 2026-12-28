package workflow

import (
	"errors"
	"fmt"
	"maps"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Templates are path lookups only: "{{ steps.plan.summary }}". There are
// no expressions, filters or functions, so a template can only ever copy a
// value the run already holds.

// maxTemplatesPerString bounds the templates in one string.
const maxTemplatesPerString = 50

// pathRe is loose about names because a webhook's sender or an API chooses
// the keys (commonLabels, alert-name, 0 for a list's first element).
// Validation refuses unknown names everywhere else.
var (
	pathRe  = regexp.MustCompile(`^[A-Za-z0-9_-]+(\.[A-Za-z0-9_-]+)*$`)
	indexRe = regexp.MustCompile(`^\d+$`)
)

// part is a piece of a parsed string: literal text, or a path when path is
// set.
type part struct {
	text string
	path string
}

// parseTemplate splits s into literal text and template paths. A "{{"
// that does not open a valid template is an error, so a typo never ends
// up as literal text in a comment.
func parseTemplate(s string) ([]part, error) {
	var parts []part
	n := 0
	for {
		i := strings.Index(s, "{{")
		if i < 0 {
			if s != "" {
				parts = append(parts, part{text: s})
			}
			return parts, nil
		}
		j := strings.Index(s[i+2:], "}}")
		if j < 0 {
			return nil, errors.New(`"{{" is not closed by "}}"`)
		}
		p := strings.TrimSpace(s[i+2 : i+2+j])
		if !pathRe.MatchString(p) {
			return nil, fmt.Errorf("{{ %s }} is not a template: write a dotted path such as {{ steps.plan.summary }}", clip(p, 60))
		}
		n++
		if n > maxTemplatesPerString {
			return nil, fmt.Errorf("a value may hold at most %d templates", maxTemplatesPerString)
		}
		if i > 0 {
			parts = append(parts, part{text: s[:i]})
		}
		parts = append(parts, part{path: p})
		s = s[i+2+j+2:]
	}
}

// exactPath returns the path when s is one template and nothing else but
// surrounding spaces.
func exactPath(parts []part) (string, bool) {
	var path string
	for _, p := range parts {
		switch {
		case p.path != "" && path == "":
			path = p.path
		case p.path != "":
			return "", false
		case strings.TrimSpace(p.text) != "":
			return "", false
		}
	}
	return path, path != ""
}

// MissingError says a template's value is not there. Step is set when the
// path reads a step: Skipped tells that the step was skipped (so by the
// format's rule whatever needs the value is skipped too), otherwise the
// step has not run or did not produce the field.
type MissingError struct {
	Path    string
	Step    string
	Skipped bool
}

func (e *MissingError) Error() string {
	if e.Skipped {
		return fmt.Sprintf("%s is missing because the step %s was skipped", e.Path, e.Step)
	}
	return fmt.Sprintf("%s has no value", e.Path)
}

// IsMissing reports whether err is a *MissingError.
func IsMissing(err error) bool {
	var m *MissingError
	return errors.As(err, &m)
}

// Lookup reads path from data, a plain tree of maps with string keys,
// slices and scalars. A step's record (steps.<id>) whose "state" is
// "skipped" makes every path into it missing with Skipped set. A decimal
// segment indexes a list. A path that leads nowhere below a field of an
// event or a step is missing, since data from outside can have any shape;
// anywhere else it is an error, since validation rules it out.
func Lookup(data map[string]any, path string) (any, error) {
	segs := strings.Split(path, ".")
	var cur any = data
	step := ""
	for i, s := range segs {
		if l, ok := cur.([]any); ok && indexRe.MatchString(s) {
			n, err := strconv.Atoi(s)
			if err != nil || n >= len(l) {
				return nil, &MissingError{Path: path, Step: step}
			}
			cur = l[n]
			continue
		}
		m, ok := asMap(cur)
		if !ok {
			if i > openDepth(segs) {
				return nil, &MissingError{Path: path, Step: step}
			}
			return nil, fmt.Errorf("%s cannot be looked into at %s", path, strings.Join(segs[:i], "."))
		}
		isStep := (i == 1 && segs[0] == "steps") || (i == 2 && segs[0] == "loop" && segs[1] == "previous")
		if isStep {
			step = s
		}
		v, ok := m[s]
		if !ok {
			return nil, &MissingError{Path: path, Step: step}
		}
		if isStep {
			if rec, ok := asMap(v); ok && rec["state"] == "skipped" && i < len(segs)-1 && segs[i+1] != "state" {
				return nil, &MissingError{Path: path, Step: step, Skipped: true}
			}
		}
		cur = v
	}
	return cur, nil
}

// openDepth is the index of the segment below which segs may lead into data
// from outside: the field of an event or of a step's record. It is the last
// index when there is none.
func openDepth(segs []string) int {
	switch {
	case segs[0] == "event":
		return 1
	case segs[0] == "steps":
		return 2
	case segs[0] == "loop" && len(segs) > 1 && segs[1] == "previous":
		return 3
	}
	return len(segs) - 1
}

func asMap(v any) (map[string]any, bool) {
	m, ok := v.(map[string]any)
	return m, ok
}

// Render evaluates the templates in v, a with value or any part of one. A
// string that is exactly one template becomes the value itself, whatever
// its type; templates inside text become text. Lists and maps are rendered
// element by element. The first missing value is returned as a
// *MissingError.
func Render(v any, data map[string]any) (any, error) {
	switch t := v.(type) {
	case string:
		parts, err := parseTemplate(t)
		if err != nil {
			return nil, err
		}
		if p, ok := exactPath(parts); ok {
			return Lookup(data, p)
		}
		var b strings.Builder
		for _, p := range parts {
			if p.path == "" {
				b.WriteString(p.text)
				continue
			}
			val, err := Lookup(data, p.path)
			if err != nil {
				return nil, err
			}
			s, err := text(val)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", p.path, err)
			}
			b.WriteString(s)
		}
		return b.String(), nil
	case []any:
		out := make([]any, len(t))
		for i, e := range t {
			r, err := Render(e, data)
			if err != nil {
				return nil, err
			}
			out[i] = r
		}
		return out, nil
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, e := range t {
			r, err := Render(e, data)
			if err != nil {
				return nil, err
			}
			out[k] = r
		}
		return out, nil
	}
	return v, nil
}

// Part is one piece of a fenced input: text the definition's author wrote
// (Kind "text"), or a value a template brought in (Kind "value"), with its
// path and the value unchanged, whatever its type. Values come from the
// forge and from models, so a prompt must fence them as untrusted
// (agent.Fence in the runner kit); only text parts may be read as
// instructions.
type Part struct {
	Kind  string `json:"kind"`
	Text  string `json:"text,omitempty"`
	Path  string `json:"path,omitempty"`
	Value any    `json:"value"`
}

// Part kinds.
const (
	PartText  = "text"
	PartValue = "value"
)

// MarshalJSON implements json.Marshaler: a text part carries only its
// text, a value part its path and value, null included.
func (p Part) MarshalJSON() ([]byte, error) {
	if p.Kind == PartText {
		return marshalCanonical(struct {
			Kind string `json:"kind"`
			Text string `json:"text"`
		}{p.Kind, p.Text})
	}
	return marshalCanonical(struct {
		Kind  string `json:"kind"`
		Path  string `json:"path"`
		Value any    `json:"value"`
	}{p.Kind, p.Path, p.Value})
}

// RenderParts renders a fenced input's value into parts, keeping every
// templated value apart from the author's text so it can never read as
// part of the instructions. Only the definition's own text is parsed for
// templates: a value that holds "{{" or looks like a part stays one value.
// A value that is not text becomes one value part; validation only lets
// fenced inputs be text, so that only happens to data built elsewhere.
func RenderParts(v any, data map[string]any) ([]Part, error) {
	s, ok := v.(string)
	if !ok {
		return []Part{{Kind: PartValue, Value: v}}, nil
	}
	parts, err := parseTemplate(s)
	if err != nil {
		return nil, err
	}
	if p, ok := exactPath(parts); ok {
		parts = []part{{path: p}}
	}
	out := []Part{}
	for _, p := range parts {
		if p.path == "" {
			out = append(out, Part{Kind: PartText, Text: p.text})
			continue
		}
		val, err := Lookup(data, p.path)
		if err != nil {
			return nil, err
		}
		out = append(out, Part{Kind: PartValue, Path: p.path, Value: val})
	}
	return out, nil
}

func text(v any) (string, error) {
	switch t := v.(type) {
	case nil:
		return "", nil
	case string:
		return t, nil
	case bool:
		return strconv.FormatBool(t), nil
	case int:
		return strconv.Itoa(t), nil
	case int64:
		return strconv.FormatInt(t, 10), nil
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64), nil
	}
	if f, ok := toFloat(v); ok {
		return strconv.FormatFloat(f, 'f', -1, 64), nil
	}
	return "", errors.New("a list or object cannot be placed inside text")
}

// ResolveInputs renders a step's with values for step type st: defaults
// fill what is left out, and an optional input whose value is missing
// falls back to its default or stays unset. A missing value of a required
// input returns its *MissingError, which by the format's rule skips the
// step. Verbatim inputs are copied as written. Fenced inputs become a
// []Part (RenderParts), so whoever builds the prompt can fence every value
// a template brought in; a fenced input's default stays as it is.
func ResolveInputs(st StepType, with, data map[string]any) (map[string]any, error) {
	out := map[string]any{}
	for _, in := range st.Inputs {
		v, ok := with[in.Name]
		if !ok {
			if in.Default != nil {
				out[in.Name] = in.Default
			}
			continue
		}
		if in.Verbatim {
			out[in.Name] = v
			continue
		}
		var r any
		var err error
		if in.Fenced {
			r, err = RenderParts(v, data)
		} else {
			r, err = Render(v, data)
		}
		var miss *MissingError
		switch {
		case errors.As(err, &miss) && !in.Required:
			if in.Default != nil {
				out[in.Name] = in.Default
			}
			continue
		case err != nil:
			return nil, err
		}
		if !in.Fenced {
			if r, err = fit(in, r); err != nil {
				return nil, err
			}
		}
		out[in.Name] = r
	}
	return out, nil
}

// MismatchError says a value a template brought in does not have the shape
// its input needs, which only data from outside (a webhook's body) can
// cause: validation judges every other value by its type. Its message is a
// sentence for people.
type MismatchError struct {
	Input string
	Want  string
}

func (e *MismatchError) Error() string {
	return fmt.Sprintf("The input %s needs %s, and the value it was given at run time is not.", e.Input, typeWord(e.Want))
}

// fit checks a resolved value against a scalar input's type: text takes a
// number or a boolean as its text, but never a list or an object; a number
// or a boolean must be one.
func fit(in Input, v any) (any, error) {
	switch in.Type {
	case TypeString:
		switch t := v.(type) {
		case map[string]any, []any:
			return nil, &MismatchError{Input: in.Name, Want: in.Type}
		case bool, int, int64, float64:
			s, _ := text(t)
			return s, nil
		}
	case TypeNumber, TypeInteger:
		if f, ok := toFloat(v); !ok || (in.Type == TypeInteger && f != float64(int64(f))) {
			return nil, &MismatchError{Input: in.Name, Want: in.Type}
		}
	case TypeBoolean:
		if _, ok := v.(bool); !ok {
			return nil, &MismatchError{Input: in.Name, Want: in.Type}
		}
	}
	return v, nil
}

// AskFunc answers a condition's question: whether the probability of yes
// reaches threshold. The engine supplies it and stores the answer, so a
// retry never asks again.
type AskFunc func(question string, threshold float64) (bool, error)

// Evaluate decides c against data. Field checks are free and always run
// first; ask is only called when they cannot settle the result, and then
// in order, stopping as soon as the result is known. A nil ask with a
// question left to answer is an error. A nil c holds.
func Evaluate(c *Condition, data map[string]any, ask AskFunc) (bool, error) {
	if c == nil {
		return true, nil
	}
	e := &evaluator{data: data, ask: ask}
	r, err := e.free(c)
	if err != nil || r != unknown {
		return r == yes, err
	}
	return e.full(c)
}

type tri int

const (
	unknown tri = iota
	yes
	no
)

func triOf(b bool) tri {
	if b {
		return yes
	}
	return no
}

type evaluator struct {
	data map[string]any
	ask  AskFunc
}

// free evaluates without asking; unknown when only an Ask could decide.
func (e *evaluator) free(c *Condition) (tri, error) {
	switch {
	case c.Ask != "":
		return unknown, nil
	case c.Not != nil:
		r, err := e.free(c.Not)
		switch r {
		case yes:
			return no, err
		case no:
			return yes, err
		case unknown:
		}
		return unknown, err
	case c.All != nil:
		out := yes
		for i := range c.All {
			r, err := e.free(&c.All[i])
			if err != nil {
				return unknown, err
			}
			if r == no {
				return no, nil
			}
			if r == unknown {
				out = unknown
			}
		}
		return out, nil
	case c.Any != nil:
		out := no
		for i := range c.Any {
			r, err := e.free(&c.Any[i])
			if err != nil {
				return unknown, err
			}
			if r == yes {
				return yes, nil
			}
			if r == unknown {
				out = unknown
			}
		}
		return out, nil
	}
	b, err := e.check(c)
	return triOf(b), err
}

// full evaluates a condition free could not settle. Children that free
// settles are taken as they are; the others are asked in order, stopping
// as soon as the result is known.
func (e *evaluator) full(c *Condition) (bool, error) {
	switch {
	case c.Ask != "":
		if e.ask == nil {
			return false, errors.New("the condition asks a question but no model can answer it")
		}
		return e.ask(c.Ask, c.Threshold)
	case c.Not != nil:
		r, err := e.full(c.Not)
		return !r, err
	case c.All != nil, c.Any != nil:
		list, stop := c.All, false
		if c.Any != nil {
			list, stop = c.Any, true
		}
		for i := range list {
			r, err := e.free(&list[i])
			if err != nil {
				return false, err
			}
			if r == unknown {
				b, err := e.full(&list[i])
				if err != nil {
					return false, err
				}
				r = triOf(b)
			}
			if (r == yes) == stop {
				return stop, nil
			}
		}
		return !stop, nil
	}
	return e.check(c)
}

func emptyList(v any) bool {
	switch t := v.(type) {
	case []any:
		return len(t) == 0
	case []string:
		return len(t) == 0
	}
	return false
}

// check runs a field check. A missing value only satisfies exists: false,
// and an empty list counts as missing there: labels and assignees are always
// a list, so exists would otherwise be true for every issue;
// every other operator is false on it. Text compares without regard to
// case, as labels and logins do on the forges.
func (e *evaluator) check(c *Condition) (bool, error) {
	v, err := Lookup(e.data, c.Field)
	missing := IsMissing(err)
	if err != nil && !missing {
		return false, err
	}
	switch {
	case c.Exists != nil:
		return *c.Exists == (!missing && !emptyList(v)), nil
	case missing:
		return false, nil
	case c.Is != nil:
		return equal(v, c.Is.V), nil
	case c.In != nil:
		for _, w := range c.In {
			if equal(v, w) {
				return true, nil
			}
		}
		return false, nil
	case c.Contains != nil:
		switch t := v.(type) {
		case string:
			s, ok := c.Contains.V.(string)
			return ok && strings.Contains(strings.ToLower(t), strings.ToLower(s)), nil
		case []any:
			for _, x := range t {
				if equal(x, c.Contains.V) {
					return true, nil
				}
			}
			return false, nil
		case []string:
			for _, x := range t {
				if equal(x, c.Contains.V) {
					return true, nil
				}
			}
			return false, nil
		}
		return false, nil
	}
	f, ok := toFloat(v)
	if !ok {
		return false, nil
	}
	switch {
	case c.Gt != nil:
		return f > *c.Gt, nil
	case c.Gte != nil:
		return f >= *c.Gte, nil
	case c.Lt != nil:
		return f < *c.Lt, nil
	case c.Lte != nil:
		return f <= *c.Lte, nil
	}
	return false, fmt.Errorf("the check of %s has no operator", c.Field)
}

func equal(a, b any) bool {
	if as, ok := a.(string); ok {
		bs, ok := b.(string)
		return ok && strings.EqualFold(as, bs)
	}
	if af, ok := toFloat(a); ok {
		bf, ok := toFloat(b)
		return ok && af == bf
	}
	switch a.(type) {
	case bool, nil:
		return a == b
	}
	return false
}

func toFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case int:
		return float64(n), true
	case int32:
		return float64(n), true
	case int64:
		return float64(n), true
	case uint:
		return float64(n), true
	case uint32:
		return float64(n), true
	case uint64:
		return float64(n), true
	case float32:
		return float64(n), true
	case float64:
		return n, !math.IsNaN(n)
	case interface{ Float64() (float64, error) }: // json.Number
		f, err := n.Float64()
		return f, err == nil
	}
	return 0, false
}

// ExactReference returns the path when v is a string that is one template
// and nothing else: the case in which a step receives the referenced value
// itself, so its origin is known. A string with text around the template,
// or with several, is not.
func ExactReference(v any) (string, bool) {
	s, ok := v.(string)
	if !ok {
		return "", false
	}
	parts, err := parseTemplate(s)
	if err != nil {
		return "", false
	}
	return exactPath(parts)
}

// References returns every path the templates in v read, in order, once
// each. v is a with value or any part of one.
func References(v any) []string {
	var out []string
	var walk func(any)
	walk = func(v any) {
		switch t := v.(type) {
		case string:
			parts, err := parseTemplate(t)
			if err != nil {
				return
			}
			for _, p := range parts {
				if p.path != "" && !slices.Contains(out, p.path) {
					out = append(out, p.path)
				}
			}
		case []any:
			for _, e := range t {
				walk(e)
			}
		case map[string]any:
			for _, k := range slices.Sorted(maps.Keys(t)) {
				walk(t[k])
			}
		}
	}
	walk(v)
	return out
}

// HasTemplate reports whether s holds a template; text without one is the
// definition author's own words.
func HasTemplate(s string) bool {
	parts, err := parseTemplate(s)
	if err != nil {
		return true
	}
	return slices.ContainsFunc(parts, func(p part) bool { return p.path != "" })
}
