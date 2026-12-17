package workflow

import (
	"slices"
	"strings"
)

// Catalog is what a definition may use: trigger events, step types and the
// object types their values have. It is plain data so the admin API and a
// later builder can serve it as JSON; the step implementations are
// registered by id elsewhere.
type Catalog struct {
	Events []EventType  `json:"events"`
	Steps  []StepType   `json:"steps"`
	Types  []ObjectType `json:"types"`
	// Settings are the types a definition's settings may have.
	Settings []SettingType `json:"settings"`
}

// EventType is one neutral event name.
type EventType struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	// ForgeEvent is the forge's event kind it comes from (forge.EventKind),
	// "" for events the engine finds by watching instead.
	ForgeEvent string `json:"forge_event,omitempty"`
	// Item is what the event is about: issue, pull, or any for comments.
	Item string `json:"item"`
	// Sender is true when the forge says who caused it, so a matcher's
	// from can apply.
	Sender bool `json:"sender"`
	// Watched events arrive through no forge event: the engine looks for
	// them after each poll, so they only work in a wait, with of naming
	// the step whose comment or pull request to watch (Target).
	Watched bool   `json:"watched,omitempty"`
	Target  string `json:"target,omitempty"`
	// Rerun lets the event start a failed or cancelled run with the same
	// key again, like a command does, although it names no sender.
	Rerun bool `json:"rerun,omitempty"`
}

// StepType describes a step a definition can use.
type StepType struct {
	ID          string `json:"id"`
	Kind        string `json:"kind"` // agent or action
	Description string `json:"description"`
	// Kit is the runner kit of an agent step (featurekit id).
	Kit string `json:"kit,omitempty"`
	// Reads and Writes say whether the step reads repository content and
	// writes to the forge; Repositories uses them.
	Reads    bool     `json:"reads,omitempty"`
	Writes   bool     `json:"writes,omitempty"`
	Inputs   []Input  `json:"inputs"`
	Outputs  []Output `json:"outputs"`
	Outcomes []string `json:"outcomes,omitempty"`
	// DynamicOutput names the input whose literal value (a mapping of
	// field names to type names) declares the fields of the output named
	// "output", for the generic agent step.
	DynamicOutput string `json:"dynamic_output,omitempty"`
}

// Step kinds.
const (
	KindAgent  = "agent"
	KindAction = "action"
)

// Input is one input of a step type.
type Input struct {
	Name        string `json:"name"`
	Type        string `json:"type"`
	Description string `json:"description"`
	Required    bool   `json:"required,omitempty"`
	// Default applies when the input is left out; nil when there is none.
	Default any `json:"default,omitempty"`
	// Literal inputs must be written out: they decide where a step writes
	// or on whose word it acts, so untrusted text must never fill them.
	Literal bool `json:"literal,omitempty"`
	// Fenced text inputs reach a model's prompt. They resolve to a list of
	// parts (ResolveInputs) instead of one string, so every value a
	// template brings in is fenced as untrusted and only the author's own
	// text reads as instructions.
	Fenced bool `json:"fenced,omitempty"`
	// Verbatim inputs are used as written and their {{ }} belong to the
	// step's own placeholder syntax (review templates) or are plain text
	// (instructions). Implies Literal.
	Verbatim bool     `json:"verbatim,omitempty"`
	Enum     []string `json:"enum,omitempty"`
	Min      *float64 `json:"min,omitempty"`
	Max      *float64 `json:"max,omitempty"`
	// MaxLength bounds text, and each text entry of a list or mapping.
	MaxLength int `json:"max_length,omitempty"`
	MaxItems  int `json:"max_items,omitempty"`
	// Format is a further rule for literal text: label, instruction, path_prefix or
	// branch_prefix.
	Format string `json:"format,omitempty"`
}

// Output is one typed output of a step type, read as steps.<id>.<name>.
type Output struct {
	Name        string `json:"name"`
	Type        string `json:"type"`
	Description string `json:"description"`
	// Enum lists the values a string may take, so a field check against a
	// value outside it is caught when the workflow is saved.
	Enum []string `json:"enum,omitempty"`
	// Rendered marks text the step type wrote itself from vetted parts, with
	// every piece of model or forge text already defused (a triage
	// comment). An action that posts text takes such an output as it is and
	// defuses everything else. Only a template that is exactly one reference
	// to the output counts, so the mark follows where the text came from
	// and never what it says.
	Rendered bool `json:"rendered,omitempty"`
}

// ObjectType is a named type with fields that templates and field checks
// can look into. A type with no fields is opaque: it can be passed on
// whole but not looked into.
type ObjectType struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Fields      []Output `json:"fields,omitempty"`
}

// Scalar and generic type names. A type is a scalar, a named ObjectType,
// "list<T>" or "map<T>" (text keys).
const (
	TypeString     = "string"
	TypeInteger    = "integer"
	TypeNumber     = "number"
	TypeBoolean    = "boolean"
	TypeLogin      = "login"
	TypeRepository = "repository"
	TypeBranch     = "branch"
	TypeSchema     = "schema"
	TypeAny        = "any"
)

// Event returns the event type named name.
func (c *Catalog) Event(name string) (EventType, bool) {
	i := slices.IndexFunc(c.Events, func(e EventType) bool { return e.Name == name })
	if i < 0 {
		return EventType{}, false
	}
	return c.Events[i], true
}

// Step returns the step type with id.
func (c *Catalog) Step(id string) (StepType, bool) {
	i := slices.IndexFunc(c.Steps, func(s StepType) bool { return s.ID == id })
	if i < 0 {
		return StepType{}, false
	}
	return c.Steps[i], true
}

// Input returns the input named name.
func (s StepType) Input(name string) (Input, bool) {
	i := slices.IndexFunc(s.Inputs, func(in Input) bool { return in.Name == name })
	if i < 0 {
		return Input{}, false
	}
	return s.Inputs[i], true
}

func (c *Catalog) object(name string) (ObjectType, bool) {
	i := slices.IndexFunc(c.Types, func(o ObjectType) bool { return o.Name == name })
	if i < 0 {
		return ObjectType{}, false
	}
	return c.Types[i], true
}

// vtype is a resolved type: a name plus, for values only known per
// definition (step records, a generic agent's output), their fields, and
// the values an enum string may take.
type vtype struct {
	name   string
	enum   []string
	fields map[string]vtype
}

func elemOf(t string) (kind, elem string) {
	for _, k := range []string{"list", "map"} {
		if strings.HasPrefix(t, k+"<") && strings.HasSuffix(t, ">") {
			return k, t[len(k)+1 : len(t)-1]
		}
	}
	return "", ""
}

// field resolves one path segment below t; ok false when t has no such
// field, and lookable false when t cannot be looked into at all.
func (c *Catalog) field(t vtype, name string) (out vtype, ok, lookable bool) {
	if t.fields != nil {
		f, ok := t.fields[name]
		return f, ok, true
	}
	if t.name == TypeAny {
		return vtype{name: TypeAny}, true, true
	}
	if k, e := elemOf(t.name); k == "map" {
		return vtype{name: e}, true, true
	}
	o, found := c.object(t.name)
	if !found || len(o.Fields) == 0 {
		return vtype{}, false, false
	}
	for _, f := range o.Fields {
		if f.Name == name {
			return vtype{name: f.Type, enum: f.Enum}, true, true
		}
	}
	return vtype{}, false, true
}

// assignable reports whether a value of type from fits where type to is
// expected. A login or branch is text, an issue or pull request is an
// item, but never the other way round: text from a model must not become
// a login or a branch.
func assignable(from, to string) bool {
	if from == to || to == TypeAny || from == TypeAny {
		return true
	}
	switch to {
	case TypeString:
		return from == TypeLogin || from == TypeBranch
	case TypeNumber:
		return from == TypeInteger
	case "item":
		return from == "issue" || from == "pull"
	}
	fk, fe := elemOf(from)
	tk, te := elemOf(to)
	return fk != "" && fk == tk && assignable(fe, te)
}

// textual reports whether a value of t can be placed inside text.
func textual(t string) bool {
	switch t {
	case TypeString, TypeInteger, TypeNumber, TypeBoolean, TypeLogin, TypeBranch, TypeRepository, TypeAny:
		return true
	}
	return false
}
