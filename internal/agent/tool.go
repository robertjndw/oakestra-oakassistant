package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// Tool is one function the model may call.
type Tool interface {
	Name() string
	Description() string
	// Schema is the JSON Schema (type object) of the arguments, sent to the
	// model as the function's parameters.
	Schema() json.RawMessage
	// Call runs the tool. A returned error is shown to the model as the tool
	// result, it does not end the run. Return an *ArgError for bad arguments
	// so the loop can count them.
	Call(ctx context.Context, args json.RawMessage) (string, error)
}

// ArgError reports arguments the tool could not use. The loop counts these
// separately from ordinary tool failures because a model that keeps sending
// them is not going to recover.
type ArgError struct{ Msg string }

func (e *ArgError) Error() string { return e.Msg }

func argErrorf(format string, a ...any) error { return &ArgError{Msg: fmt.Sprintf(format, a...)} }

// Registry is an ordered set of tools with unique names.
type Registry struct {
	order []Tool
	byKey map[string]Tool
}

// NewRegistry returns a registry of tools. It fails on a duplicate or empty
// name, because two tools sharing a name would make the model's calls
// ambiguous.
func NewRegistry(tools ...Tool) (*Registry, error) {
	r := &Registry{byKey: make(map[string]Tool, len(tools))}
	for _, t := range tools {
		if err := r.Add(t); err != nil {
			return nil, err
		}
	}
	return r, nil
}

// Add registers a tool.
func (r *Registry) Add(t Tool) error {
	name := t.Name()
	if name == "" {
		return errors.New("agent: tool with empty name")
	}
	if _, dup := r.byKey[name]; dup {
		return fmt.Errorf("agent: duplicate tool %q", name)
	}
	r.byKey[name] = t
	r.order = append(r.order, t)
	return nil
}

// Get returns the tool with this name.
func (r *Registry) Get(name string) (Tool, bool) {
	t, ok := r.byKey[name]
	return t, ok
}

// List returns the tools in registration order.
func (r *Registry) List() []Tool { return append([]Tool(nil), r.order...) }

// Names returns the tool names in registration order.
func (r *Registry) Names() []string {
	out := make([]string, len(r.order))
	for i, t := range r.order {
		out[i] = t.Name()
	}
	return out
}

// CloseAll releases resources held by tools that implement io.Closer (the
// run tool's scratch home directory).
func CloseAll(tools []Tool) {
	for _, t := range tools {
		if c, ok := t.(io.Closer); ok {
			_ = c.Close()
		}
	}
}

// funcTool adapts a function to Tool.
type funcTool struct {
	name, desc string
	schema     json.RawMessage
	call       func(ctx context.Context, args json.RawMessage) (string, error)
}

func (t *funcTool) Name() string            { return t.name }
func (t *funcTool) Description() string     { return t.desc }
func (t *funcTool) Schema() json.RawMessage { return t.schema }
func (t *funcTool) Call(ctx context.Context, args json.RawMessage) (string, error) {
	return t.call(ctx, args)
}

// newTool builds a Tool whose arguments are decoded into A. Unknown fields
// are ignored and numbers sent as strings are accepted (see flexInt), because
// small models are sloppy about both.
func newTool[A any](name, desc, schema string, fn func(ctx context.Context, a A) (string, error)) Tool {
	return &funcTool{name: name, desc: desc, schema: json.RawMessage(schema),
		call: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var a A
			if err := decodeArgs(raw, &a); err != nil {
				return "", err
			}
			return fn(ctx, a)
		}}
}

func decodeArgs(raw json.RawMessage, v any) error {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	if err := json.Unmarshal(raw, v); err != nil {
		return argErrorf("invalid arguments: %v", err)
	}
	return nil
}

func requireString(field, value string) error {
	if strings.TrimSpace(value) == "" {
		return argErrorf("missing required argument %q", field)
	}
	return nil
}

// flexInt decodes a JSON number or a numeric string.
type flexInt int

func (f *flexInt) UnmarshalJSON(b []byte) error {
	s := strings.Trim(strings.TrimSpace(string(b)), `"`)
	if s == "" || s == "null" {
		*f = 0
		return nil
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		fl, ferr := strconv.ParseFloat(s, 64)
		if ferr != nil {
			return fmt.Errorf("%s is not an integer", string(b))
		}
		n = int(fl)
	}
	*f = flexInt(n)
	return nil
}

// flexBool decodes a JSON bool or the strings "true" and "false".
type flexBool bool

func (f *flexBool) UnmarshalJSON(b []byte) error {
	s := strings.ToLower(strings.Trim(strings.TrimSpace(string(b)), `"`))
	switch s {
	case "true":
		*f = true
	case "false", "", "null":
		*f = false
	default:
		return fmt.Errorf("%s is not a boolean", string(b))
	}
	return nil
}
