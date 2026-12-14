package features

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/featurekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
)

// Mode is how a feature acts on a repository.
type Mode string

// Modes. The values are stored in repo_features.mode and sent by the API.
const (
	ModeOff     Mode = "off"
	ModeSuggest Mode = "suggest"
	ModeApply   Mode = "apply"
)

// DefaultMode applies when a repository has no row for a feature.
const DefaultMode = ModeSuggest

// Valid reports whether m is a known mode.
func (m Mode) Valid() bool { return m == ModeOff || m == ModeSuggest || m == ModeApply }

// Feature ids. They are stored in repo_features and jobs, so they never
// change.
const (
	PRReview      = featurekit.PRReviewID
	IssueTriage   = "issue_triage"
	BugEnrichment = "bug_enrichment"
	FixIssue      = featurekit.FixIssueID
)

// Phases of a fix_issue job (Trigger.Phase, Job.Phase, jobs.phase). Other
// features leave the phase empty.
const (
	PhasePlan      = featurekit.PhasePlan
	PhaseImplement = featurekit.PhaseImplement
	PhaseFeedback  = featurekit.PhaseFeedback
)

// Info describes a feature for the UI.
type Info struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Description string `json:"description"`
	Modes       []Mode `json:"modes"`
	// DefaultOptions is the options object with every key at its default,
	// so the UI can show what an empty options object means.
	DefaultOptions json.RawMessage `json:"default_options,omitempty"`
	// DefaultMaxSteps is the steps a job of the feature gets while the
	// job_max_steps setting does not name it; filled in by List from the
	// feature's kit, 0 for a feature without one.
	DefaultMaxSteps int `json:"default_max_steps,omitempty"`
	// Backfill is true when the feature implements Backfiller; filled in
	// by List.
	Backfill bool `json:"backfill,omitempty"`
}

// DefaultMaxSteps returns the default steps of feature id's kit, false
// when the feature has no kit.
func DefaultMaxSteps(id string) (int, bool) {
	k, ok := featurekit.Lookup(id)
	if !ok {
		return 0, false
	}
	return k.DefaultMaxSteps(), true
}

// AllModes is what every built-in feature supports.
func AllModes() []Mode { return []Mode{ModeOff, ModeSuggest, ModeApply} }

// Infos of the built-in features. Implementations return these from Info,
// and Builtin lists them as planned until they are implemented.
var (
	PRReviewInfo = Info{ID: PRReview, Label: "Pull request review",
		Description: "Reviews each new head commit of a pull request with inline comments. Never approves. suggest and apply both post the review; only apply may request changes.",
		Modes:       AllModes()}
	IssueTriageInfo = Info{ID: IssueTriage, Label: "Issue triage",
		Description: "Suggests a type, labels from the repository's own, likely duplicates and an assignee for new issues. apply also sets the labels, the assignee and the issue type.",
		Modes:       AllModes()}
	BugEnrichmentInfo = Info{ID: BugEnrichment, Label: "Bug enrichment",
		Description: "Comments on bug reports with missing information, suspected files and commits, and, when reproduction is on, a reproduction verdict. apply also sets reproduced or cannot-reproduce labels.",
		Modes:       AllModes()}
	FixIssueInfo = Info{ID: FixIssue, Label: "Fix issue",
		Description: "Assign the assistant account to an issue or comment /oak fix: it posts a short plan, and once a maintainer approves with a thumbs-up or /oak approve it opens a pull request and answers review feedback. suggest stops after the plan; apply writes the code.",
		Modes:       AllModes()}
)

// Feature is one thing the addon does for a repository. The server side
// lives here and in the feature's package; the runner side (prompt, tool
// set) lives in package featurekit, which the runner can import.
//
// The jobs package drives a Feature: Triggers when the poller reports an
// event, ManualTrigger for the admin API, Prepare when the runner asks for
// its spec, Publish after the runner delivered a result that passed
// ResultSchema.
type Feature interface {
	Info() Info

	// Triggers says which jobs ev creates on repo; mode is never off
	// (the caller skips those) and options are the repository's feature
	// options (JSON object, possibly empty). It may call the forge (the
	// bot's own login, a commenter's permission) and react to a command
	// comment. An error is logged by the caller and the event is dropped
	// for this feature, so return one only for a forge failure.
	Triggers(ctx context.Context, f forge.Forge, repo forge.Repository, ev forge.Event, mode Mode, options json.RawMessage) ([]Trigger, error)

	// ManualTrigger is the job for an explicit request from the admin API
	// on issue or pull request number. Filters a person would not expect
	// (drafts, the bot's own pull requests) do not apply. forge.ErrNotFound
	// when the number does not exist or does not fit the feature.
	ManualTrigger(ctx context.Context, f forge.Forge, repo forge.Repository, number int) (Trigger, error)

	// Prepare runs on the server when the runner asks for its spec: it
	// fetches the subject and builds the prompt inputs. A *SkipError ends
	// the job as cancelled (for example a closed pull request).
	Prepare(ctx context.Context, f forge.Forge, repo forge.Repository, job Job) (Prepared, error)

	// ResultSchema is the JSON Schema the result must match, the same one
	// the runner's kit uses (featurekit).
	ResultSchema() json.RawMessage

	// ValidateOptions checks a repository's options object for this
	// feature before the admin API stores it. Unknown keys and values out
	// of range are errors whose text is shown to the admin. Triggers,
	// Prepare and Publish still parse stored options leniently, so options
	// written by an older version never stop a feature.
	ValidateOptions(options json.RawMessage) error

	// Publish validates and sanitizes result (already checked against
	// ResultSchema) and writes it to the forge, or with dryRun only
	// renders what it would write. The Preview is stored on the job either
	// way. Wrap errors that retrying cannot fix with Permanent. Preview's
	// FollowUps ask for jobs of other features on the same subject; the
	// jobs package queues them after a real publish (see FollowUp).
	Publish(ctx context.Context, f forge.Forge, repo forge.Repository, job Job, result json.RawMessage, dryRun bool) (Preview, error)
}

// OutcomeChecker is a Feature whose published results people keep or
// undo. The jobs package calls CheckOutcome once per published job, a
// while after it was published (jobs.OutcomeDelay), and stores the answer
// on the job; SummarizeOutcomes turns the stored answers of one
// repository into what the admin API shows. Both are optional: a feature
// that does not implement them gets no outcome.
type OutcomeChecker interface {
	// CheckOutcome reads what became of job's published result (preview
	// is what Publish wrote, result the validated result). It answers a
	// JSON object of the feature's own shape. forge.ErrNotFound when the
	// subject is gone; other errors are retried later.
	CheckOutcome(ctx context.Context, f forge.Forge, repo forge.Repository, job Job, result json.RawMessage, preview Preview) (json.RawMessage, error)
	// SummarizeOutcomes aggregates outcomes (oldest first), each one
	// CheckOutcome answered, into a JSON object for the admin API.
	SummarizeOutcomes(outcomes []json.RawMessage) (json.RawMessage, error)
}

// Watcher is a Feature that waits for things the forge reports through no
// event: who reacted to a comment, what reviewers wrote on a pull request.
type Watcher interface {
	// Watch is called after every poll of repo while the feature is not
	// off there. It reads what it is waiting for (reactions on a plan,
	// feedback on its pull request) and returns the jobs that are due. It
	// must stay cheap: a bounded number of forge reads per waiting item,
	// nothing when nothing waits. Triggers go through the normal dedupe
	// path, so returning the same one on every poll is harmless. A
	// transient forge error makes the caller try again on the next poll.
	Watch(ctx context.Context, f forge.Forge, repo forge.Repository, mode Mode, options json.RawMessage) ([]Trigger, error)
}

// Backfiller is a Feature that can run on what a repository already had
// before OakAssistant watched it. The poller's first poll emits nothing,
// so without a backfill a feature only ever sees new items. The jobs
// package asks for the candidates, leaves out subjects that have a job of
// the feature already, and queues the ones an admin picked.
type Backfiller interface {
	// BackfillCandidates lists the subjects a backfill may queue a job
	// for, newest first; truncated reports a listing cut at the forge's
	// page cap. Each Trigger's Key must be the key the feature's automatic
	// trigger gives the same subject, so the dedupe key keeps a backfilled
	// subject from also being run automatically, and the other way round.
	BackfillCandidates(ctx context.Context, f forge.Forge, repo forge.Repository) (candidates []BackfillCandidate, truncated bool, err error)
}

// BackfillCandidate is one subject a backfill may cover, with what the UI
// shows to help pick.
type BackfillCandidate struct {
	Trigger   Trigger
	Author    string
	Labels    []string
	CreatedAt time.Time
}

// Trigger is one job a Feature wants for an event.
type Trigger struct {
	Subject forge.Subject
	// HeadSHA pins the job to a commit; "" for issue jobs.
	HeadSHA string
	// Key is the last part of the dedupe key: the head SHA for reviews,
	// the event's TriggerID for features that run once per change.
	Key string
	// Title and URL are shown in the job list.
	Title, URL string
	// Manual marks an explicit request (a comment command, the admin API).
	// It may rerun a failed or cancelled job with the same key; automatic
	// triggers never touch an existing job.
	Manual bool
	// Rerun lets a trigger that is not Manual rerun a failed or cancelled
	// job with the same key all the same: an explicit request whose sender
	// the event does not name, so it stays under the flood caps (a review
	// request).
	Rerun bool
	// Phase is stored on the job and handed back in Job.Phase; a feature
	// whose jobs come in kinds (fix_issue: plan, implement, feedback) names
	// the kind here. Author overrides the event's author for the flood caps
	// and the job list when the trigger knows better who asked (the person
	// who approved a plan).
	Phase  string
	Author string
}

// ExistingJobObserver is an optional interface of a Feature that wants to
// hear when one of its triggers started nothing because the job for its
// key exists already.
type ExistingJobObserver interface {
	// TriggerExists is called from the Sink for such a trigger. finished
	// is true when the existing job has ended, so nothing more will be
	// published for it. It has no result: whatever it does is a courtesy
	// that must not hold up the event.
	TriggerExists(ctx context.Context, fg forge.Forge, repo forge.Repository, ev forge.Event, finished bool)
}

// QueuedObserver is an optional interface of a Feature that wants to hear
// when one of its event triggers became a job: a new one, or a failed one
// queued again. Triggers can't know this, since the dedupe key and the
// flood caps are checked after it returns.
type QueuedObserver interface {
	// TriggerQueued is called from the Sink once the job for t is queued.
	// Like TriggerExists it returns nothing: a reaction that fails to land
	// must not hold up the event. A redelivered event whose job exists
	// does not call it again.
	TriggerQueued(ctx context.Context, fg forge.Forge, repo forge.Repository, ev forge.Event, t Trigger)
}

// JobEndObserver is an optional interface of a Feature that keeps state of
// its own across jobs (fix_issue's runs) and must hear when a job ended
// without publishing: Publish is never called for a job that failed,
// timed out, was cancelled or ran out of steps, so without this hook the
// feature would wait for it forever.
type JobEndObserver interface {
	// JobEnded is called once per move of a real (not dry run) job into
	// failed or cancelled, after the move was committed, never for done and
	// never for a failure that will be retried automatically. reason is the
	// job's stored error: a plain sentence without secrets, possibly longer
	// than a comment should quote, and possibly a SkipError reason the
	// feature itself returned. job.Mode is the repository's current mode,
	// which is never off (the call is left out then), and job.Changes is
	// nil. It is a courtesy, bounded by a timeout: an error is only logged,
	// and nothing calls it again after a crash or a failure. Package jobs
	// leaves it out while another job of the feature on the same subject is
	// still live, since that job will speak for the subject.
	JobEnded(ctx context.Context, fg forge.Forge, repo forge.Repository, job Job, reason string) error
}

// Job is a feature's view of one job row.
type Job struct {
	ID      string
	Feature string
	// Mode is the mode in effect: the repository's current mode when
	// publishing for real, the job's stored mode on a dry run.
	Mode    Mode
	Options json.RawMessage
	Subject forge.Subject
	HeadSHA string
	// Event is the triggering event; zero for manual jobs.
	Event  forge.Event
	DryRun bool
	// Previous is the last published result of this feature on the same
	// subject, if any.
	Previous *PreviousRun
	// ParentJobID is set when the job is a follow-up of another job.
	ParentJobID string
	// Runner is what the runner itself reported about the run; zero
	// before a result arrived.
	Runner RunnerReport
	// PublishedAt is when the result was published; set only for
	// CheckOutcome, zero everywhere else.
	PublishedAt time.Time
	// Phase is the Trigger.Phase the job was queued with.
	Phase string
	// Changes are the files the runner uploaded for this attempt, nil when
	// it uploaded none; set for Publish only. They are data from a
	// container that ran model-driven code: a publisher validates every
	// path and size again before writing any of it.
	Changes *jobapi.ChangeSet
}

// RunnerReport is what the runner process, not the model, reported about
// a run. The model's result can claim anything; this cannot be steered by
// repository content, so a publisher trusts it over the result.
type RunnerReport struct {
	// RunTool is true when the run tool was offered: the spec asked for
	// it and the runner's privilege separation was active.
	RunTool bool
	// RunCalls counts the run tool calls the model made.
	RunCalls int
	// ChangedFiles is how many files the runner said it uploaded before
	// the result. Job.Changes is what the server actually stored; a
	// publisher that sees the two disagree knows an upload went missing.
	ChangedFiles int
}

// FollowUp asks for a job of another feature on the same subject once a
// result was published, for example issue_triage asking for
// bug_enrichment when it classified a bug. The jobs package queues it
// through the normal dedupe path as an automatic trigger, only when the
// target feature is not off on the repository, never for the feature that
// asked, and never from a job that is itself a follow-up, so a chain can
// not grow past one step or loop.
type FollowUp struct {
	Feature string `json:"feature"`
	// Key is the last part of the target job's dedupe key. Use the key the
	// target feature's own automatic trigger uses for the same situation,
	// so both paths yield one job.
	Key string `json:"key"`
	// Reason is shown in the preview and the job's events.
	Reason string `json:"reason"`
}

// PreviousRun is an earlier published job on the same subject.
type PreviousRun struct {
	JobID   string
	HeadSHA string
	Result  json.RawMessage
}

// Prepared is what Prepare contributes to the runner's spec. The jobs
// package adds the clone URL and token, the model, limits and the schema.
type Prepared struct {
	Subject  jobapi.Subject
	Comments []jobapi.Comment
	// Refs: HeadSHA, HeadRef, BaseSHA, BaseRef, DefaultRef, DefaultSHA.
	// The jobs package fills in the default branch where a feature left
	// DefaultSHA empty.
	Refs    jobapi.Repo
	Inputs  json.RawMessage
	ToolSet string
	// MaxChangedFiles caps the files an editing job may upload; 0 takes the
	// runner's default.
	MaxChangedFiles int
}

// Preview is what the publisher wrote, or would write on a dry run.
type Preview struct {
	// Kind is "review", "comment", "plan" (fix_issue's plan comment),
	// "pull" (a pull request it opened) or "feedback" (its answers to
	// reviewers).
	Kind    string `json:"kind"`
	Verdict string `json:"verdict,omitempty"`
	// Title is the pull request's title for Kind "pull"; Body is then its
	// description alone.
	Title    string           `json:"title,omitempty"`
	Body     string           `json:"body"`
	Comments []PreviewComment `json:"comments,omitempty"`
	Labels   []string         `json:"labels,omitempty"`
	// Assignees replaces the subject's assignees when set.
	Assignees []string `json:"assignees,omitempty"`
	// IssueType is the issue type set on the subject, by name.
	IssueType string `json:"issue_type,omitempty"`
	// Posted is true when the publish wrote anything to the forge: the
	// comment or review, or labels, assignees or an issue type without
	// one. It is false on a dry run, when the forge already had it, and
	// when nothing was written. Package jobs records a published job
	// (published_mode, outcome checks) only when it is true.
	Posted        bool   `json:"posted"`
	AlreadyPosted bool   `json:"already_posted,omitempty"`
	URL           string `json:"url,omitempty"`
	// NoComment marks a Body that was rendered but deliberately not
	// posted because of the repository's options (issue triage's comment
	// option); Body still shows what it would have said, and the other
	// changes were made as usual.
	NoComment bool `json:"no_comment,omitempty"`
	// Notes say what sanitizing changed (folded comments, cut text,
	// dropped labels and users).
	Notes []string `json:"notes,omitempty"`
	// FollowUps are jobs of other features this result asks for; on a dry
	// run they are only shown.
	FollowUps []FollowUp `json:"follow_ups,omitempty"`
	// Files are the paths a "pull" or "feedback" publish committed (or
	// would commit), Branch the branch they went to and Commit the new
	// commit; empty for everything else.
	Files  []PreviewFile `json:"files,omitempty"`
	Branch string        `json:"branch,omitempty"`
	Commit string        `json:"commit,omitempty"`
}

// PreviewFile is one committed path of a Preview.
type PreviewFile struct {
	Path    string `json:"path"`
	Deleted bool   `json:"deleted,omitempty"`
}

// PreviewComment is an inline comment of a review preview.
type PreviewComment struct {
	Path      string `json:"path"`
	Line      int    `json:"line"`
	StartLine int    `json:"start_line,omitempty"`
	Body      string `json:"body"`
}

// SkipError ends a job as cancelled with a plain-language reason.
type SkipError struct{ Reason string }

func (e *SkipError) Error() string { return e.Reason }

// Skip returns a *SkipError.
func Skip(format string, args ...any) error { return &SkipError{Reason: fmt.Sprintf(format, args...)} }

// PermanentError marks a failure that a retry cannot fix.
type PermanentError struct{ Err error }

func (e *PermanentError) Error() string { return e.Err.Error() }

func (e *PermanentError) Unwrap() error { return e.Err }

// Permanent wraps err as a *PermanentError.
func Permanent(err error) error {
	if err == nil {
		return nil
	}
	return &PermanentError{Err: err}
}

// ErrNotImplemented is returned by planned features.
var ErrNotImplemented = errors.New("features: not implemented yet")

// Registry is the ordered set of features. The UI renders its List, the
// admin API validates modes against it, and the jobs package looks up the
// implementation of a job's feature.
type Registry struct {
	order []Feature
	byID  map[string]Feature
}

// NewRegistry builds a registry. Later features replace earlier ones with
// the same id, so Builtin's planned entries can be overridden by the real
// implementation while keeping their position.
func NewRegistry(fs ...Feature) *Registry {
	r := &Registry{byID: map[string]Feature{}}
	for _, f := range fs {
		id := f.Info().ID
		if _, ok := r.byID[id]; ok {
			i := slices.IndexFunc(r.order, func(o Feature) bool { return o.Info().ID == id })
			r.order[i] = f
		} else {
			r.order = append(r.order, f)
		}
		r.byID[id] = f
	}
	return r
}

// Builtin is the registry of the known features with planned placeholders
// for each, followed by impls (which replace the placeholders).
func Builtin(impls ...Feature) *Registry {
	all := []Feature{Planned(PRReviewInfo), Planned(IssueTriageInfo), Planned(BugEnrichmentInfo), Planned(FixIssueInfo)}
	return NewRegistry(append(all, impls...)...)
}

// List returns the features in display order.
func (r *Registry) List() []Info {
	out := make([]Info, 0, len(r.order))
	for _, f := range r.order {
		info := f.Info()
		info.Modes = slices.Clone(info.Modes)
		info.DefaultOptions = slices.Clone(info.DefaultOptions)
		info.DefaultMaxSteps, _ = DefaultMaxSteps(info.ID)
		_, info.Backfill = f.(Backfiller)
		out = append(out, info)
	}
	return out
}

// Lookup returns the feature with id.
func (r *Registry) Lookup(id string) (Feature, bool) {
	f, ok := r.byID[id]
	return f, ok
}

// Implemented reports whether id has a real implementation.
func (r *Registry) Implemented(id string) bool {
	f, ok := r.byID[id]
	if !ok {
		return false
	}
	_, planned := f.(planned)
	return !planned
}

// ValidateMode checks that feature id exists and supports m.
func (r *Registry) ValidateMode(id string, m Mode) error {
	f, ok := r.byID[id]
	if !ok {
		return fmt.Errorf("unknown feature %q", id)
	}
	if slices.Contains(f.Info().Modes, m) {
		return nil
	}
	return fmt.Errorf("feature %q does not support mode %q", id, m)
}

// Planned is a placeholder for a feature that is listed but not built: it
// accepts modes so the UI can store them, and creates no jobs.
func Planned(info Info) Feature { return planned{info: info} }

type planned struct{ info Info }

func (p planned) Info() Info { return p.info }

func (planned) Triggers(context.Context, forge.Forge, forge.Repository, forge.Event, Mode, json.RawMessage) ([]Trigger, error) {
	return nil, nil
}

func (planned) ManualTrigger(context.Context, forge.Forge, forge.Repository, int) (Trigger, error) {
	return Trigger{}, ErrNotImplemented
}

func (planned) Prepare(context.Context, forge.Forge, forge.Repository, Job) (Prepared, error) {
	return Prepared{}, Permanent(ErrNotImplemented)
}

func (planned) ResultSchema() json.RawMessage { return json.RawMessage(`{"type":"object"}`) }

// ValidateOptions of a planned feature accepts any object: nothing reads
// it yet, and the implementation validates once it exists.
func (planned) ValidateOptions(raw json.RawMessage) error { return requireObject(raw) }

func (planned) Publish(context.Context, forge.Forge, forge.Repository, Job, json.RawMessage, bool) (Preview, error) {
	return Preview{}, Permanent(ErrNotImplemented)
}

// ValidateOptions checks options of feature id; see Feature.ValidateOptions.
func (r *Registry) ValidateOptions(id string, options json.RawMessage) error {
	f, ok := r.byID[id]
	if !ok {
		return fmt.Errorf("unknown feature %q", id)
	}
	if err := requireObject(options); err != nil {
		return err
	}
	return f.ValidateOptions(options)
}

func requireObject(raw json.RawMessage) error {
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(raw, &probe); err != nil || probe == nil {
		return errors.New("options must be a JSON object")
	}
	return nil
}

// ParseOptions decodes stored options for use. They were validated when
// written; an older shape or a typo must not stop a feature, so anything
// that does not decode falls back to the defaults (the zero T).
func ParseOptions[T any](raw json.RawMessage) T {
	var o T
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &o)
	}
	return o
}

// DecodeResult decodes a job result strictly. The result schema forbids
// extra fields, so one here means the result did not come through the
// validated path. what names the result in errors ("the review result").
func DecodeResult[T any](raw json.RawMessage, what string) (T, error) {
	var r T
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&r); err != nil {
		return r, fmt.Errorf("%s cannot be read: %w", what, err)
	}
	if dec.More() {
		return r, fmt.Errorf("%s has data after the JSON object", what)
	}
	return r, nil
}

// DecodeOptions decodes raw into v strictly (unknown keys are errors), for
// ValidateOptions implementations. An empty raw leaves v alone; anything
// else must be one JSON object.
func DecodeOptions(raw json.RawMessage, v any) error {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	if err := requireObject(raw); err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		var syn *json.SyntaxError
		var typ *json.UnmarshalTypeError
		switch {
		case errors.As(err, &typ) && typ.Field != "":
			return fmt.Errorf("%s must be a %s", typ.Field, jsonKind(typ.Type.Kind().String()))
		case errors.As(err, &syn):
			return errors.New("options are not valid JSON")
		}
		// encoding/json names the unknown field in its message.
		return errors.New(strings.TrimPrefix(err.Error(), "json: "))
	}
	return nil
}

func jsonKind(goKind string) string {
	switch goKind {
	case "bool":
		return "boolean"
	case "string":
		return "string"
	case "slice", "array":
		return "list"
	case "float64", "float32", "int", "int64":
		return "number"
	}
	return "value of another type"
}
