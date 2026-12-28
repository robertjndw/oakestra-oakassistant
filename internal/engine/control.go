package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// Cancel ends a live run as cancelled on a person's word. Its finally
// steps run, as after any other end; the jobs of its live steps are
// cancelled.
func (e *Engine) Cancel(ctx context.Context, runID, by string) (Run, error) {
	reason := "An admin cancelled the run."
	if by != "" {
		reason = fmt.Sprintf("%s cancelled the run.", by)
	}
	if _, err := e.cancelRun(ctx, runID, StateCancelled, reason, nil, ""); err != nil {
		return Run{}, err
	}
	return getRun(ctx, e.o.DB, runID)
}

// cancelRun ends a live run as cancelled with outcome (a cancel_on case
// name, "cancelled", "replaced", "deleted") in one guarded transaction,
// which also records the event that caused it under triggerID, so a
// redelivered event finds it taken. It reports false when the event was
// taken already.
func (e *Engine) cancelRun(ctx context.Context, runID, outcome, reason string, event map[string]any, triggerID string) (bool, error) {
	st, err := e.loadState(ctx, runID)
	if err != nil {
		return false, err
	}
	if !st.run.Live() {
		return false, &StateError{Msg: fmt.Sprintf("The run has ended already (%s).", st.run.State)}
	}
	var taken bool
	err = e.tx(ctx, "cancel-run", func(tx *sql.Tx) error {
		ok, err := e.cancelTx(ctx, tx, st, outcome, reason, event, triggerID)
		taken = ok
		return err
	})
	if errors.Is(err, errLost) {
		return false, &StateError{Msg: "The run has ended already."}
	}
	if err != nil {
		return false, err
	}
	e.cancelJobs(ctx)
	e.touch(ctx, runID)
	return taken, nil
}

func (e *Engine) cancelTx(ctx context.Context, tx *sql.Tx, st *state, outcome, reason string, event map[string]any, triggerID string) (bool, error) {
	if triggerID != "" {
		ok, err := takeEvent(ctx, tx, st.run.ID, triggerID, "cancel", e.now())
		if err != nil || !ok {
			return false, err
		}
	}
	step, row := currentStep(st)
	ok, err := e.endRunTx(ctx, tx, st, []string{StateRunning, StateWaiting},
		ending{state: StateCancelled, outcome: outcome, reason: reason, step: step, row: row, event: event})
	if err == nil && !ok {
		err = errLost
	}
	return ok, err
}

// takeEvent records that run took the event triggerID; false when it had
// taken it before.
func takeEvent(ctx context.Context, tx *sql.Tx, runID, triggerID, use string, now time.Time) (bool, error) {
	res, err := tx.ExecContext(ctx, `INSERT INTO run_events (run_id, trigger_id, use, created_at) VALUES (?, ?, ?, ?)
		ON CONFLICT DO NOTHING`, runID, triggerID, use, store.Millis(now))
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// currentStep is the step a run is at (run.step) and its row: the live
// step row with an id, else the running repeat.
func currentStep(st *state) (id, row string) {
	for _, r := range st.list {
		if (r.State == StateRunning || r.State == StateWaiting) && !container(r.Kind) && !strings.HasPrefix(r.Path, "finally") {
			return r.StepID, r.ID
		}
	}
	for _, r := range st.list {
		if r.State == StateRunning && container(r.Kind) {
			id, row = r.StepID, r.ID
		}
	}
	return id, row
}

// Retry resumes a failed or cancelled run at the step that ended it,
// keeping the outputs and claims of everything before: an action is tried
// again with its claim, an agent step gets a new job, a wait that timed
// out opens again. A step whose change set was released when the run
// ended is resumed together with the agent step that made it, which then
// makes a new one. Finally runs again after the run's next end. A run an
// end step ended is not retried (it ended on purpose); start a new one.
// Nor is a run of a deleted workflow, or one beside another live run of
// its workflow on the same item, which would make two.
func (e *Engine) Retry(ctx context.Context, runID string) (Run, error) {
	st, err := e.loadState(ctx, runID)
	if err != nil {
		return Run{}, err
	}
	r := st.run
	switch {
	case r.State != StateFailed && r.State != StateCancelled:
		return Run{}, &StateError{Msg: fmt.Sprintf("Only failed or cancelled runs can be retried; this one is %s.", r.State)}
	case r.FinallyState == finallyPending:
		return Run{}, &StateError{Msg: "The run's finally steps are still running; retry once they finished."}
	}
	var end *stepRow
	for i := range st.list {
		if st.list[i].ID == r.EndRow {
			end = &st.list[i]
		}
	}
	if end != nil && end.Kind == kindEnd {
		return Run{}, &StateError{Msg: fmt.Sprintf("The run ended at its end step %s on purpose; start a new run instead.", end.StepID)}
	}
	reset := map[string]bool{}
	for _, row := range st.list {
		if strings.HasPrefix(row.Path, "finally") {
			continue
		}
		switch row.State {
		case stepCancelled:
			reset[row.ID] = true
		case StateFailed:
			s := st.def.StepAt(row.Path)
			if row.ID == r.EndRow || s == nil || s.OnFailure != workflow.OnFailureContinue {
				reset[row.ID] = true
			}
		}
	}
	if end != nil && end.Kind == kindWait {
		reset[end.ID] = true
	}
	// A step that needs a change set the run's end released gets it made
	// again by the agent step that made it.
	held, err := heldJobs(ctx, e.o.DB, runID)
	if err != nil {
		return Run{}, err
	}
	resetProducers(st, held, reset)
	now := store.Millis(e.now())
	var refused *StateError
	err = e.tx(ctx, "retry-run", func(tx *sql.Tx) error {
		refused = nil
		// Checked in the transaction that revives the run, so a trigger
		// cannot start a run on the item in between.
		var deleted sql.NullInt64
		if err := tx.QueryRowContext(ctx, `SELECT deleted_at FROM workflows WHERE id = ?`, r.WorkflowID).Scan(&deleted); err != nil {
			return err
		}
		if deleted.Valid {
			refused = &StateError{Msg: "The run's workflow was deleted, so the run cannot be retried."}
			return nil
		}
		if r.ItemLess {
			// Runs without an item are only exclusive where the workflow
			// says so; with if_running: allow they run side by side.
			if st.def.IfRunning != workflow.IfRunningAllow && !r.DryRun {
				live, err := liveItemLessRuns(ctx, tx, r.WorkflowID)
				if err != nil {
					return err
				}
				if len(live) > 0 {
					refused = &StateError{Msg: fmt.Sprintf("Another run of this workflow (%s) is live and the workflow "+
						"runs one at a time; cancel it first or let it finish, then retry.", live[0])}
					return nil
				}
			}
		} else if !r.DryRun {
			live, err := liveRunsOf(ctx, tx, r.WorkflowID, r.RepositoryID, r.Subject)
			if err != nil {
				return err
			}
			if len(live) > 0 {
				refused = &StateError{Msg: fmt.Sprintf("Another run of this workflow (%s) is already live on #%d; "+
					"cancel it first or let it finish, then retry.", live[0], r.Subject.Number)}
				return nil
			}
		}
		res, err := tx.ExecContext(ctx, `UPDATE runs SET state = 'running', outcome = '', reason = '', end_step = '', end_row = '',
			end_event = '{}', note = '', finally_state = '', ended_at = NULL, next_at = NULL, `+bumpRun+`
			WHERE id = ? AND state IN ('failed', 'cancelled') AND finally_state != 'pending'`, now, runID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return errLost
		}
		for _, row := range st.list {
			if !reset[row.ID] {
				continue
			}
			if err := e.resetRow(ctx, tx, row); err != nil {
				return err
			}
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM run_steps WHERE run_id = ? AND path LIKE 'finally%'`, runID)
		return err
	})
	if errors.Is(err, errLost) {
		return Run{}, &StateError{Msg: "The run changed meanwhile; look again."}
	}
	if err != nil {
		return Run{}, err
	}
	if refused != nil {
		return Run{}, refused
	}
	e.Wake()
	return getRun(ctx, e.o.DB, runID)
}

// heldJobs are the jobs of a run whose change sets are still kept.
func heldJobs(ctx context.Context, q store.Querier, runID string) (map[string]bool, error) {
	rows, err := q.QueryContext(ctx, `SELECT job_id FROM run_jobs WHERE run_id = ? AND job_id != '' AND changes = 'held'`, runID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

// resetRow makes a row run again. An agent row gets the next attempt's
// key; the old key is retired in the ledger, so its job is cancelled and
// its change set released by the key, not by what the row holds now.
func (e *Engine) resetRow(ctx context.Context, tx *sql.Tx, row stepRow) error {
	now := e.now()
	ms := store.Millis(now)
	var err error
	switch {
	case row.Kind == kindWait || row.Kind == kindEnd || row.Kind == kindDelay:
		// A delay starts over with its full time, as a wait opens again.
		_, err = tx.ExecContext(ctx, `DELETE FROM run_steps WHERE id = ?`, row.ID)
	case row.Kind == kindBranch && row.State == StateFailed:
		// Its cases could not be checked, so it took no arm: it decides
		// again. The skipped rows of the other arms only exist for a branch
		// that took one.
		_, err = tx.ExecContext(ctx, `DELETE FROM run_steps WHERE id = ?`, row.ID)
	case row.Kind == kindBranch || row.Kind == kindParallel:
		// A cancelled branch goes on in the arm it took: the outcome is
		// the decision, kept so a retry never takes another arm.
		_, err = tx.ExecContext(ctx, `UPDATE run_steps SET state = 'running', error = '', note = '', next_at = NULL,
			finished_at = NULL, updated_at = ? WHERE id = ?`, ms, row.ID)
	case row.JobKey != "":
		attempt := row.Attempt + 1
		key := jobKey(row.ID, attempt)
		if _, err := tx.ExecContext(ctx, retireJobs+`job_key = ?`, row.JobKey); err != nil {
			return err
		}
		if err := ledgerKey(ctx, tx, key, row.RunID, row.ID, now); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE run_steps SET state = 'running', attempt = ?, job_key = ?, job_id = '', job_schema = '',
			tries = 0, error = '', note = '', outputs = '{}', outcome = '', next_at = NULL, finished_at = NULL, updated_at = ? WHERE id = ?`,
			attempt, key, ms, row.ID)
	default:
		// A new attempt tells a step that keeps a call to an outside
		// service in its claim that a person asked for it again.
		_, err = tx.ExecContext(ctx, `UPDATE run_steps SET state = 'running', attempt = attempt + 1, tries = 0, error = '', note = '',
			outputs = '{}', outcome = '', next_at = NULL, finished_at = NULL, updated_at = ? WHERE id = ?`, ms, row.ID)
	}
	return err
}

// StartRequest is an admin's run of a workflow on one issue or pull
// request.
type StartRequest struct {
	WorkflowID   string
	RepositoryID string
	Subject      forge.Subject
	// DryRun writes nothing to the forge; it may run a disabled workflow.
	DryRun bool
	// By is the admin's login: event.author of the run.
	By string
}

// Start runs a workflow by hand. It is a manual run, never capped, with
// its own key, so it always starts fresh; its event is named "manual". The
// workflow's condition is decided like any run's (a "no" stores a skipped
// run), and if_running applies to real runs.
func (e *Engine) Start(ctx context.Context, req StartRequest) (Run, error) {
	w, err := e.Workflow(ctx, req.WorkflowID)
	if err != nil {
		return Run{}, err
	}
	if !w.Enabled && !req.DryRun {
		return Run{}, &StateError{Msg: "The workflow is switched off; only a dry run can run it."}
	}
	if workflow.IsItemLess(w.run, e.catalog) {
		return Run{}, &StateError{Msg: "The workflow's triggers have no issue or pull request; start it with inputs (and the trigger to start from) instead of a repository and a number."}
	}
	var n int
	if err := e.o.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM workflow_repositories WHERE workflow_id = ? AND repository_id = ?`,
		w.ID, req.RepositoryID).Scan(&n); err != nil {
		return Run{}, err
	}
	if n == 0 {
		return Run{}, &StateError{Msg: "The workflow does not run on this repository."}
	}
	repo, err := e.o.Repos.GetRepository(ctx, req.RepositoryID)
	if err != nil {
		return Run{}, err
	}
	fg, err := e.o.Forges.ForConnection(ctx, repo.ConnectionID)
	if err != nil {
		return Run{}, err
	}
	item, err := e.fetchItem(ctx, fg, repo, req.Subject)
	if err != nil {
		return Run{}, err
	}
	nr := newRun{
		workflow: w, repo: repo, subject: req.Subject, key: dedupeKey(w.ID, repo.ID, req.Subject, "manual:"+store.NewID("")),
		item: item, event: eventData("manual", req.By, item, nil, nil), author: req.By, dryRun: req.DryRun,
	}
	var id string
	err = e.tx(ctx, "start-run", func(tx *sql.Tx) error {
		if open, err := stillOpen(ctx, tx, w.ID, req.DryRun); err != nil {
			return err
		} else if !open {
			return errClosed
		}
		if !req.DryRun {
			live, err := liveRunsOf(ctx, tx, w.ID, repo.ID, req.Subject)
			if err != nil {
				return err
			}
			if len(live) > 0 && w.run.IfRunning == workflow.IfRunningSkip {
				return &StateError{Msg: fmt.Sprintf("A run of this workflow on #%d is in progress.", req.Subject.Number)}
			}
			if err := e.replaceTx(ctx, tx, live); err != nil {
				return err
			}
		}
		var err error
		id, err = e.insertRunTx(ctx, tx, nr)
		return err
	})
	if err != nil {
		return Run{}, err
	}
	e.Wake()
	return getRun(ctx, e.o.DB, id)
}

// errClosed is the refusal when stillOpen says no.
var errClosed = &StateError{Msg: "The workflow was switched off or deleted in the meantime, so no run was started."}

// stillOpen reports whether a workflow may still get a run. It is asked in
// the transaction that inserts the run: a delete since the workflow was read
// has cancelled its live runs already, so a run inserted now would outlive
// it. A dry run may use a workflow that is off.
func stillOpen(ctx context.Context, tx *sql.Tx, workflowID string, dryRun bool) (bool, error) {
	var enabled bool
	err := tx.QueryRowContext(ctx, `SELECT enabled FROM workflows WHERE id = ? AND deleted_at IS NULL`, workflowID).Scan(&enabled)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil && (enabled || dryRun), err
}

// newRun is a run to insert.
type newRun struct {
	workflow  Workflow
	repo      forge.Repository
	subject   forge.Subject
	key       string
	item      map[string]any
	event     map[string]any
	triggerID string
	automatic bool
	author    string
	dryRun    bool
	parent    string
}

func (e *Engine) insertRunTx(ctx context.Context, tx *sql.Tx, nr newRun) (string, error) {
	now := e.now()
	id := store.NewIDAt(store.PrefixRun, now)
	raw, err := encodeJSON(map[string]any{"item": nr.item, "event": nr.event})
	if err != nil {
		return "", err
	}
	kind, number := kindOf(nr.subject), nr.subject.Number
	if nr.repo.ID == "" {
		kind, number = itemNone, 0
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO runs (id, workflow_id, version, repository_id, item_kind, item_number, dedupe_key,
		state, data, automatic, author, dry_run, parent_run_id, created_at, updated_at)
		VALUES (?, ?, ?, NULLIF(?, ''), ?, ?, ?, 'running', ?, ?, ?, ?, ?, ?, ?)`,
		id, nr.workflow.ID, nr.workflow.Version, nr.repo.ID, kind, number, nr.key, raw,
		nr.automatic, clipText(nr.author, 100), nr.dryRun, nr.parent, store.Millis(now), store.Millis(now))
	if err != nil {
		return "", err
	}
	if nr.triggerID != "" {
		if _, err := takeEvent(ctx, tx, id, nr.triggerID, "start", now); err != nil {
			return "", err
		}
	}
	return id, nil
}

// liveRunsOf lists the live real runs of a workflow on one item. A dry run
// writes nothing, so it neither holds up a real run nor is replaced by one.
func liveRunsOf(ctx context.Context, q store.Querier, workflowID, repoID string, s forge.Subject) ([]string, error) {
	return queryIDs(ctx, q, `SELECT id FROM runs WHERE workflow_id = ? AND repository_id = ? AND item_kind = ?
		AND item_number = ? AND state IN ('running', 'waiting') AND dry_run = 0`, workflowID, repoID, kindOf(s), s.Number)
}

// livePeopleRunsOf reports whether one of the live runs of a workflow on an
// item was started by a person (a command, an admin run, a run another
// workflow started on a person's behalf is not one). An automatic start
// must never replace such a run: a comment command always wins over an
// automatic trigger, never the other way round.
func livePeopleRunsOf(ctx context.Context, q store.Querier, workflowID, repoID string, s forge.Subject) (bool, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM runs WHERE workflow_id = ? AND repository_id = ? AND item_kind = ?
		AND item_number = ? AND state IN ('running', 'waiting') AND automatic = 0 AND parent_run_id = ''
		AND dry_run = 0`,
		workflowID, repoID, kindOf(s), s.Number).Scan(&n)
	return n > 0, err
}

// replaceTx cancels runs a newer run replaces (if_running: replace), in
// the transaction that inserts the newer one.
func (e *Engine) replaceTx(ctx context.Context, tx *sql.Tx, ids []string) error {
	for _, id := range ids {
		st, err := e.loadStateTx(ctx, tx, id)
		if err != nil {
			return err
		}
		if _, err := e.cancelTx(ctx, tx, st, "replaced", "A newer run of the workflow replaced it.", nil, ""); err != nil && !errors.Is(err, errLost) {
			return err
		}
	}
	return nil
}

func (e *Engine) loadStateTx(ctx context.Context, tx *sql.Tx, id string) (*state, error) {
	run, err := getRun(ctx, tx, id)
	if err != nil {
		return nil, err
	}
	def, name, err := e.definitionTx(ctx, tx, run.WorkflowID, run.Version)
	if err != nil {
		return nil, err
	}
	list, err := listSteps(ctx, tx, id)
	if err != nil {
		return nil, err
	}
	st := &state{run: run, def: def, name: name, rows: map[rowKey]*stepRow{}, list: list}
	for i := range st.list {
		st.rows[rowKey{st.list[i].Path, st.list[i].Iteration}] = &st.list[i]
	}
	return st, nil
}

// RunStep is one step row for people.
type RunStep struct {
	ID        string
	Path      string
	Iteration string
	StepID    string
	Kind      string
	Uses      string
	State     string
	Outcome   string
	Outputs   map[string]any
	Event     map[string]any
	Preview   json.RawMessage
	Error     string
	// Note is what a finished step says it did, "" for none.
	Note  string
	JobID string
	// Inputs are the step's resolved inputs as stored (bounded), for
	// people to read.
	Inputs json.RawMessage
	// Attempt counts manual retries of the step, from 1.
	Attempt int
	// Deadline is when an open wait times out; zero for other rows.
	Deadline   time.Time
	StartedAt  time.Time
	FinishedAt time.Time
}

// GetRun returns a run.
func (e *Engine) GetRun(ctx context.Context, id string) (Run, error) { return getRun(ctx, e.o.DB, id) }

// RunsOfJobs maps job ids to the runs whose steps queued them. Jobs no run
// owns (from before workflows) are left out. It reads the ledger, not the
// step rows, which forget the job of an earlier attempt.
func (e *Engine) RunsOfJobs(ctx context.Context, jobIDs []string) (map[string]string, error) {
	out := map[string]string{}
	if len(jobIDs) == 0 {
		return out, nil
	}
	args := make([]any, len(jobIDs))
	for i, id := range jobIDs {
		args[i] = id
	}
	rows, err := e.o.DB.QueryContext(ctx, `SELECT job_id, run_id FROM run_jobs WHERE job_id != '' AND job_id IN (?`+
		strings.Repeat(", ?", len(jobIDs)-1)+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var job, run string
		if err := rows.Scan(&job, &run); err != nil {
			return nil, err
		}
		out[job] = run
	}
	return out, rows.Err()
}

// RunSteps returns a run's step rows in the order they started.
func (e *Engine) RunSteps(ctx context.Context, id string) ([]RunStep, error) {
	list, err := listSteps(ctx, e.o.DB, id)
	if err != nil {
		return nil, err
	}
	out := make([]RunStep, 0, len(list))
	for _, r := range list {
		out = append(out, RunStep{ID: r.ID, Path: r.Path, Iteration: r.Iteration, StepID: r.StepID, Kind: r.Kind, Uses: r.Uses,
			State: r.State, Outcome: r.Outcome, Outputs: r.Outputs, Event: r.Event, Preview: r.Preview, Error: r.Error, Note: r.Note,
			JobID: r.JobID, Inputs: r.Inputs, Attempt: r.Attempt, Deadline: r.Deadline, StartedAt: r.StartedAt, FinishedAt: r.FinishedAt})
	}
	return out, nil
}

// WaitMessage is the text an open wait shows above its cases, as openWait
// stored it; "" when it has none.
func (s RunStep) WaitMessage() string {
	var in struct {
		Message string `json:"message"`
	}
	_ = json.Unmarshal(s.Inputs, &in)
	return in.Message
}

// RunFilter narrows ListRuns.
type RunFilter struct {
	WorkflowID   string
	RepositoryID string
	// Subject, when set, keeps the runs of that issue or pull request
	// (with RepositoryID, of that repository's).
	Subject *forge.Subject
	// State keeps the runs in that state.
	State string
	Limit int
}

// ListRuns returns runs, newest first. Their Data holds only what a list
// shows (runListCols); GetRun reads a run in full.
func (e *Engine) ListRuns(ctx context.Context, f RunFilter) ([]Run, error) {
	where, args := []string{"1 = 1"}, []any{}
	if f.WorkflowID != "" {
		where, args = append(where, "workflow_id = ?"), append(args, f.WorkflowID)
	}
	if f.RepositoryID != "" {
		where, args = append(where, "repository_id = ?"), append(args, f.RepositoryID)
	}
	if f.Subject != nil {
		where, args = append(where, "item_kind = ? AND item_number = ?"), append(args, kindOf(*f.Subject), f.Subject.Number)
	}
	if f.State != "" {
		where, args = append(where, "state = ?"), append(args, f.State)
	}
	limit := f.Limit
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	args = append(args, limit)
	rows, err := e.o.DB.QueryContext(ctx, `SELECT `+runListCols+` FROM runs WHERE `+strings.Join(where, " AND ")+
		` ORDER BY created_at DESC, id DESC LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Run
	for rows.Next() {
		r, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// SuccessfulDryRun reports whether any dry run finished done: the setup
// checklist's proof that the whole chain (forge, Oakestra, model) works.
func (e *Engine) SuccessfulDryRun(ctx context.Context) (bool, error) {
	var n int
	err := e.o.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM (SELECT 1 FROM runs WHERE dry_run = 1 AND state = 'done' LIMIT 1)`).Scan(&n)
	return n > 0, err
}
