package workflow

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"
)

// Limits on a document before it is decoded. They keep a hostile upload
// from costing more than a normal one: a definition is a few kilobytes.
const (
	MaxDocumentBytes = 256 << 10
	maxTreeDepth     = 32
	maxTreeNodes     = 20000
)

// The generic tree both formats decode into before the strict decode:
// map[string]any, []any, string, int64, float64, bool and nil. Whole
// numbers are always int64, so a number has one form whatever its source.

// treeFromJSON reads exactly one JSON value, refusing duplicate keys,
// excess depth or size and anything after the value.
func treeFromJSON(data []byte) (any, error) {
	if len(data) > MaxDocumentBytes {
		return nil, fmt.Errorf("the document is larger than %d KiB", MaxDocumentBytes>>10)
	}
	if !utf8.Valid(data) {
		return nil, errors.New("the document is not valid UTF-8")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	b := &treeBudget{}
	v, err := b.jsonValue(dec, 0, false)
	if err != nil {
		return nil, err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("the document has more after its JSON value")
	}
	return v, nil
}

type treeBudget struct{ nodes int }

func (b *treeBudget) spend(depth int) error {
	b.nodes++
	if b.nodes > maxTreeNodes {
		return fmt.Errorf("the document has more than %d values", maxTreeNodes)
	}
	if depth > maxTreeDepth {
		return fmt.Errorf("the document nests deeper than %d levels", maxTreeDepth)
	}
	return nil
}

// keepOrder reports whether the value under key of a mapping at depth
// keeps the order of its keys: only the settings block does, since a form
// shows settings in the order they were written.
func keepOrder(depth int, key string) bool { return depth == 0 && key == "settings" }

func (b *treeBudget) jsonValue(dec *json.Decoder, depth int, ordered bool) (any, error) {
	if err := b.spend(depth); err != nil {
		return nil, err
	}
	tok, err := dec.Token()
	if err != nil {
		return nil, jsonSyntax(err)
	}
	switch t := tok.(type) {
	case json.Delim:
		switch t {
		case '{':
			m := map[string]any{}
			var keys []string
			for dec.More() {
				kt, err := dec.Token()
				if err != nil {
					return nil, jsonSyntax(err)
				}
				k, _ := kt.(string) // object keys are always strings
				if _, dup := m[k]; dup {
					return nil, fmt.Errorf("the key %q appears twice in one object", k)
				}
				v, err := b.jsonValue(dec, depth+1, keepOrder(depth, k))
				if err != nil {
					return nil, err
				}
				m[k] = v
				keys = append(keys, k)
			}
			_, err := dec.Token()
			if ordered {
				return orderedMap{keys: keys, m: m}, jsonSyntax(err)
			}
			return m, jsonSyntax(err)
		case '[':
			l := []any{}
			for dec.More() {
				v, err := b.jsonValue(dec, depth+1, false)
				if err != nil {
					return nil, err
				}
				l = append(l, v)
			}
			_, err := dec.Token()
			return l, jsonSyntax(err)
		}
		return nil, errors.New("the document is not valid JSON")
	case json.Number:
		return number(string(t))
	default:
		return t, nil // string, bool or nil
	}
}

func jsonSyntax(err error) error {
	if err == nil {
		return nil
	}
	if syn, ok := errors.AsType[*json.SyntaxError](err); ok {
		return fmt.Errorf("the document is not valid JSON (at byte %d)", syn.Offset)
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return errors.New("the document ends in the middle of a JSON value")
	}
	return errors.New("the document is not valid JSON")
}

// number turns a JSON or YAML number into int64 when it is whole and fits,
// float64 otherwise.
func number(s string) (any, error) {
	if i, err := strconv.ParseInt(s, 10, 64); err == nil {
		if i < -(1<<53) || i > 1<<53 {
			return nil, errors.New("whole numbers must lie between -2^53 and 2^53")
		}
		return i, nil
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsInf(f, 0) || math.IsNaN(f) {
		return nil, fmt.Errorf("%s is not a number this format can hold", clip(s, 40))
	}
	return normalizeFloat(f)
}

func normalizeFloat(f float64) (any, error) {
	if math.IsInf(f, 0) || math.IsNaN(f) {
		return nil, errors.New("numbers must be finite")
	}
	if f == math.Trunc(f) {
		if f < -(1<<53) || f > 1<<53 {
			return nil, errors.New("whole numbers must lie between -2^53 and 2^53")
		}
		return int64(f), nil
	}
	return f, nil
}

// treeFromYAML reads exactly one YAML document into the generic tree. It
// refuses aliases (the classic way to make a small document huge), tags
// other than the core ones, merge keys, duplicate keys and keys that are
// not text.
func treeFromYAML(data []byte) (any, error) {
	if len(data) > MaxDocumentBytes {
		return nil, fmt.Errorf("the document is larger than %d KiB", MaxDocumentBytes>>10)
	}
	if !utf8.Valid(data) {
		return nil, errors.New("the document is not valid UTF-8")
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	var doc yaml.Node
	if err := dec.Decode(&doc); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, errors.New("the document is empty")
		}
		return nil, fmt.Errorf("the document is not valid YAML: %s", clip(err.Error(), 200))
	}
	var extra yaml.Node
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return nil, errors.New("the document holds more than one YAML document; keep one")
	}
	b := &treeBudget{}
	return b.yamlValue(&doc, 0, false)
}

func (b *treeBudget) yamlValue(n *yaml.Node, depth int, ordered bool) (any, error) {
	if err := b.spend(depth); err != nil {
		return nil, err
	}
	at := fmt.Sprintf(" (line %d)", n.Line)
	switch n.Kind {
	case yaml.DocumentNode:
		if len(n.Content) != 1 {
			return nil, errors.New("the document is empty")
		}
		return b.yamlValue(n.Content[0], depth, false)
	case yaml.AliasNode:
		return nil, errors.New("anchors and aliases (*name) are not supported" + at)
	case yaml.MappingNode:
		if n.Tag != "!!map" {
			return nil, fmt.Errorf("the tag %s is not supported%s", n.Tag, at)
		}
		m := map[string]any{}
		var keys []string
		for i := 0; i+1 < len(n.Content); i += 2 {
			kn, vn := n.Content[i], n.Content[i+1]
			if kn.Kind == yaml.AliasNode {
				return nil, errors.New("anchors and aliases (*name) are not supported" + fmt.Sprintf(" (line %d)", kn.Line))
			}
			if kn.Kind != yaml.ScalarNode || kn.Tag != "!!str" {
				if kn.Tag == "!!merge" {
					return nil, fmt.Errorf("merge keys (<<) are not supported (line %d)", kn.Line)
				}
				return nil, fmt.Errorf("keys must be text (line %d)", kn.Line)
			}
			if _, dup := m[kn.Value]; dup {
				return nil, fmt.Errorf("the key %q appears twice in one mapping (line %d)", kn.Value, kn.Line)
			}
			v, err := b.yamlValue(vn, depth+1, keepOrder(depth, kn.Value))
			if err != nil {
				return nil, err
			}
			m[kn.Value] = v
			keys = append(keys, kn.Value)
		}
		if ordered {
			return orderedMap{keys: keys, m: m}, nil
		}
		return m, nil
	case yaml.SequenceNode:
		if n.Tag != "!!seq" {
			return nil, fmt.Errorf("the tag %s is not supported%s", n.Tag, at)
		}
		l := make([]any, 0, len(n.Content))
		for _, c := range n.Content {
			v, err := b.yamlValue(c, depth+1, false)
			if err != nil {
				return nil, err
			}
			l = append(l, v)
		}
		return l, nil
	case yaml.ScalarNode:
		switch n.Tag {
		case "!!str":
			return n.Value, nil
		case "!!null":
			return nil, nil
		case "!!bool":
			var v bool
			if err := n.Decode(&v); err != nil {
				return nil, fmt.Errorf("%q is not a boolean%s", clip(n.Value, 40), at)
			}
			return v, nil
		case "!!int", "!!float":
			var f float64
			if err := n.Decode(&f); err != nil {
				return nil, fmt.Errorf("%q is not a number this format can hold%s", clip(n.Value, 40), at)
			}
			v, err := normalizeFloat(f)
			if err != nil {
				return nil, fmt.Errorf("%q: %s%s", clip(n.Value, 40), err.Error(), at)
			}
			return v, nil
		}
		return nil, fmt.Errorf("the tag %s is not supported%s", n.Tag, at)
	}
	return nil, errors.New("the document holds a YAML node this format does not support" + at)
}

func clip(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n]) + "..."
}
