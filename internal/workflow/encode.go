package workflow

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"

	"go.yaml.in/yaml/v3"
)

// EncodeYAML renders d as YAML with the keys in the canonical JSON's
// order, so an export reads like the definition was written and decodes
// back to the same canonical JSON.
func (d *Definition) EncodeYAML() ([]byte, error) {
	j, err := d.Encode()
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(j))
	dec.UseNumber()
	n, err := yamlNode(dec)
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	enc := yaml.NewEncoder(&b)
	enc.SetIndent(2)
	if err := enc.Encode(n); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// yamlNode turns the next JSON value into a YAML node, keeping key order,
// which a map would lose.
func yamlNode(dec *json.Decoder) (*yaml.Node, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch t := tok.(type) {
	case json.Delim:
		switch t {
		case '{':
			n := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			for dec.More() {
				k, err := dec.Token()
				if err != nil {
					return nil, err
				}
				v, err := yamlNode(dec)
				if err != nil {
					return nil, err
				}
				key, _ := k.(string) // object keys are always strings
				n.Content = append(n.Content, strNode(key), v)
			}
			_, err := dec.Token()
			return n, err
		case '[':
			n := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
			for dec.More() {
				v, err := yamlNode(dec)
				if err != nil {
					return nil, err
				}
				n.Content = append(n.Content, v)
			}
			// Short lists of plain values read better on one line.
			if len(n.Content) > 0 && len(n.Content) <= 6 && allShortScalars(n.Content) {
				n.Style = yaml.FlowStyle
			}
			_, err := dec.Token()
			return n, err
		}
		return nil, errors.New("unexpected JSON delimiter")
	case string:
		return strNode(t), nil
	case json.Number:
		tag := "!!int"
		if strings.ContainsAny(string(t), ".eE") {
			tag = "!!float"
		}
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: tag, Value: string(t)}, nil
	case bool:
		v := "false"
		if t {
			v = "true"
		}
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: v}, nil
	case nil:
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!null", Value: "null"}, nil
	}
	return nil, errors.New("unexpected JSON token")
}

// strNode is a string scalar. The encoder quotes it when it would read as
// another type; multi-line text becomes a literal block. Text that starts
// with a tab is quoted, because the library's literal block for it cannot be
// read back.
func strNode(s string) *yaml.Node {
	n := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: s}
	switch {
	case strings.Contains(s, "\n") && strings.HasPrefix(s, "\t"):
		n.Style = yaml.DoubleQuotedStyle
	case strings.Contains(s, "\n") && !strings.ContainsAny(s, "\r\t") && strings.TrimRight(s, " \n") == strings.TrimRight(s, "\n"):
		n.Style = yaml.LiteralStyle
	}
	return n
}

func allShortScalars(ns []*yaml.Node) bool {
	total := 0
	for _, n := range ns {
		if n.Kind != yaml.ScalarNode || strings.Contains(n.Value, "\n") {
			return false
		}
		total += len(n.Value)
	}
	return total <= 60
}
