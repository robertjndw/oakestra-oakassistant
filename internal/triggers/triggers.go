package triggers

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// Block is one trigger as its package ships it: the catalog's event and the
// implementation side by side, like a steps.Block. internal/blocks lists
// every trigger the server has.
type Block struct {
	Event workflow.EventType
	Impl  Trigger
}

// Trigger is what a trigger without an item implements beyond its catalog
// entry.
type Trigger interface {
	// CheckInputs judges the trigger's with, expanded, beyond what the
	// catalog can say (a cron expression's syntax and spacing). The engine
	// asks when a workflow is saved or validated.
	CheckInputs(with map[string]any) []Problem
	// Manual builds the event fields (event.* without name) of a run an
	// admin starts from the trigger: a form's values, or for triggers that
	// normally hear from outside a sample the admin supplies. Problems
	// name the request's fields (inputs.<name>, body).
	Manual(m ManualStart) (map[string]any, []Problem)
}

// Scheduled is the optional part of a Trigger that fires at due times.
type Scheduled interface {
	// Next is the first due time strictly after after, for a trigger with
	// with; an error when with names no time at all.
	Next(with map[string]any, after time.Time) (time.Time, error)
}

// Addressed is the optional part of a Trigger reached at an address of the
// public listener: Path is that address for the trigger's public id.
type Addressed interface {
	Path(id string) string
}

// Secretive is the optional part of a Trigger that needs a shared secret
// before it accepts anything; MinSecret is the shortest secret it takes and
// MaxSecret the longest.
type Secretive interface {
	MinSecret() int
	MaxSecret() int
}

// Problem is one thing wrong with a trigger's input or a manual request:
// the input or request field it is about and a sentence for people.
type Problem struct {
	Field   string `json:"field"`
	Message string `json:"message"`
}

// ManualStart is an admin's request to start a run from a trigger.
type ManualStart struct {
	// With is the trigger's with, expanded.
	With map[string]any
	// Inputs are a form's values; Body a sample payload.
	Inputs map[string]any
	Body   any
	By     string
	Now    time.Time
}

// Host is what the engine offers triggers. Triggers never see the engine's
// tables or runs; they ask it to start a run and read what belongs to a
// trigger outside the definition (its public id, secret and due time).
type Host interface {
	// Start starts a run of a workflow without an item from one of its
	// triggers.
	Start(ctx context.Context, s Start) (Started, error)
	// Hook is the trigger with public id that accepts calls now: its
	// workflow is enabled and not deleted, the trigger is in its current
	// version and has a secret. Anything else is ErrNotFound, alike.
	Hook(ctx context.Context, id string) (Hook, error)
	// Due lists the triggers on event whose due time came by now, of
	// enabled workflows only.
	Due(ctx context.Context, event string, now time.Time) ([]Due, error)
}

// Start is a run a trigger asks for.
type Start struct {
	WorkflowID string
	// TriggerKey is workflow.TriggerKey of the trigger in the workflow's
	// current version; the engine refuses a key it does not have there.
	TriggerKey string
	Event      string
	// Scope is the dedupe scope within the trigger: two starts with the same
	// scope never give two runs (a delivery's id, a due time).
	Scope string
	// Fields are event.* (without name); Data values come from outside.
	Fields map[string]any
	// Automatic marks a start from outside or from the clock, which counts
	// against max_auto_runs_per_workflow; By is the admin who started a
	// manual run.
	Automatic bool
	By        string
	DryRun    bool
	// Advance, for a scheduled trigger, moves its due time from From to To
	// in the transaction that stores the run; when the trigger's due time
	// is no longer From (another start took it), nothing is stored.
	Advance *Advance
}

// Advance is a scheduled trigger's due time moving on.
type Advance struct {
	From, To time.Time
}

// Started is what a start came to.
type Started struct {
	// RunID is the run stored, "" when none was (Status other than
	// StatusStarted and StatusExists).
	RunID  string
	Status string
	// Reason is a sentence when nothing started.
	Reason string
}

// Statuses of a Start.
const (
	// StatusStarted: a new run was stored.
	StatusStarted = "started"
	// StatusExists: a run of the same scope exists already (a repeated
	// delivery); RunID names it.
	StatusExists = "exists"
	// StatusSkipped: the workflow's condition said no, or if_running skip
	// found a live run; nothing was stored.
	StatusSkipped = "skipped"
	// StatusGone: the due time was taken by another start already.
	StatusGone = "gone"
)

// Hook is a trigger an outside caller reaches with its secret.
type Hook struct {
	ID         string
	WorkflowID string
	TriggerKey string
	Event      string
	Secret     []byte
}

// Due is a scheduled trigger whose time came.
type Due struct {
	WorkflowID string
	TriggerKey string
	Event      string
	At         time.Time
	With       map[string]any
}

// ErrNotFound means no trigger, or none that accepts anything now.
var ErrNotFound = errors.New("triggers: not found")

// CappedError refuses an automatic start over max_auto_runs_per_workflow;
// Reason is a sentence and RetryAfter a hint for the caller.
type CappedError struct {
	Reason     string
	RetryAfter time.Duration
}

func (e *CappedError) Error() string { return e.Reason }

// Registry holds the triggers of a server by event name.
type Registry struct {
	byEvent map[string]Trigger
	events  []workflow.EventType
}

// NewRegistry checks bs (an event name, a source without an item, an
// implementation each, no name twice) and returns their registry.
func NewRegistry(bs []Block) (*Registry, error) {
	r := &Registry{byEvent: map[string]Trigger{}}
	for _, b := range bs {
		name := b.Event.Name
		switch {
		case name == "":
			return nil, errors.New("triggers: a trigger has no event name")
		case r.byEvent[name] != nil:
			return nil, fmt.Errorf("triggers: the event %q is listed twice", name)
		case b.Impl == nil:
			return nil, fmt.Errorf("triggers: %q has no implementation", name)
		case b.Event.HasItem():
			return nil, fmt.Errorf("triggers: %q claims a source with an item", name)
		}
		r.byEvent[name] = b.Impl
		r.events = append(r.events, b.Event)
	}
	return r, nil
}

// Events are the triggers' catalog events, in the order they were listed.
func (r *Registry) Events() []workflow.EventType {
	if r == nil {
		return nil
	}
	return append([]workflow.EventType(nil), r.events...)
}

// Lookup returns the trigger of event.
func (r *Registry) Lookup(event string) (Trigger, bool) {
	if r == nil {
		return nil, false
	}
	t, ok := r.byEvent[event]
	return t, ok
}
