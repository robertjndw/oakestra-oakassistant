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
	// Triggers are the trigger nodes a builder offers, over Events.
	Triggers []TriggerType `json:"triggers"`
	Events   []EventType   `json:"events"`
	Steps    []StepType    `json:"steps"`
	Types    []ObjectType  `json:"types"`
	// Settings are the types a definition's settings may have.
	Settings []SettingType `json:"settings"`
	// Groups are the tabs a builder lists the step categories under.
	Groups []StepGroup `json:"groups"`
}

// StepGroup is one tab of the step picker: the step categories it lists,
// in order.
type StepGroup struct {
	ID         string   `json:"id"`
	Title      string   `json:"title"`
	Categories []string `json:"categories"`
}

// StepGroups returns the picker's tabs in order. Every step category
// belongs to exactly one, which a test of the blocks checks.
func StepGroups() []StepGroup {
	return []StepGroup{
		{ID: "ai", Title: "AI", Categories: []string{CategoryAI}},
		{ID: "flow", Title: "Flow control", Categories: []string{CategoryFlow}},
		{ID: "code", Title: "Code", Categories: []string{CategoryRepository, CategoryReview, CategoryIssues, CategoryFix}},
		{ID: "messages", Title: "Messages and alerts", Categories: []string{CategoryMessages}},
	}
}

// EventType is one neutral event name.
type EventType struct {
	Name string `json:"name"`
	// Title, Category and Icon are how a builder shows the event: a short
	// name, the group it is listed under and a lucide icon name in
	// kebab-case.
	Title       string `json:"title"`
	Category    string `json:"category"`
	Icon        string `json:"icon"`
	Description string `json:"description"`
	// TriggerTitle and TriggerSummary name the trigger node of an event
	// without an item in the catalog's triggers, where Description, the
	// event's full reference, is too long to pick from; empty means Title
	// and Description.
	TriggerTitle   string `json:"-"`
	TriggerSummary string `json:"-"`
	// Source is where the event comes from (SourceRepository,
	// SourceWorkflow), which decides what a run it starts is about.
	Source string `json:"source"`
	// Inputs are what a trigger on the event may set under with, checked
	// like a step's inputs. An event without inputs takes no with.
	Inputs []Input `json:"inputs,omitempty"`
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
	// Dashboard events are answers a person gives with a button on the run's
	// page: they only work in a wait, need no of and no item, and start
	// nothing.
	Dashboard bool `json:"dashboard,omitempty"`
	// Rerun lets the event start a failed or cancelled run with the same
	// key again, like a command does, although it names no sender.
	Rerun bool `json:"rerun,omitempty"`
	// Fields are what event.* holds in a run the event starts, for events
	// without an item (Source webhook, schedule or manual): templates and
	// field checks are judged against them. A field of type TypeForm holds
	// the values of the form the trigger declares in its input of type
	// TypeFields. Events with an item use the catalog's event type instead.
	Fields []Output `json:"fields,omitempty"`
	// NeedsID is true when a trigger on the event must have an id, because
	// something outside the definition belongs to it (a webhook's address
	// and secret).
	NeedsID bool `json:"needs_id,omitempty"`
}

// HasItem reports whether a run the event starts is about an issue or a
// pull request of a repository. Events from triggers without an item
// (webhook, schedule, manual) start runs about nothing but their payload.
func (e EventType) HasItem() bool {
	return e.Source == SourceRepository || e.Source == SourceWorkflow
}

// StepType describes a step a definition can use.
type StepType struct {
	ID   string `json:"id"`
	Kind string `json:"kind"` // agent or action
	// Title, Category and Icon are how a builder shows the step type: a
	// short name, the group it is listed under and a lucide icon name in
	// kebab-case.
	Title       string `json:"title"`
	Category    string `json:"category"`
	Icon        string `json:"icon"`
	Description string `json:"description"`
	// Needs says what a run must have for the step to work: NeedsItem when
	// it acts on the run's issue or pull request, NeedsRepository when it
	// only needs a repository, which it may name itself; "" for neither.
	Needs string `json:"needs,omitempty"`
	// Kit is the runner kit of an agent step (kit id).
	Kit string `json:"kit,omitempty"`
	// Reads and Writes say whether the step reads repository content and
	// writes to the forge; Repositories uses them.
	Reads  bool `json:"reads,omitempty"`
	Writes bool `json:"writes,omitempty"`
	// Changes marks a step type that does more on the forge than write a
	// comment or a review: labels, assignees, an issue type, an issue, a
	// commit or a pull request. A builder shows it so an author sees which
	// steps change the repository. Taking the
	// assistant's own account off an issue is not such a change.
	Changes  bool     `json:"changes,omitempty"`
	Inputs   []Input  `json:"inputs"`
	Outputs  []Output `json:"outputs"`
	Outcomes []string `json:"outcomes,omitempty"`
	// DynamicOutput names the input whose literal value (a mapping of
	// field names to type names) declares the fields of the output named
	// "output", for the generic agent step.
	DynamicOutput string `json:"dynamic_output,omitempty"`
	// Presets are ready-made settings of the step's inputs a builder
	// offers when the step is added, each one a complete, editable start.
	Presets []StepPreset `json:"presets,omitempty"`
}

// StepPreset is a starting point for a step type: the inputs (With) a
// builder fills in, which the author then edits. It never names a step
// or trigger of the workflow, so it validates in any workflow the step
// type itself fits.
type StepPreset struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Description string `json:"description"`
	// Icon is a lucide icon name in kebab-case.
	Icon string         `json:"icon"`
	With map[string]any `json:"with"`
}

// Step kinds.
const (
	KindAgent  = "agent"
	KindAction = "action"
)

// StepType.Needs values.
const (
	NeedsItem       = "item"
	NeedsRepository = "repository"
)

// EventType.Source values.
const (
	// SourceRepository events happen on a repository's issue or pull
	// request: the poller finds them, or the engine watches for them.
	SourceRepository = "repository"
	// SourceWorkflow events come from another workflow's run.
	SourceWorkflow = "workflow"
	// SourceWebhook, SourceSchedule and SourceManual events come from the
	// triggers without an item (package triggers): an outside caller, the
	// clock or an admin's form. Runs they start have no repository and no
	// item.
	SourceWebhook  = "webhook"
	SourceSchedule = "schedule"
	SourceManual   = "manual"
	// SourceDashboard events are answers given on a run's page; they end
	// waits and start no run.
	SourceDashboard = "dashboard"
)

// Categories a builder lists step types under, in the order the catalog
// lists the step types: the general ones first, then those about
// repositories and code.
const (
	CategoryAI         = "AI"
	CategoryMessages   = "Messages and alerts"
	CategoryFlow       = "Flow control"
	CategoryRepository = "Repository"
	CategoryReview     = "Code review"
	CategoryIssues     = "Issues"
	CategoryFix        = "Fix an issue"
)

// StepCategories lists the step categories in catalog order.
func StepCategories() []string {
	return []string{CategoryAI, CategoryMessages, CategoryFlow, CategoryRepository, CategoryReview, CategoryIssues, CategoryFix}
}

// Categories a builder lists events under. A repository trigger offers its
// events grouped by the first four; CategoryGeneral holds the events of the
// triggers without an item, and is also the category of those trigger
// nodes.
const (
	CategoryPulls          = "Pull requests"
	CategoryComments       = "Comments"
	CategoryOtherWorkflows = "Other workflows"
	CategoryGeneral        = "General"
)

// TriggerType is a trigger node a builder offers: the repository trigger,
// or one trigger without an item (a webhook, a schedule, a form).
type TriggerType struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Icon        string `json:"icon"`
	Category    string `json:"category"`
	// Events are the names of the events the node can listen to: every
	// event with an item that starts runs for the repository trigger, the
	// one event of a trigger without an item.
	Events []string `json:"events"`
	// Requires names what must exist before the node is of use:
	// RequiresConnection for the repository trigger.
	Requires string `json:"requires,omitempty"`
}

// TriggerRepository is the id of the repository trigger node, and
// RequiresConnection says it needs a connection to a forge.
const (
	TriggerRepository  = "repository"
	RequiresConnection = "connection"
)

// triggerTypes are the trigger nodes over events: the repository trigger
// first, then one per event without an item, named after its source.
func triggerTypes(events []EventType) []TriggerType {
	repo := TriggerType{ID: TriggerRepository, Title: "Repository", Icon: "folder-git-2", Category: CategoryRepository,
		Requires: RequiresConnection, Events: []string{},
		Description: "Starts when something happens in the repositories you choose, such as a new issue or pull request."}
	out := []TriggerType{repo}
	for _, ev := range events {
		switch {
		case ev.Dashboard:
		case ev.HasItem() && !ev.Watched:
			out[0].Events = append(out[0].Events, ev.Name)
		case !ev.HasItem():
			title, desc := ev.TriggerTitle, ev.TriggerSummary
			if title == "" {
				title = ev.Title
			}
			if desc == "" {
				desc = ev.Description
			}
			out = append(out, TriggerType{ID: ev.Source, Title: title, Description: desc, Icon: ev.Icon,
				Category: CategoryGeneral, Events: []string{ev.Name}})
		}
	}
	return out
}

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
	// Exclusive marks a key of what the step writes (a comment's marker):
	// two steps of the type in different lanes of one parallel may not
	// give it the same value, since each would overwrite the other.
	Exclusive bool `json:"exclusive,omitempty"`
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
	// Requires ties the output to a value of a literal input (decide.ask
	// gives yes only with kind yes_no), so Validate can refuse references to
	// an output the step will not give.
	Requires *Requirement `json:"requires,omitempty"`
}

// Requirement is met when the input, or its default when it is left out,
// has the value.
type Requirement struct {
	Input string `json:"input"`
	Value string `json:"value"`
}

func (r *Requirement) met(st *StepType, with map[string]any) bool {
	v, ok := with[r.Input]
	if !ok {
		in, _ := st.Input(r.Input)
		v = in.Default
	}
	return v == r.Value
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
	// TypeData is a value from outside the forge whose shape nobody vouches
	// for: a webhook's body, an HTTP response. It can be looked into (every
	// field of it is data again), compared in a condition, and used as text, a
	// number or a boolean, but never where a step decides whom it acts on or
	// where it writes (a login, a label, a branch, a repository, an item, a
	// command, an enum). TypeAny would allow that, which is why data is a
	// type of its own.
	TypeData = "data"
	// TypeFields is a trigger input that declares the fields of a form
	// (manual.started); TypeForm is the event field holding their values,
	// each typed as its declaration says.
	TypeFields = "fields"
	TypeForm   = "form"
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
func (s StepType) Input(name string) (Input, bool) { return inputNamed(s.Inputs, name) }

// Input returns the input named name.
func (e EventType) Input(name string) (Input, bool) { return inputNamed(e.Inputs, name) }

// RepositoryInput is the input that names the repository a step of the type
// acts on; a step type has at most one.
func (s StepType) RepositoryInput() (Input, bool) {
	i := slices.IndexFunc(s.Inputs, func(in Input) bool { return in.Type == TypeRepository })
	if i < 0 {
		return Input{}, false
	}
	return s.Inputs[i], true
}

func inputNamed(ins []Input, name string) (Input, bool) {
	i := slices.IndexFunc(ins, func(in Input) bool { return in.Name == name })
	if i < 0 {
		return Input{}, false
	}
	return ins[i], true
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
	if t.name == TypeData {
		return vtype{name: TypeData}, true, true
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
	if to == TypeData {
		// An input of type data sends what it gets out as JSON (an HTTP
		// request's body): it decides nothing about the forge.
		return true
	}
	if from == TypeData {
		// Data may only become text, a number or a boolean; whatever is
		// looked up in it is data too. A value of the wrong shape at run
		// time fails the step with a sentence.
		return to == TypeData || to == TypeString || to == TypeNumber || to == TypeBoolean
	}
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
	case TypeString, TypeInteger, TypeNumber, TypeBoolean, TypeLogin, TypeBranch, TypeRepository, TypeAny, TypeData:
		return true
	}
	return false
}
