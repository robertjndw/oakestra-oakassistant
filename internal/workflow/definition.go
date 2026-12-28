package workflow

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Definition is one workflow: when it starts, whether it should, and what
// it does. Its JSON form (Encode) is canonical: Decode fills every default
// the format has, so two definitions that mean the same encode the same.
type Definition struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	// Settings are the definition's fixed values, which the rest of it
	// reads as {{ settings.<name> }}; Expand puts them in place.
	Settings Settings `json:"settings,omitempty"`
	// Triggers start runs: repository triggers (where and on which events)
	// and event triggers without an item (a webhook, a schedule, a form).
	Triggers []Trigger `json:"triggers"`
	// OncePer is the default dedupe scope of the triggers.
	OncePer string `json:"once_per"`
	// IfRunning says what a trigger does while a run of this workflow on
	// the same item is still going.
	IfRunning string `json:"if_running"`
	// CancelOn ends the run as cancelled when one of its cases matches,
	// wherever the run is; the case name becomes run.outcome.
	CancelOn Cases      `json:"cancel_on,omitempty"`
	If       *Condition `json:"if,omitempty"`
	Steps    []Step     `json:"steps"`
	// Finally runs after the run ended as done, failed or cancelled (not
	// after a skipped run), with run.* describing how it ended.
	Finally              []Step `json:"finally,omitempty"`
	AllowPrivateToPublic bool   `json:"allow_private_to_public,omitempty"`
}

// OncePer values: the dedupe key of a run ends in the item, its head
// commit, or the triggering event.
const (
	OncePerItem  = "item"
	OncePerHead  = "head"
	OncePerEvent = "event"
)

// IfRunning values. Allow starts another run beside the live ones; it is
// the default of a workflow whose triggers have no item, where "the same
// item" would mean every run of the workflow and simultaneous webhooks
// would otherwise be dropped.
const (
	IfRunningSkip    = "skip"
	IfRunningReplace = "replace"
	IfRunningAllow   = "allow"
)

// ByItemAuthor is the value of Match.By.
const ByItemAuthor = "item_author"

// Trigger is one entry of Definition.Triggers. A repository trigger
// (Repository set) starts runs on events of the repositories it names; any
// other trigger is an event trigger on an event without an item, held in
// the embedded Match (id, event, with). A repository trigger uses only the
// Match's ID.
type Trigger struct {
	Match
	Repository *RepositoryTrigger
}

// RepositoryTrigger is where a repository trigger listens and to what.
type RepositoryTrigger struct {
	// Repositories are "account:owner/name" references; a draft or a
	// template may have none, an enabled workflow may not.
	Repositories []string `json:"repositories"`
	// Events are the matchers that start a run: events with an item and
	// comment commands, each with on, from and once_per.
	Events []Match `json:"events"`
}

// MarshalJSON implements json.Marshaler: a repository trigger writes its
// id and repository; an event trigger writes its matcher.
func (t Trigger) MarshalJSON() ([]byte, error) {
	if t.Repository == nil {
		return marshalCanonical(t.Match)
	}
	return marshalCanonical(struct {
		ID         string             `json:"id,omitempty"`
		Repository *RepositoryTrigger `json:"repository"`
	}{t.ID, t.Repository})
}

// Listener is one matcher of a repository trigger with where it listens:
// the flat view the engine matches repository events against.
type Listener struct {
	Match        Match
	Repositories []string
	// Trigger is the index of the repository trigger in
	// Definition.Triggers, Path the matcher's path in the definition.
	Trigger int
	Path    string
}

// Listeners lists the matchers of every repository trigger, in order.
func (d *Definition) Listeners() []Listener {
	var out []Listener
	for i, t := range d.Triggers {
		if t.Repository == nil {
			continue
		}
		for j, m := range t.Repository.Events {
			out = append(out, Listener{Match: m, Repositories: t.Repository.Repositories, Trigger: i,
				Path: fmt.Sprintf("triggers[%d].repository.events[%d]", i, j)})
		}
	}
	return out
}

// ListenedRepositories is the union of the repositories of the repository
// triggers, in the order written, each once (references compare without
// case).
func (d *Definition) ListenedRepositories() []string {
	out := []string{}
	for _, t := range d.Triggers {
		if t.Repository == nil {
			continue
		}
		for _, r := range t.Repository.Repositories {
			if !slices.ContainsFunc(out, func(x string) bool { return strings.EqualFold(x, r) }) {
				out = append(out, r)
			}
		}
	}
	return out
}

// SetRepositories makes refs the repositories of d's first repository
// trigger, the one a template has, and reports whether d has one.
func (d *Definition) SetRepositories(refs ...string) bool {
	for _, t := range d.Triggers {
		if t.Repository != nil {
			t.Repository.Repositories = append([]string{}, refs...)
			return true
		}
	}
	return false
}

// RemoveRepository takes every reference to ref (compared without case)
// out of the repository triggers and reports whether one was there.
func (d *Definition) RemoveRepository(ref string) bool {
	changed := false
	for _, t := range d.Triggers {
		if t.Repository == nil {
			continue
		}
		kept := []string{}
		for _, r := range t.Repository.Repositories {
			if strings.EqualFold(r, ref) {
				changed = true
				continue
			}
			kept = append(kept, r)
		}
		t.Repository.Repositories = kept
	}
	return changed
}

// Match describes events: a forge event by neutral name, or a comment
// command. In a repository trigger's events it starts runs, as an event
// trigger it names an event without an item; in cancel_on and wait cases
// it matches events on the run's item, or with Of on what an earlier step
// opened or posted.
type Match struct {
	// ID names an event trigger or a repository trigger, so what belongs
	// to it outside the definition (a webhook's address and secret)
	// survives edits. Only on triggers, unique among them.
	ID      string `json:"id,omitempty"`
	Event   string `json:"event,omitempty"`
	Command string `json:"command,omitempty"`
	// On narrows a trigger to commands or comments on an issue or a pull
	// request. Only in triggers: elsewhere the run's item decides.
	On string `json:"on,omitempty"`
	// Of names a step whose comment or pull request the event must be on.
	// Not in triggers.
	Of string `json:"of,omitempty"`
	// From narrows who may cause it to these logins. Commands, reactions
	// and feedback already need write access; From only narrows further.
	From []string `json:"from,omitempty"`
	// By narrows comment.created to whoever opened the run's item
	// (ByItemAuthor). They need no write access, so By cannot go with a
	// command, nor with Of.
	By string `json:"by,omitempty"`
	// Early, only on commands in wait cases, lets the command count when it
	// arrived while the run was busy before this wait opened (a plan or
	// feedback job running). The engine keeps such commands for the run
	// and offers them, oldest first, when the wait opens; each is used
	// once. Without it a command that finds no open wait is refused.
	// Never put it on an approval: an early approval would approve
	// something nobody has seen yet.
	Early bool `json:"early,omitempty"`
	// OncePer overrides Definition.OncePer for one trigger. Decode clears
	// it when it equals the workflow's, so it only shows when it differs.
	OncePer string `json:"once_per,omitempty"`
	// With sets the inputs the trigger's event declares
	// (EventType.Inputs). Only in triggers, and only for such events.
	With map[string]any `json:"with,omitempty"`
}

// On values.
const (
	OnIssue = "issue"
	OnPull  = "pull"
)

// Cases name groups of matchers. A group matches when any of its matchers
// does; the name is the outcome that results.
type Cases map[string][]Match

// Step is one entry of a step list. Exactly one of Uses, Wait, Delay,
// Repeat, End, Branch and Parallel is set: Uses runs a step type from the
// catalog with With as its inputs, the others are control steps the engine
// handles itself.
type Step struct {
	// ID names the step for references (steps.<id>) and run.step. Wait,
	// delay, repeat and end steps must have one.
	ID   string         `json:"id,omitempty"`
	If   *Condition     `json:"if,omitempty"`
	Uses string         `json:"uses,omitempty"`
	With map[string]any `json:"with,omitempty"`
	// OnFailure "continue" lets the run go on when this step fails: its
	// record says failed and its outputs are missing, so the steps that
	// need them are skipped. Left out, a failure fails the run.
	OnFailure string    `json:"on_failure,omitempty"`
	Wait      *Wait     `json:"wait,omitempty"`
	Delay     *Delay    `json:"delay,omitempty"`
	Repeat    *Repeat   `json:"repeat,omitempty"`
	End       *End      `json:"end,omitempty"`
	Branch    *Branch   `json:"branch,omitempty"`
	Parallel  *Parallel `json:"parallel,omitempty"`
}

// OnFailureContinue is the one value of Step.OnFailure; Decode turns an
// explicit "fail" into the empty default.
const OnFailureContinue = "continue"

// Wait parks the run until one of its cases matches or Timeout passes. The
// matching case's name becomes steps.<id>.outcome and the event that
// matched steps.<id>.event.
type Wait struct {
	For     Cases    `json:"for"`
	Timeout Duration `json:"timeout"`
	// TimeoutTemplate is a timeout written with settings, such as
	// "{{ settings.plan_expiry_days }}d". It takes Timeout's place in the
	// encoding, and Expand turns it into Timeout.
	TimeoutTemplate string `json:"-"`
	// OnTimeout "end" (the default) ends the run as cancelled with
	// run.outcome "timeout"; "continue" goes on with outcome "timeout".
	OnTimeout string `json:"on_timeout"`
	// Message is shown above the buttons of the wait's dashboard cases (a
	// case holding EventDashboardAnswered) on the run's page, rendered once
	// when the wait opens. Templates are allowed; the dashboard shows the
	// result as plain text, since it may carry what a model or a webhook
	// wrote.
	Message string `json:"message,omitempty"`
}

// MarshalJSON implements json.Marshaler, writing TimeoutTemplate where it
// is set.
func (w Wait) MarshalJSON() ([]byte, error) {
	var timeout any = w.Timeout
	if w.TimeoutTemplate != "" {
		timeout = w.TimeoutTemplate
	}
	return marshalCanonical(struct {
		For       Cases  `json:"for"`
		Timeout   any    `json:"timeout"`
		OnTimeout string `json:"on_timeout"`
		Message   string `json:"message,omitempty"`
	}{w.For, timeout, w.OnTimeout, w.Message})
}

// DashboardCases are the names of the wait's cases a person answers with a
// button on the run's page: those holding a matcher on
// EventDashboardAnswered, sorted.
func (w *Wait) DashboardCases() []string {
	var out []string
	for _, name := range slices.Sorted(maps.Keys(w.For)) {
		if slices.ContainsFunc(w.For[name], func(m Match) bool { return m.Event == EventDashboardAnswered }) {
			out = append(out, name)
		}
	}
	return out
}

// EventDashboardAnswered is the event of a wait case a person answers with
// a button on the run's page in the dashboard.
const EventDashboardAnswered = "dashboard.answered"

// EventCommentCreated is the event of a comment on an issue or pull request.
const EventCommentCreated = "comment.created"

// The events of the triggers without an item. They are defined here because
// the engine and the validator cannot import the trigger packages.
const (
	EventWebhookReceived = "webhook.received"
	EventScheduleDue     = "schedule.due"
	EventManualStarted   = "manual.started"
)

// Delay pauses the run for a fixed time, written as a bare duration
// (delay: 2h). Afterwards steps.<id>.outcome is OutcomeElapsed.
type Delay struct {
	Duration Duration
	// Template is a duration written with settings, such as
	// "{{ settings.cool_down_hours }}h"; it takes Duration's place in the
	// encoding, and Expand turns it into Duration.
	Template string
}

// MarshalJSON implements json.Marshaler: a delay is its duration alone.
func (d Delay) MarshalJSON() ([]byte, error) {
	if d.Template != "" {
		return marshalCanonical(d.Template)
	}
	return marshalCanonical(d.Duration)
}

// OutcomeElapsed is a delay's outcome once its time has passed.
const OutcomeElapsed = "elapsed"

// OnTimeout values and the outcome a timeout gives.
const (
	OnTimeoutEnd      = "end"
	OnTimeoutContinue = "continue"
	OutcomeTimeout    = "timeout"
)

// Repeat runs Steps again until Until holds after an iteration or Max
// iterations ran. Afterwards steps.<id>.outcome is "until" or "max", and
// references to steps inside it read their last iteration.
type Repeat struct {
	Max   int        `json:"max"`
	Until *Condition `json:"until,omitempty"`
	// CancelOn cancels the whole run, but only while it is inside this
	// repeat.
	CancelOn Cases  `json:"cancel_on,omitempty"`
	Steps    []Step `json:"steps"`
}

// Outcomes of a repeat.
const (
	OutcomeUntil = "until"
	OutcomeMax   = "max"
)

// Branch runs the steps of its first case whose condition holds, or Else
// when none does. The arm is chosen once, when the branch starts, and
// steps.<id>.outcome is the case's name, OutcomeElse, or "" when nothing
// matched and there is no else. Steps of the arms not taken read as
// skipped.
type Branch struct {
	Cases []BranchCase `json:"cases"`
	Else  []Step       `json:"else,omitempty"`
}

// BranchCase is one arm of a branch.
type BranchCase struct {
	Name string `json:"name"`
	// If is required but omitted when nil, since a draft may lack it and
	// Decode refuses null.
	If    *Condition `json:"if,omitempty"`
	Steps []Step     `json:"steps"`
}

// OutcomeElse is a branch's outcome when its else arm ran.
const OutcomeElse = "else"

// Parallel runs its lanes side by side; it is done when every lane is. A
// lane cannot read another lane's steps, and holds no wait, end or
// parallel at any depth, since a run waits in one place only.
type Parallel struct {
	Lanes []Lane `json:"lanes"`
}

// Lane is one lane of a parallel.
type Lane struct {
	Name  string `json:"name"`
	Steps []Step `json:"steps"`
}

// End stops the run on purpose. Steps after it do not run; Finally does.
type End struct {
	// State is the run's final state: done, failed or cancelled.
	State string `json:"state"`
	// Outcome becomes run.outcome; Decode fills in State when it is empty.
	Outcome string `json:"outcome"`
	// Reason is a sentence for people (run.reason); templates allowed.
	Reason string `json:"reason,omitempty"`
}

// Final run states.
const (
	StateDone      = "done"
	StateFailed    = "failed"
	StateCancelled = "cancelled"
)

// Condition is either a combination (All, Any, Not), a field check (Field
// plus exactly one operator), or a question for a model (Ask). Field
// checks are free and always settle first; Ask is only asked when they
// could not decide.
type Condition struct {
	All []Condition `json:"all,omitempty"`
	Any []Condition `json:"any,omitempty"`
	Not *Condition  `json:"not,omitempty"`

	Field    string   `json:"field,omitempty"`
	Is       *Value   `json:"is,omitempty"`
	In       []any    `json:"in,omitempty"`
	Contains *Value   `json:"contains,omitempty"`
	Exists   *bool    `json:"exists,omitempty"`
	Gt       *float64 `json:"gt,omitempty"`
	Gte      *float64 `json:"gte,omitempty"`
	Lt       *float64 `json:"lt,omitempty"`
	Lte      *float64 `json:"lte,omitempty"`

	Ask string `json:"ask,omitempty"`
	// Threshold is the probability of yes the answer needs; Decode fills
	// DefaultThreshold in for every Ask.
	Threshold float64 `json:"threshold,omitempty"`
}

// DefaultThreshold is the probability an Ask needs when it names none.
const DefaultThreshold = 0.7

// Value is a literal JSON value (string, number, boolean or null) that may
// be false or null and still be present, which a bare any with omitempty
// cannot tell apart from absent.
type Value struct{ V any }

// MarshalJSON implements json.Marshaler.
func (v Value) MarshalJSON() ([]byte, error) { return marshalCanonical(v.V) }

// Duration is a wait's timeout, written as a whole number of minutes (m),
// hours (h) or days (d), such as "30m" or "14d". Decode stores the largest
// unit that divides it, so "48h" becomes "2d".
type Duration time.Duration

// ParseDuration reads s in the format of Duration.
func ParseDuration(s string) (Duration, error) {
	if len(s) < 2 {
		return 0, fmt.Errorf("%q is not a duration such as 30m, 12h or 14d", s)
	}
	unit := map[byte]time.Duration{'m': time.Minute, 'h': time.Hour, 'd': 24 * time.Hour}[s[len(s)-1]]
	n, err := strconv.ParseInt(s[:len(s)-1], 10, 32)
	if unit == 0 || err != nil || n <= 0 || s[0] == '+' {
		return 0, fmt.Errorf("%q is not a duration such as 30m, 12h or 14d", s)
	}
	return Duration(time.Duration(n) * unit), nil
}

// String renders d in the largest unit that divides it.
func (d Duration) String() string {
	td := time.Duration(d)
	switch {
	case td%(24*time.Hour) == 0:
		return strconv.FormatInt(int64(td/(24*time.Hour)), 10) + "d"
	case td%time.Hour == 0:
		return strconv.FormatInt(int64(td/time.Hour), 10) + "h"
	default:
		return strconv.FormatInt(int64(td/time.Minute), 10) + "m"
	}
}

// MarshalJSON implements json.Marshaler.
func (d Duration) MarshalJSON() ([]byte, error) { return json.Marshal(d.String()) }

// Problem is one thing wrong with a definition: where (a path such as
// steps[2].with.title) and a sentence for the admin.
type Problem struct {
	Path    string `json:"path"`
	Message string `json:"message"`
}

// Problems is every problem found; it is an error so Parse can return it.
type Problems []Problem

func (ps Problems) Error() string {
	var b strings.Builder
	for i, p := range ps {
		if i > 0 {
			b.WriteString("; ")
		}
		if p.Path != "" {
			b.WriteString(p.Path + ": ")
		}
		b.WriteString(p.Message)
	}
	return b.String()
}

func (ps *Problems) add(path, format string, args ...any) {
	*ps = append(*ps, Problem{Path: path, Message: fmt.Sprintf(format, args...)})
}

// Encode returns the canonical JSON of d: struct order, map keys sorted,
// no HTML escaping, no trailing newline.
func (d *Definition) Encode() ([]byte, error) { return marshalCanonical(d) }

func marshalCanonical(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(b.Bytes(), []byte("\n")), nil
}
