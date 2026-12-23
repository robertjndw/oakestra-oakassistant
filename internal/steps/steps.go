package steps

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobs"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// Env is what a step sees when it runs. The engine builds it from the run's
// rows, so it is the same after a restart.
type Env struct {
	Run  Run
	Step Info
	// Repository is the run's repository and Forge its connection's forge.
	// RepositoryRef names it as workflows do, account:owner/name.
	Repository    forge.Repository
	RepositoryRef string
	Forge         forge.Forge
	// Target is the repository the step acts on: the one its repository
	// input names, else the run's (then equal to Repository). TargetForge
	// is its connection's forge. A step writes to Target through
	// TargetForge and to the run's item through Forge; in a dry run both
	// forges refuse every write.
	Target      forge.Repository
	TargetForge forge.Forge
	Item        Item
	// Inputs are the step's inputs resolved by workflow.ResolveInputs:
	// defaults filled in, fenced inputs as []workflow.Part (a fenced input
	// left out to its default stays that plain string), verbatim ones as
	// written.
	Inputs map[string]any
	// Provenance says where the text of an input came from, for the inputs
	// whose origin is known: see Provenance. Inputs not listed are
	// untrusted.
	Provenance map[string]Provenance
	// Data is the template data the step's inputs were resolved from
	// (item, event, steps, loop and, in finally, run). Values in it come
	// from the forge and from models: data, never instructions.
	Data map[string]any
	// Previous is the latest output of the same step (by id) of the same
	// workflow on the same item from an earlier run, nil when there is
	// none: a review sees the review before it, a plan the plan a stopped
	// run left.
	Previous *Previous
	// Earlier are the rows of this same step (by id) that finished before
	// in this run, done or failed, oldest first: a step inside a repeat
	// sees what it did in the iterations before, such as the feedback an
	// earlier round answered or asked about. Nil for a step without an id.
	Earlier []Earlier
	// Changes reads the change set a changes value (an agent's changes
	// output) refers to, with the repository its job checked out; nil when
	// the set is gone.
	Changes func(ctx context.Context, ref any) (*Changes, error)
	// Integrations reaches the outside services admins set up; in a dry run
	// it only looks them up.
	Integrations Integrations
	// Decider answers a fixed question about untrusted text (decide.ask);
	// nil when the server has none. It writes nothing, so a dry run gets
	// it too.
	Decider Decider
	Now     func() time.Time
}

// Provenance tells an action where an input's text came from, judged by
// the engine from the pinned definition and the step types' catalog entries,
// never from the text itself: a model or an issue can write anything, but
// it cannot change which step produced a value.
type Provenance string

// Provenances.
const (
	// ProvAuthored: the input is text the definition's author wrote, with no
	// template in it. It is the admin's words and is used as written.
	ProvAuthored Provenance = "authored"
	// ProvRendered: the input is exactly the output of a step type that the
	// catalog marks as rendered (workflow.Output.Rendered): the step type
	// wrote the text itself and defused every piece of model or forge text
	// in it. It needs no further defusing.
	ProvRendered Provenance = "rendered"
)

// Run describes the run a step belongs to.
type Run struct {
	ID           string
	WorkflowID   string
	WorkflowName string
	Version      int
	// DryRun forbids every forge write, reactions included: an action
	// returns the Preview of what it would do.
	DryRun bool
	// Automatic marks a run from public input; Author is whose issue,
	// pull request or comment it was.
	Automatic   bool
	Author      string
	ParentRunID string
	// AllowPrivateToPublic is the workflow's allow_private_to_public.
	AllowPrivateToPublic bool
	// ItemLess marks a run of a workflow whose triggers have no item (a
	// webhook, a schedule, a form): Env.Repository, Env.Forge and Env.Item
	// are zero, and a step acts only on the Target its repository input
	// names, through TargetForge. A step must never read the zero ones.
	ItemLess bool
}

// Info describes the step itself.
type Info struct {
	// ID is the step's id in the definition, "" when it has none; Path its
	// place in the pinned definition.
	ID   string
	Path string
	Uses string
	// Iteration is loop.index of the innermost repeat around the step, 0
	// outside any. For display only.
	Iteration int
	// IterationPath is unique across nested repeats ("1.0": the first inner
	// round of the second outer one), "0" outside any repeat. Markers and
	// idempotency keys use it, because Iteration repeats in every outer
	// round.
	IterationPath string
	// Attempt counts the manual retries of the step, from 1.
	Attempt int
}

// Item is the run's issue or pull request.
type Item struct {
	Subject forge.Subject
	// Data is the item as templates read it (workflow catalog type item).
	Data map[string]any
}

// Previous is a step's output from an earlier run.
type Previous struct {
	RunID   string
	Outputs map[string]any
	Outcome string
}

// Earlier is one finished row of a step earlier in the same run.
type Earlier struct {
	// State is done or failed.
	State   string
	Outcome string
	// Inputs are the inputs the row started with, as stored for people to
	// read: nil when they were too large to keep.
	Inputs     map[string]any
	Outputs    map[string]any
	Preview    *Preview
	FinishedAt time.Time
}

// Result is what a step hands back when it is done.
type Result struct {
	// Outputs are read as steps.<id>.<name>; they must match the outputs
	// the catalog declares (Outputs of the step type). The engine bounds
	// their size.
	Outputs map[string]any
	// Outcome is steps.<id>.outcome, one of the step type's Outcomes, ""
	// for types without outcomes.
	Outcome string
	// Preview is what an action wrote, or would write in a dry run.
	Preview *Preview
	// Note is a sentence for people about what the step did, "" for none.
	Note string
	// Watch tells the waits that name this step what to watch; nil when the step
	// opened or posted nothing that events can happen on.
	Watch *Watch
}

// Watch is what the watcher looks at for a step's comment or pull request.
// Both are in the step's Target repository; the engine records which, and
// reads them through that repository's connection.
type Watch struct {
	// CommentID and Since: a thumbs-up on the comment counts only when it
	// was given at or after Since, the time the comment's current text was
	// written (forge.Comment.UpdatedAt of the upsert).
	CommentID int64     `json:"comment_id,omitempty"`
	Since     time.Time `json:"since,omitzero"`
	// Pull is the number of a pull request the step opened in its Target
	// repository: commands, feedback and events on it reach the run.
	Pull int `json:"pull,omitempty"`
}

// Preview is what an action wrote or would write, in the shape of the job
// preview, so the job and run pages show both alike.
type Preview struct {
	Kind      string           `json:"kind"`
	Verdict   string           `json:"verdict,omitempty"`
	Title     string           `json:"title,omitempty"`
	Body      string           `json:"body"`
	Comments  []PreviewComment `json:"comments,omitempty"`
	Labels    []string         `json:"labels,omitempty"`
	Assignees []string         `json:"assignees,omitempty"`
	IssueType string           `json:"issue_type,omitempty"`
	// Posted is true when the action wrote anything to the forge; only
	// such steps get an outcome check.
	Posted        bool          `json:"posted"`
	AlreadyPosted bool          `json:"already_posted,omitempty"`
	URL           string        `json:"url,omitempty"`
	Notes         []string      `json:"notes,omitempty"`
	Files         []PreviewFile `json:"files,omitempty"`
	Branch        string        `json:"branch,omitempty"`
	Commit        string        `json:"commit,omitempty"`
}

// PreviewComment is an inline comment of a review preview.
type PreviewComment struct {
	Path      string `json:"path"`
	Line      int    `json:"line"`
	StartLine int    `json:"start_line,omitempty"`
	Body      string `json:"body"`
}

// PreviewFile is one committed path of a Preview.
type PreviewFile struct {
	Path    string `json:"path"`
	Deleted bool   `json:"deleted,omitempty"`
}

// AgentStep is a step that runs the model in a job. The engine queues the
// job (owner "engine", the step type's kit as the job's kit), asks
// Prepare for the spec when the runner fetches it, checks the result
// against ResultSchema when it is posted and again before Finalize.
type AgentStep interface {
	// Prepare is the step's part of the runner spec: subject, refs, inputs,
	// the tool set asked for, the repository checked out and what its
	// commit is (jobs.CheckoutRef, which decides on the run tool). It may
	// read the forge. A *SkipError skips the step.
	Prepare(ctx context.Context, env Env) (jobs.Prepared, error)
	// ResultSchema is the JSON Schema of the job's result.
	ResultSchema(env Env) (json.RawMessage, error)
	// Finalize turns the validated result, the runner's report and the
	// uploaded change set into vetted outputs and an outcome: labels the
	// repository has, assignable users, files that may be committed.
	Finalize(ctx context.Context, env Env, res AgentResult) (Result, error)
}

// Phased is the optional part of an AgentStep whose kit has several kinds
// of job (fix's plan, implement and feedback).
type Phased interface {
	Phase() string
}

// Wording is the optional part of an AgentStep that names its job's work in
// the sentence of a job that ran out of steps ("The review was not finished
// after 80 steps. Raise the steps for pull request reviews under Settings"),
// as jobs.Wording does for an Owner. Without it the sentence says "job" and
// the kit's id.
type Wording interface {
	StepsWording() (what, setting string)
}

// InputChecker is the optional part of a step type with rules for its inputs
// that the catalog cannot state (review.post's layouts must only use the
// placeholders the review offers). The engine asks when a workflow is
// saved, so a bad value is refused there instead of surfacing in a run.
type InputChecker interface {
	// CheckInputs judges the step's inputs as written in the definition
	// (templates not resolved), and returns a problem per input it
	// refuses.
	CheckInputs(with map[string]any) []InputProblem
}

// InputProblem is one input an InputChecker refuses, with a sentence for
// the admin.
type InputProblem struct {
	Input   string
	Message string
}

// AgentResult is what the job delivered.
type AgentResult struct {
	JobID  string
	Result json.RawMessage
	Runner RunnerReport
	// Changes is the change set an editing job uploaded, nil for none.
	// Finalize hands it on as the changes output with ChangesRef. The
	// engine has checked that its base_sha is Checkout, so a step may
	// commit on top of it.
	Changes *jobapi.ChangeSet
	// Checkout is the commit the server pinned the runner's checkout to
	// (Prepared.Refs.HeadSHA of the attempt that delivered the result), ""
	// when Prepare pinned none. It is the server's record, not the
	// runner's word.
	Checkout string
}

// RunnerReport is what the runner said about the job beside the result.
type RunnerReport struct {
	RunTool bool
	// RunCalls counts the run tool calls the model made. Like RunTool it is
	// the runner's word, not the model's.
	RunCalls     int
	ChangedFiles int
}

// Changes is a change set as an action that commits it gets it. Repository
// is the id of the repository the job that made it was given a clone token
// for, as the job's row recorded it when the runner fetched its spec: the
// server's record, never the runner's word or a workflow input. The files
// fit that repository alone, so a step commits them there or nowhere.
type Changes struct {
	Set        *jobapi.ChangeSet
	Repository string
}

// ChangesRef is the value of a changes output: a reference to the change
// set the engine keeps until the step that consumes it finished or the run
// ended. Env.Changes reads it back.
func ChangesRef(jobID string, cs *jobapi.ChangeSet) map[string]any {
	return map[string]any{"kind": "changes", "job_id": jobID, "base_sha": cs.BaseSHA, "files": len(cs.Files)}
}

// ChangesJob returns the job a changes value refers to.
func ChangesJob(ref any) (string, bool) {
	m, ok := ref.(map[string]any)
	if !ok || m["kind"] != "changes" {
		return "", false
	}
	id, ok := m["job_id"].(string)
	return id, ok && id != ""
}

// ActionStep is a step the server runs itself. Run may be called again
// after a crash or a retryable error, so it must be safe to repeat: before
// an external write that must not happen twice it saves what it is about to
// do in the claim, and on the next try it reads the claim back and finds
// out whether the write happened.
type ActionStep interface {
	Run(ctx context.Context, env Env, claim *Claim) (Result, error)
}

// Claim is an action's small durable document on its step row.
type Claim struct {
	raw  json.RawMessage
	save func(ctx context.Context, raw json.RawMessage) error
}

// NewClaim returns a claim holding raw ("" for none) that save persists.
func NewClaim(raw json.RawMessage, save func(ctx context.Context, raw json.RawMessage) error) *Claim {
	return &Claim{raw: raw, save: save}
}

// MaxClaimBytes bounds a claim.
const MaxClaimBytes = 16 << 10

// ErrStopped is what Claim.Save answers once the run stopped (a person
// cancelled it, a newer run replaced it): the action must not write.
var ErrStopped = errors.New("steps: the run has stopped")

// Load decodes the claim into v; false when nothing was saved yet.
func (c *Claim) Load(v any) (bool, error) {
	if len(c.raw) == 0 {
		return false, nil
	}
	return true, json.Unmarshal(c.raw, v)
}

// Save stores v durably before it returns. Write to the forge only after
// a nil error; ErrStopped means the run stopped and nothing may be written.
func (c *Claim) Save(ctx context.Context, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if len(raw) > MaxClaimBytes {
		return fmt.Errorf("steps: a claim of %d bytes is larger than %d", len(raw), MaxClaimBytes)
	}
	if err := c.save(ctx, raw); err != nil {
		return err
	}
	c.raw = raw
	return nil
}

// SkipError skips the step with a sentence for people; steps that need its
// outputs are skipped too.
type SkipError struct{ Reason string }

func (e *SkipError) Error() string { return e.Reason }

// Skip returns a *SkipError.
func Skip(format string, args ...any) error { return &SkipError{Reason: fmt.Sprintf(format, args...)} }

// FailError fails the step for good. Reason is shown to people and must be
// a plain sentence; Err is only logged.
type FailError struct {
	Reason string
	Err    error
}

func (e *FailError) Error() string {
	if e.Err != nil {
		return e.Reason + ": " + e.Err.Error()
	}
	return e.Reason
}

func (e *FailError) Unwrap() error { return e.Err }

// Fail returns a *FailError.
func Fail(reason string, err error) error { return &FailError{Reason: reason, Err: err} }

// RetryError asks for another try after a backoff (at least until the
// forge's rate limit lifts when Err carries one). After a few tries the
// step fails with Reason.
type RetryError struct {
	Reason string
	Err    error
}

func (e *RetryError) Error() string {
	if e.Err != nil {
		return e.Reason + ": " + e.Err.Error()
	}
	return e.Reason
}

func (e *RetryError) Unwrap() error { return e.Err }

// Retry returns a *RetryError.
func Retry(reason string, err error) error { return &RetryError{Reason: reason, Err: err} }

// Any other error from a step is retried when forge.Transient says so and
// fails the step otherwise, with a sentence that names the step; the error
// itself only reaches the log.

// OutcomeChecker is the optional part of a step type whose writes are
// worth following up: what became of a review, whether a label stayed.
// The engine asks once per step that wrote for real (Preview.Posted, not a
// dry run), OutcomeDelay after it finished, and stores the answer on the
// step's row. It only reads the forge. A step that decides what other
// steps write (triage chooses, forge.comment, forge.add_labels and the rest
// write) has the check as well: it is due OutcomeDelay after the first
// step that took its outputs wrote for real, Done.Writes names them, and
// there is still one check for all of them.
type OutcomeChecker interface {
	// CheckOutcome answers a JSON object of the step type's own shape;
	// forge.ErrNotFound when the item is gone, other errors are tried
	// again later.
	CheckOutcome(ctx context.Context, env Env, done Done) (json.RawMessage, error)
	// SummarizeOutcomes aggregates answers of CheckOutcome, oldest first.
	SummarizeOutcomes(outcomes []json.RawMessage) (json.RawMessage, error)
}

// Done is a finished step as an outcome check sees it.
type Done struct {
	Outputs    map[string]any
	Outcome    string
	Preview    *Preview
	FinishedAt time.Time
	// Writes are the steps of the same run that took this step's outputs and
	// wrote to the forge for real, oldest first. A step that decides what
	// others write (triage) is checked once for all of them.
	Writes []Write
}

// Write is a step that wrote to the forge on the strength of another
// step's outputs.
type Write struct {
	StepID     string
	Uses       string
	Outputs    map[string]any
	Preview    *Preview
	FinishedAt time.Time
}

// TriggerObserver is the optional part of a step type that acts on the forge
// when a trigger of a workflow using it was settled: review removes the
// handle's review request for a head it already reviewed. The engine itself
// reacts to commands and assignments (eyes, thumbs-up, confused); this is for
// what goes beyond. It is never called for dry runs, its errors only reach the
// log, and it must return quickly.
type TriggerObserver interface {
	TriggerSettled(ctx context.Context, t Trigger)
}

// Trigger is a settled trigger.
type Trigger struct {
	Verdict    Verdict
	Workflow   string
	Repository forge.Repository
	Forge      forge.Forge
	Event      forge.Event
	// RunState is the state of the run the trigger started or found; ""
	// for a refused trigger.
	RunState string
}

// StartChecker is the optional part of a step type that can tell, before a
// run starts, that it has nothing to do: the triage step type knows an
// issue that carries its comment was triaged before, whatever the database
// remembers. The engine asks once per step type of a workflow whose
// automatic trigger matched, after the free conditions and before the run
// is inserted, so nothing is queued and no model is asked. Commands and
// admin runs are never asked. A reason refuses the trigger quietly (the
// event is logged and no run is stored); an error is retried like any
// transient forge trouble.
type StartChecker interface {
	CheckStart(ctx context.Context, s StartCheck) (refuse string, err error)
}

// StartCheck is what a StartChecker sees.
type StartCheck struct {
	Repository forge.Repository
	Forge      forge.Forge
	Event      forge.Event
	Subject    forge.Subject
	// Inputs are the step's inputs as written in the definition: templates
	// are not resolved, so a step type reads only literal ones.
	Inputs map[string]any
}

// Verdict is what came of a trigger.
type Verdict string

// Verdicts.
const (
	// VerdictQueued: the trigger started a run.
	VerdictQueued Verdict = "queued"
	// VerdictExists: a run with the same dedupe key exists already.
	VerdictExists Verdict = "exists"
	// VerdictRefused: the trigger matched but starts nothing (a run is in
	// progress and if_running is skip, the condition said no).
	VerdictRefused Verdict = "refused"
)

// Registry holds the step implementations by catalog step type id.
type Registry struct {
	catalog *workflow.Catalog
	agents  map[string]AgentStep
	actions map[string]ActionStep
}

// NewRegistry returns an empty registry for the step types of c.
func NewRegistry(c *workflow.Catalog) *Registry {
	return &Registry{catalog: c, agents: map[string]AgentStep{}, actions: map[string]ActionStep{}}
}

// Catalog returns the catalog the registry serves.
func (r *Registry) Catalog() *workflow.Catalog { return r.catalog }

// Register adds the implementation of step type id. It must be an
// AgentStep for agent types and an ActionStep for actions.
func (r *Registry) Register(id string, impl any) error {
	st, ok := r.catalog.Step(id)
	if !ok {
		return fmt.Errorf("steps: %q is not a step type of the catalog", id)
	}
	switch st.Kind {
	case workflow.KindAgent:
		a, ok := impl.(AgentStep)
		if !ok {
			return fmt.Errorf("steps: %q is an agent step type, its implementation must be a steps.AgentStep", id)
		}
		r.agents[id] = a
	case workflow.KindAction:
		a, ok := impl.(ActionStep)
		if !ok {
			return fmt.Errorf("steps: %q is an action step type, its implementation must be a steps.ActionStep", id)
		}
		r.actions[id] = a
	default:
		return fmt.Errorf("steps: %q has the unknown kind %q", id, st.Kind)
	}
	return nil
}

// Has reports whether step type id has an implementation.
func (r *Registry) Has(id string) bool {
	_, a := r.agents[id]
	_, b := r.actions[id]
	return a || b
}

// Agent returns the implementation of agent step type id.
func (r *Registry) Agent(id string) (AgentStep, bool) {
	a, ok := r.agents[id]
	return a, ok
}

// Action returns the implementation of action step type id.
func (r *Registry) Action(id string) (ActionStep, bool) {
	a, ok := r.actions[id]
	return a, ok
}

// Impl returns the implementation of step type id, agent or action.
func (r *Registry) Impl(id string) (any, bool) {
	if a, ok := r.agents[id]; ok {
		return a, true
	}
	if a, ok := r.actions[id]; ok {
		return a, true
	}
	return nil, false
}
