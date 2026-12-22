package engine

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// Run states, as stored in runs.state.
const (
	StateRunning   = "running"
	StateWaiting   = "waiting"
	StateDone      = "done"
	StateSkipped   = "skipped"
	StateFailed    = "failed"
	StateCancelled = "cancelled"
)

// OutcomeCommentDeleted is the outcome of a run whose wait watched a
// comment for a thumbs-up and found it deleted.
const OutcomeCommentDeleted = "comment_deleted"

// Step row states beside the run states they share.
const stepCancelled = "cancelled"

// finally_state values.
const (
	finallyPending = "pending"
	finallyDone    = "done"
)

// Changes states of an agent step's row.
const (
	changesHeld     = "held"
	changesRelease  = "release"
	changesReleased = "released"
)

// ErrNotFound means no workflow or run has the id.
var ErrNotFound = errors.New("engine: not found")

// StateError says an operation does not fit the run's or workflow's state;
// Msg is a sentence for people.
type StateError struct{ Msg string }

func (e *StateError) Error() string { return e.Msg }

// Decision is a stored answer to an ask condition.
type Decision struct {
	Yes         bool    `json:"yes"`
	Probability float64 `json:"probability"`
	Reason      string  `json:"reason,omitempty"`
	// Source and Model say which model answered (Answer.Source); Fallback
	// that the decision model was asked first and did not answer.
	Source   string `json:"source,omitempty"`
	Model    string `json:"model,omitempty"`
	Fallback bool   `json:"fallback,omitempty"`
}

// Run is one run as the engine stores it.
type Run struct {
	ID           string
	WorkflowID   string
	Version      int
	RepositoryID string
	Subject      forge.Subject
	DedupeKey    string
	State        string
	FinallyState string
	CondState    string
	Decisions    map[string]Decision
	// Data is {"item": ..., "event": ...}.
	Data        map[string]any
	Automatic   bool
	Author      string
	DryRun      bool
	ParentRunID string
	Outcome     string
	Reason      string
	EndStep     string
	EndEvent    map[string]any
	EndRow      string
	Note        string
	// Problem is a sentence while trouble that will not pass by itself
	// keeps the run from advancing, since ProblemSince; after stuckLimit
	// the current step fails with it.
	Problem      string
	ProblemSince time.Time
	NextAt       time.Time
	// ItemLess marks a run of a workflow whose triggers have no item (a
	// webhook, a schedule, a form): RepositoryID is "" and Subject zero.
	ItemLess  bool
	CreatedAt time.Time
	UpdatedAt time.Time
	EndedAt   time.Time
}

// Live reports whether the run has not ended.
func (r Run) Live() bool { return r.State == StateRunning || r.State == StateWaiting }

// A run without an item has no repository: NULL in the table, "" here.
const runCols = `id, workflow_id, version, COALESCE(repository_id, '') AS repository_id, item_kind, item_number, dedupe_key, state, finally_state,
	cond_state, decisions, data, automatic, author, dry_run, parent_run_id, outcome, reason, end_step, end_event,
	end_row, note, problem, problem_since, next_at, created_at, updated_at, ended_at`

// runListCols cut data down to the item's title and address and what
// StartedByOf reads: the list is polled every few seconds, and an item's
// body can be tens of kilobytes.
var runListCols = strings.Replace(runCols, " data,", ` json_object(
	'item', json_object('title', json_extract(data, '$.item.title'), 'url', json_extract(data, '$.item.url')),
	'event', json_object('name', json_extract(data, '$.event.name'),
		'command', json_object('name', json_extract(data, '$.event.command.name')))) AS data,`, 1)

func scanRun(row interface{ Scan(...any) error }) (Run, error) {
	var r Run
	var kind, decisions, data, endEvent string
	var next, ended, since sql.NullInt64
	var created, updated int64
	err := row.Scan(&r.ID, &r.WorkflowID, &r.Version, &r.RepositoryID, &kind, &r.Subject.Number, &r.DedupeKey, &r.State,
		&r.FinallyState, &r.CondState, &decisions, &data, &r.Automatic, &r.Author, &r.DryRun, &r.ParentRunID, &r.Outcome,
		&r.Reason, &r.EndStep, &endEvent, &r.EndRow, &r.Note, &r.Problem, &since, &next, &created, &updated, &ended)
	if err != nil {
		return Run{}, err
	}
	r.Subject.Pull = kind == itemPull
	r.ItemLess = kind == itemNone
	r.Decisions = map[string]Decision{}
	_ = json.Unmarshal([]byte(decisions), &r.Decisions)
	r.Data = decodeMap(data)
	r.EndEvent = decodeMap(endEvent)
	r.NextAt, r.EndedAt, r.ProblemSince = store.OptTime(next), store.OptTime(ended), store.OptTime(since)
	r.CreatedAt, r.UpdatedAt = store.FromMillis(created), store.FromMillis(updated)
	return r, nil
}

func getRun(ctx context.Context, q store.Querier, id string) (Run, error) {
	r, err := scanRun(q.QueryRowContext(ctx, `SELECT `+runCols+` FROM runs WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Run{}, ErrNotFound
	}
	if err != nil {
		return Run{}, fmt.Errorf("engine: get run %s: %w", id, err)
	}
	return r, nil
}

// stepRow is one row of run_steps.
type stepRow struct {
	ID         string
	RunID      string
	Path       string
	Iteration  string
	StepID     string
	Kind       string
	Uses       string
	State      string
	Outcome    string
	Outputs    map[string]any
	Event      map[string]any
	Preview    json.RawMessage
	Inputs     json.RawMessage
	Claim      json.RawMessage
	Watch      watchRec
	Error      string
	Note       string
	Attempt    int
	Tries      int
	NextAt     time.Time
	JobKey     string
	JobSchema  string
	JobID      string
	Deadline   time.Time
	StartedAt  time.Time
	FinishedAt time.Time
}

// watchRec is a step's steps.Watch as stored, with the repository its
// comment or pull request is in.
type watchRec struct {
	steps.Watch
	RepositoryID string `json:"repository_id,omitempty"`
}

// stuckError is trouble that keeps a run from advancing and will not
// pass by itself (revoked credentials, a repository that is gone); msg is
// a sentence for people.
type stuckError struct{ msg string }

func (e *stuckError) Error() string { return e.msg }

// place is an item of a repository: the same number in another repository
// is another item.
type place struct {
	repoID  string
	subject forge.Subject
}

// Step kinds in run_steps.kind.
const (
	kindUses   = "uses"
	kindWait   = "wait"
	kindRepeat = "repeat"
	kindEnd    = "end"
	// kindBranch rows store the arm the branch took as their outcome,
	// written before any step of the arm starts.
	kindBranch   = "branch"
	kindParallel = "parallel"
	// kindDelay rows wait for their deadline in state waiting while the
	// run stays running: a delay waits for nothing but the clock, so it
	// keeps its flood-cap slot and no event is offered to it.
	kindDelay = "delay"
)

// container reports whether rows of kind hold other steps: a running one
// is where the run is only through the steps inside it.
func container(kind string) bool {
	return kind == kindRepeat || kind == kindBranch || kind == kindParallel
}

func terminal(state string) bool {
	return state == StateDone || state == StateSkipped || state == StateFailed || state == stepCancelled
}

const stepCols = `id, run_id, path, iteration, step_id, kind, uses, state, outcome, outputs, event, preview, inputs, claim,
	watch, error, note, attempt, tries, next_at, job_key, job_schema, job_id, deadline, started_at, finished_at`

func scanStep(row interface{ Scan(...any) error }) (stepRow, error) {
	var s stepRow
	var outputs, event, inputs, claim, watch string
	var preview sql.NullString
	var next, deadline, finished sql.NullInt64
	var started int64
	err := row.Scan(&s.ID, &s.RunID, &s.Path, &s.Iteration, &s.StepID, &s.Kind, &s.Uses, &s.State, &s.Outcome, &outputs,
		&event, &preview, &inputs, &claim, &watch, &s.Error, &s.Note, &s.Attempt, &s.Tries, &next, &s.JobKey, &s.JobSchema, &s.JobID,
		&deadline, &started, &finished)
	if err != nil {
		return stepRow{}, err
	}
	s.Outputs, s.Event = decodeMap(outputs), decodeMap(event)
	if preview.Valid {
		s.Preview = json.RawMessage(preview.String)
	}
	s.Inputs = json.RawMessage(inputs)
	if claim != "" {
		s.Claim = json.RawMessage(claim)
	}
	_ = json.Unmarshal([]byte(watch), &s.Watch)
	s.NextAt, s.Deadline, s.FinishedAt = store.OptTime(next), store.OptTime(deadline), store.OptTime(finished)
	s.StartedAt = store.FromMillis(started)
	return s, nil
}

func listSteps(ctx context.Context, q store.Querier, runID string) ([]stepRow, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+stepCols+` FROM run_steps WHERE run_id = ? ORDER BY started_at, id`, runID)
	if err != nil {
		return nil, fmt.Errorf("engine: list steps: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []stepRow
	for rows.Next() {
		s, err := scanStep(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// state is everything an advance of one run reads.
type state struct {
	run  Run
	def  *workflow.Definition
	name string
	rows map[rowKey]*stepRow
	list []stepRow
}

type rowKey struct{ path, iter string }

func (e *Engine) loadState(ctx context.Context, id string) (*state, error) {
	run, err := getRun(ctx, e.o.DB, id)
	if err != nil {
		return nil, err
	}
	def, name, err := e.definition(ctx, run.WorkflowID, run.Version)
	if err != nil {
		return nil, err
	}
	list, err := listSteps(ctx, e.o.DB, id)
	if err != nil {
		return nil, err
	}
	st := &state{run: run, def: def, name: name, rows: map[rowKey]*stepRow{}, list: list}
	for i := range st.list {
		st.rows[rowKey{st.list[i].Path, st.list[i].Iteration}] = &st.list[i]
	}
	return st, nil
}

// definition returns a version's definition, expanded as it runs, and
// the workflow's name.
func (e *Engine) definition(ctx context.Context, workflowID string, version int) (*workflow.Definition, string, error) {
	return e.definitionTx(ctx, e.o.DB, workflowID, version)
}

func (e *Engine) definitionTx(ctx context.Context, q store.Querier, workflowID string, version int) (*workflow.Definition, string, error) {
	v, name, err := e.versionTx(ctx, q, workflowID, version)
	return v.run, name, err
}

// versionDefs is one stored version as written, which is what the admin
// API shows and exports, and expanded, which is all the engine runs.
type versionDefs struct {
	written, run *workflow.Definition
}

func (e *Engine) versionTx(ctx context.Context, q store.Querier, workflowID string, version int) (versionDefs, string, error) {
	var raw, name string
	if d, ok := e.defs.Load(defKey{workflowID, version}); ok {
		if v, ok := d.(versionDefs); ok {
			// Versions never change, only the workflow's name can.
			err := q.QueryRowContext(ctx, `SELECT name FROM workflows WHERE id = ?`, workflowID).Scan(&name)
			if errors.Is(err, sql.ErrNoRows) {
				return versionDefs{}, "", fmt.Errorf("engine: workflow %s: %w", workflowID, ErrNotFound)
			}
			return v, name, err
		}
	}
	err := q.QueryRowContext(ctx, `SELECT v.definition, w.name FROM workflow_versions v JOIN workflows w ON w.id = v.workflow_id
		WHERE v.workflow_id = ? AND v.version = ?`, workflowID, version).Scan(&raw, &name)
	if errors.Is(err, sql.ErrNoRows) {
		return versionDefs{}, "", fmt.Errorf("engine: workflow %s has no version %d: %w", workflowID, version, ErrNotFound)
	}
	if err != nil {
		return versionDefs{}, "", err
	}
	written, err := workflow.DecodeJSON([]byte(raw))
	if err != nil {
		return versionDefs{}, "", fmt.Errorf("engine: decode workflow %s version %d: %w", workflowID, version, err)
	}
	// A version is immutable and so are its settings: a run reads the
	// values of the version it pinned, whatever was saved since.
	run, err := workflow.Expand(written, e.catalog)
	if err != nil {
		return versionDefs{}, "", fmt.Errorf("engine: expand workflow %s version %d: %w", workflowID, version, err)
	}
	v := versionDefs{written: written, run: run}
	e.defs.Store(defKey{workflowID, version}, v)
	return v, name, nil
}

// item kinds in runs.item_kind; a run without an item has none.
const (
	itemIssue = "issue"
	itemPull  = "pull"
	itemNone  = ""
)

func kindOf(s forge.Subject) string {
	if s.Pull {
		return itemPull
	}
	return itemIssue
}

func optMillis(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return store.Millis(t)
}

// decodeMap reads a stored JSON object into the plain tree templates work
// on: whole numbers as int64, other numbers as float64. A row that does
// not hold an object reads as empty.
func decodeMap(s string) map[string]any {
	v, err := decodeTree([]byte(s))
	m, ok := v.(map[string]any)
	if err != nil || !ok {
		return map[string]any{}
	}
	return m
}

func decodeTree(raw []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	return normalize(v), nil
}

func normalize(v any) any {
	switch t := v.(type) {
	case map[string]any:
		for k, x := range t {
			t[k] = normalize(x)
		}
		return t
	case []any:
		for i, x := range t {
			t[i] = normalize(x)
		}
		return t
	case json.Number:
		if i, err := t.Int64(); err == nil {
			return i
		}
		f, err := t.Float64()
		if err != nil || math.IsInf(f, 0) {
			return t.String()
		}
		return f
	}
	return v
}

// roundTrip gives v the shape it has after it was stored and read back,
// so a value used right away and one read after a restart are the same.
func roundTrip(v any) (any, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return decodeTree(raw)
}

func encodeJSON(v any) (string, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return "", err
	}
	return strings.TrimSuffix(b.String(), "\n"), nil
}

// mustJSON encodes values the engine built itself, which always encode.
func mustJSON(v any) string {
	s, err := encodeJSON(v)
	if err != nil {
		return "{}"
	}
	return s
}

// StartedBy says what started a run, derived from what the run stored:
// Kind is event, command, webhook, schedule, manual, workflow or backfill;
// Name the event, the command or the trigger's event; Trigger the key of
// the trigger without an item that fired (workflow.TriggerKey), "" for
// others.
type StartedBy struct {
	Kind    string `json:"kind"`
	Name    string `json:"name"`
	Trigger string `json:"trigger,omitempty"`
}

// Kinds of StartedBy.
const (
	StartedByEvent    = "event"
	StartedByCommand  = "command"
	StartedByWebhook  = "webhook"
	StartedBySchedule = "schedule"
	StartedByManual   = "manual"
	StartedByWorkflow = "workflow"
	StartedByBackfill = "backfill"
)

// StartedByOf is what started r.
func StartedByOf(r Run) StartedBy {
	ev, _ := r.Data["event"].(map[string]any)
	name, _ := ev["name"].(string)
	if cmd, ok := ev["command"].(map[string]any); ok {
		if n, _ := cmd["name"].(string); n != "" {
			return StartedBy{Kind: StartedByCommand, Name: n}
		}
	}
	trigger := ""
	if r.ItemLess {
		if _, rest, ok := strings.Cut(r.DedupeKey, "|trigger:"); ok {
			trigger, _, _ = strings.Cut(rest, "|")
		}
	}
	switch {
	case name == "manual":
		return StartedBy{Kind: StartedByManual, Name: name}
	case name == "backfill":
		return StartedBy{Kind: StartedByBackfill, Name: name}
	case r.ParentRunID != "" && r.ItemLess:
		return StartedBy{Kind: StartedByWorkflow, Name: callWorkflowStep}
	case name == workflowStarted || r.ParentRunID != "":
		return StartedBy{Kind: StartedByWorkflow, Name: workflowStarted}
	case name == workflow.EventWebhookReceived:
		return StartedBy{Kind: StartedByWebhook, Name: name, Trigger: trigger}
	case name == workflow.EventScheduleDue:
		return StartedBy{Kind: StartedBySchedule, Name: name, Trigger: trigger}
	case name == workflow.EventManualStarted:
		return StartedBy{Kind: StartedByManual, Name: name, Trigger: trigger}
	}
	return StartedBy{Kind: StartedByEvent, Name: name}
}

// queryIDs runs a query for one text column, never nil. The rows are closed
// when it returns, so the caller may query again on the same transaction.
func queryIDs(ctx context.Context, q store.Querier, query string, args ...any) ([]string, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}
