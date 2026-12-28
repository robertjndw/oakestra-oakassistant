package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// Every move is one transaction guarded by the run's state (running for
// the main steps, finally_state pending for finally), and every step row
// update by the row's state, so a move decided on a stale read (a cancel
// committed meanwhile) changes nothing.

// Bounds on what a row stores.
const (
	maxOutputBytes  = 256 << 10
	maxPreviewBytes = 256 << 10
	maxInputsBytes  = 64 << 10
)

func runGuard(finally bool) string {
	if finally {
		return `EXISTS (SELECT 1 FROM runs WHERE id = ? AND finally_state = 'pending')`
	}
	return `EXISTS (SELECT 1 FROM runs WHERE id = ? AND state = 'running')`
}

// newRow is a run_steps row to insert.
type newRow struct {
	step     *workflow.Step
	path     string
	iter     string
	kind     string
	state    string
	outcome  string
	outputs  map[string]any
	inputs   string
	err      string
	note     string
	jobKey   bool
	deadline time.Time
}

// insertRow inserts a step row while the run is live.
func (e *Engine) insertRow(ctx context.Context, st *state, finally bool, r newRow) error {
	return e.tx(ctx, "insert-step", func(tx *sql.Tx) error {
		_, err := insertRowTx(ctx, tx, e.now(), st.run.ID, finally, r)
		return err
	})
}

// insertRowTx is insertRow in tx. It reports the new row's id, "" when the
// run moved on or the row exists already (another advance won).
func insertRowTx(ctx context.Context, tx *sql.Tx, now time.Time, runID string, finally bool, r newRow) (string, error) {
	id := store.NewIDAt(store.PrefixRunStep, now)
	key := ""
	if r.jobKey {
		key = jobKey(id, 1)
	}
	var finished any
	if terminal(r.state) {
		finished = store.Millis(now)
	}
	if r.inputs == "" {
		r.inputs = "{}"
	}
	if r.outputs == nil {
		r.outputs = map[string]any{}
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO run_steps (id, run_id, path, iteration, step_id, kind, uses, state, outcome,
		outputs, inputs, error, note, job_key, deadline, started_at, finished_at, updated_at)
		SELECT ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ? WHERE `+runGuard(finally)+`
		ON CONFLICT (run_id, path, iteration) DO NOTHING`,
		id, runID, r.path, r.iter, r.step.ID, r.kind, r.step.Uses, r.state, r.outcome, mustJSON(r.outputs), r.inputs,
		r.err, clipText(r.note, maxStepNote), key, optMillis(r.deadline), store.Millis(now), finished, store.Millis(now), runID)
	if err != nil {
		return "", err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return "", nil
	}
	if key != "" {
		if err := ledgerKey(ctx, tx, key, runID, id, now); err != nil {
			return "", err
		}
	}
	return id, nil
}

// ledgerKey records a job key in run_jobs before any job can exist under
// it, so cleanup finds the job whatever happens to the row afterwards.
func ledgerKey(ctx context.Context, tx *sql.Tx, key, runID, rowID string, now time.Time) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO run_jobs (job_key, run_id, row_id, created_at) VALUES (?, ?, ?, ?)
		ON CONFLICT DO NOTHING`, key, runID, rowID, store.Millis(now))
	return err
}

// retireJobs marks job keys as no longer serving their rows: the sweep
// cancels their jobs if still live and releases their change sets. It is
// followed by the condition naming the keys.
const retireJobs = `UPDATE run_jobs SET retired = 1,
	changes = CASE WHEN changes = 'released' THEN changes ELSE 'release' END WHERE `

// jobKey is an agent job's idempotency key: the step row and its attempt.
// A crash between queuing the job and recording it queues the same key
// again, which finds the job instead of starting a second one.
func jobKey(rowID string, attempt int) string { return fmt.Sprintf("engine|%s|%d", rowID, attempt) }

// tx runs fn in a transaction after the crash-test point named name.
func (e *Engine) tx(ctx context.Context, name string, fn func(tx *sql.Tx) error) error {
	e.at("db:" + name)
	return e.o.DB.Tx(ctx, fn)
}

// startUses writes the row of a step type step. An action runs on the next
// pass, an agent's job is queued then (checkAgent), so the row with its job
// key exists before anything leaves the server.
func (e *Engine) startUses(ctx context.Context, st *state, s *workflow.Step, p, iter string, typ workflow.StepType, inputs map[string]any, finally bool) error {
	return e.insertRow(ctx, st, finally, newRow{step: s, path: p, iter: iter, kind: kindUses, state: StateRunning,
		inputs: boundedJSON(inputs, maxInputsBytes), jobKey: typ.Kind == workflow.KindAgent})
}

// boundedJSON is v as JSON for people to read, or a note when it is
// larger than limit.
func boundedJSON(v any, limit int) string {
	s, err := encodeJSON(v)
	if err != nil || len(s) > limit {
		return `{"truncated":true}`
	}
	return s
}

// runAction runs an action step's Run and settles its row.
func (e *Engine) runAction(ctx context.Context, st *state, s *workflow.Step, row *stepRow, data map[string]any, loop *loopCtx, finally bool) error {
	var impl steps.ActionStep
	switch s.Uses {
	case startWorkflowStep:
		impl = startWorkflow{e: e, st: st}
	case callWorkflowStep:
		impl = callWorkflow{e: e, st: st, s: s}
	default:
		a, ok := e.o.Steps.Action(s.Uses)
		if !ok {
			return e.failRow(ctx, st, s, row, fmt.Sprintf("The step type %s is not available on this server.", s.Uses), finally)
		}
		impl = a
	}
	env, err := e.env(ctx, st, s, row, data, loop)
	if err != nil {
		return e.envFailed(ctx, st, s, row, err, finally)
	}
	if err := e.refreshInputs(ctx, row, env.Inputs); err != nil {
		return err
	}
	claim := steps.NewClaim(row.Claim, func(ctx context.Context, raw json.RawMessage) error {
		e.at("db:claim")
		res, err := e.o.DB.ExecContext(ctx, `UPDATE run_steps SET claim = ?, updated_at = ?
			WHERE id = ? AND state = 'running' AND `+runGuard(finally), string(raw), store.Millis(e.now()), row.ID, st.run.ID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return steps.ErrStopped
		}
		return nil
	})
	e.at("step:" + s.Uses + ":run")
	cctx, cancel := e.callCtx(ctx)
	res, err := impl.Run(cctx, env, claim)
	err = e.deadline(ctx, cctx, s, err)
	cancel()
	e.at("step:" + s.Uses + ":ran")
	return e.settle(ctx, st, s, row, res, err, finally)
}

// checkAgent queues an agent step's job when it is not queued yet, and
// settles the row once the job ended. JobEnded only makes the tick look
// sooner; this reads the job's row every time.
func (e *Engine) checkAgent(ctx context.Context, st *state, s *workflow.Step, row *stepRow, data map[string]any, loop *loopCtx, finally bool) error {
	impl, ok := e.o.Steps.Agent(s.Uses)
	if !ok {
		return e.failRow(ctx, st, s, row, fmt.Sprintf("The step type %s is not available on this server.", s.Uses), finally)
	}
	if row.JobID == "" {
		return e.queueJob(ctx, st, s, row, impl, data, loop, finally)
	}
	job, err := e.o.Jobs.Get(ctx, row.JobID)
	if err != nil {
		return err
	}
	switch job.State {
	case "done":
	case "failed":
		reason := job.Error
		if reason == "" {
			reason = fmt.Sprintf("The job of the step %s failed.", stepLabel(s))
		}
		return e.failRow(ctx, st, s, row, reason, finally)
	case "cancelled":
		reason := fmt.Sprintf("The job of the step %s was cancelled.", stepLabel(s))
		if job.Error != "" {
			reason = strings.TrimSuffix(reason, ".") + ": " + job.Error
		}
		return e.failRow(ctx, st, s, row, reason, finally)
	default:
		return errBlocked
	}
	if row.NextAt.After(e.now()) {
		return errBlocked
	}
	env, err := e.env(ctx, st, s, row, data, loop)
	if err != nil {
		return e.envFailed(ctx, st, s, row, err, finally)
	}
	if err := e.o.Jobs.ValidateResult(json.RawMessage(row.JobSchema), job.Result); err != nil {
		e.log.Warn("engine: a job's result does not match its schema", "run", st.run.ID, "job", job.ID, "err", err)
		return e.failRow(ctx, st, s, row, "The model's result does not match what the step needs.", finally)
	}
	cs, err := e.o.Jobs.Changes(ctx, job.ID)
	if err != nil {
		return err
	}
	checkout := checkoutOf(row)
	if cs != nil && cs.BaseSHA != checkout {
		// The runner names the commit it worked on, and every step commits
		// on top of it; only the commit the server pinned is accepted, so a
		// runner cannot make a step revert the branch to an old commit.
		e.log.WarnContext(ctx, "engine: a change set is based on another commit than the job was given", "run", st.run.ID,
			"step", stepLabel(s), "job", job.ID)
		return e.settle(ctx, st, s, row, steps.Result{}, steps.Fail(fixedReasonWrongBase, nil), finally)
	}
	ar := steps.AgentResult{JobID: job.ID, Result: job.Result, Changes: cs, Runner: runnerReport(job.Transcript), Checkout: checkout}
	e.at("step:" + s.Uses + ":finalize")
	cctx, cancel := e.callCtx(ctx)
	res, err := impl.Finalize(cctx, env, ar)
	err = e.deadline(ctx, cctx, s, err)
	cancel()
	e.at("step:" + s.Uses + ":finalized")
	return e.settle(ctx, st, s, row, res, err, finally)
}

// fixedReasonWrongBase is the sentence of a change set whose base is not the
// pinned commit.
const fixedReasonWrongBase = "The change was made on another commit than the one the job was started on."

// queueJob records the result schema and queues the job under the row's
// key, then records the job. Each write is safe to repeat.
func (e *Engine) queueJob(ctx context.Context, st *state, s *workflow.Step, row *stepRow, impl steps.AgentStep, data map[string]any, loop *loopCtx, finally bool) error {
	env, err := e.env(ctx, st, s, row, data, loop)
	if err != nil {
		return e.envFailed(ctx, st, s, row, err, finally)
	}
	if err := e.refreshInputs(ctx, row, env.Inputs); err != nil {
		return err
	}
	schema, err := impl.ResultSchema(env)
	if err != nil {
		return e.failRow(ctx, st, s, row, fmt.Sprintf("The step type %s has no result schema.", s.Uses), finally)
	}
	e.at("db:job-schema")
	if _, err := e.o.DB.ExecContext(ctx, `UPDATE run_steps SET job_schema = ?, updated_at = ? WHERE id = ? AND job_id = ''`,
		string(schema), store.Millis(e.now()), row.ID); err != nil {
		return err
	}
	typ, _ := e.catalog.Step(s.Uses)
	phase := ""
	if ph, ok := impl.(steps.Phased); ok {
		phase = ph.Phase()
	}
	item := st.run.Data["item"]
	m, _ := item.(map[string]any)
	head, _ := m["head_sha"].(string)
	title, _ := m["title"].(string)
	url, _ := m["url"].(string)
	e.at("job:enqueue")
	job, _, err := e.o.Jobs.Enqueue(ctx, jobsEnqueue(st, row, env.Target.ID, typ.Kit, phase, head, title, url))
	if err != nil {
		return err
	}
	e.at("db:job-id")
	// The ledger learns the job whatever became of the row meanwhile; a
	// key the sweep already gave up on (no job found then) is looked at
	// again. The row only learns it while the key is still its own.
	if _, err := e.o.DB.ExecContext(ctx, `UPDATE run_jobs SET job_id = ?, cancelled = 0,
		changes = CASE WHEN retired = 1 THEN 'release' ELSE changes END WHERE job_key = ? AND job_id = ''`,
		job.ID, row.JobKey); err != nil {
		return err
	}
	_, err = e.o.DB.ExecContext(ctx, `UPDATE run_steps SET job_id = ?, updated_at = ? WHERE id = ? AND job_key = ?`,
		job.ID, store.Millis(e.now()), row.ID, row.JobKey)
	return err
}

// deadline turns a step call that ran out of time into a retry.
func (e *Engine) deadline(ctx, cctx context.Context, s *workflow.Step, err error) error {
	if err != nil && timedOut(ctx, cctx) {
		return steps.Retry(fmt.Sprintf("The step %s did not finish in time.", stepLabel(s)), err)
	}
	return err
}

// settle stores what a step call came to. During a shutdown it stores
// nothing: the call is neither a failure nor a counted try, and the next
// start makes it again.
func (e *Engine) settle(ctx context.Context, st *state, s *workflow.Step, row *stepRow, res steps.Result, err error, finally bool) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	label := stepLabel(s)
	if skip, ok := errors.AsType[*steps.SkipError](err); ok {
		return e.skipRow(ctx, st, row, skip.Reason, finally)
	}
	if fail, ok := errors.AsType[*steps.FailError](err); ok {
		if fail.Err != nil {
			e.log.Warn("engine: step failed", "run", st.run.ID, "step", label, "err", fail.Err)
		}
		return e.failRow(ctx, st, s, row, fail.Reason, finally)
	}
	if errors.Is(err, steps.ErrStopped) {
		return nil
	}
	if retry, ok := errors.AsType[*steps.RetryError](err); ok {
		return e.retryRow(ctx, st, s, row, retry.Reason, retry.Err, finally)
	}
	if err != nil {
		if forge.Transient(err) {
			return e.retryRow(ctx, st, s, row, fmt.Sprintf("The step %s could not reach the code host.", label), err, finally)
		}
		e.log.Warn("engine: step failed", "run", st.run.ID, "step", label, "err", err)
		return e.failRow(ctx, st, s, row, fmt.Sprintf("The step %s could not finish; the server log has the details.", label), finally)
	}
	return e.completeRow(ctx, st, s, row, res, finally)
}

func (e *Engine) completeRow(ctx context.Context, st *state, s *workflow.Step, row *stepRow, res steps.Result, finally bool) error {
	outputs := map[string]any{}
	if res.Outputs != nil {
		v, err := roundTrip(res.Outputs)
		if err != nil {
			return e.failRow(ctx, st, s, row, fmt.Sprintf("The outputs of the step %s cannot be stored.", stepLabel(s)), finally)
		}
		outputs, _ = v.(map[string]any)
	}
	outJSON := mustJSON(outputs)
	if len(outJSON) > maxOutputBytes {
		return e.failRow(ctx, st, s, row, fmt.Sprintf("The outputs of the step %s are larger than %d KiB.", stepLabel(s), maxOutputBytes>>10), finally)
	}
	var preview any
	if res.Preview != nil {
		p := mustJSON(res.Preview)
		if len(p) > maxPreviewBytes {
			p = mustJSON(steps.Preview{Kind: res.Preview.Kind, Posted: res.Preview.Posted, Notes: []string{"The preview was too large to keep."}})
		}
		preview = p
	}
	watch := "{}"
	targetID := st.run.RepositoryID
	if res.Watch != nil {
		id, err := e.targetID(ctx, st, s)
		if err != nil {
			return err
		}
		targetID = id
		watch = mustJSON(watchRec{Watch: *res.Watch, RepositoryID: targetID})
	}
	now := store.Millis(e.now())
	var due any
	wrote := res.Preview != nil && res.Preview.Posted && !st.run.DryRun
	dueAt := store.Millis(e.now().Add(OutcomeDelay))
	if wrote {
		if _, ok := e.impl(s.Uses).(steps.OutcomeChecker); ok {
			due = dueAt
		}
	}
	// A change set an agent hands on is kept for the step that uses it.
	changes := ""
	if row.JobID != "" && hasChangesOf(outputs, row.JobID) {
		changes = changesHeld
	} else if row.JobID != "" {
		changes = changesRelease
	}
	return e.tx(ctx, "complete-step", func(tx *sql.Tx) error {
		res2, err := tx.ExecContext(ctx, `UPDATE run_steps SET state = 'done', outcome = ?, outputs = ?, preview = ?, watch = ?,
			error = '', note = ?, next_at = NULL, outcome_due_at = ?, finished_at = ?, updated_at = ?
			WHERE id = ? AND state = 'running' AND `+runGuard(finally),
			res.Outcome, outJSON, preview, watch, clipText(res.Note, maxStepNote), due, now, now, row.ID, st.run.ID)
		if err != nil {
			return err
		}
		if n, _ := res2.RowsAffected(); n == 0 {
			return nil
		}
		if row.JobKey != "" {
			// The row used its job's result: nothing is left to cancel.
			if _, err := tx.ExecContext(ctx, `UPDATE run_jobs SET changes = ?, cancelled = 1 WHERE job_key = ?`,
				changes, row.JobKey); err != nil {
				return err
			}
		}
		if err := releaseConsumed(ctx, tx, st.run.ID, row.Inputs); err != nil {
			return err
		}
		if res.Watch != nil && res.Watch.Pull > 0 && targetID != "" {
			if _, err := tx.ExecContext(ctx, `INSERT INTO run_targets (run_id, repository_id, item_kind, item_number)
				VALUES (?, ?, 'pull', ?) ON CONFLICT DO NOTHING`, st.run.ID, targetID, res.Watch.Pull); err != nil {
				return err
			}
		}
		if wrote {
			if err := armOutcomes(ctx, tx, e, st, s, dueAt); err != nil {
				return err
			}
		}
		_, err = tx.ExecContext(ctx, `UPDATE runs SET `+bumpRun+` WHERE id = ?`, now, st.run.ID)
		return err
	})
}

// releaseConsumed marks the change sets the step's inputs used as no
// longer needed: the step that consumed them has finished.
func releaseConsumed(ctx context.Context, tx *sql.Tx, runID string, inputs json.RawMessage) error {
	var ids []string
	collectChanges(decodeMap(string(inputs)), &ids)
	for _, id := range ids {
		if _, err := tx.ExecContext(ctx, `UPDATE run_jobs SET changes = 'release' WHERE run_id = ? AND job_id = ? AND changes = 'held'`,
			runID, id); err != nil {
			return err
		}
	}
	return nil
}

func collectChanges(v any, ids *[]string) {
	if id, ok := steps.ChangesJob(v); ok {
		if !slices.Contains(*ids, id) {
			*ids = append(*ids, id)
		}
		return
	}
	switch t := v.(type) {
	case map[string]any:
		for _, x := range t {
			collectChanges(x, ids)
		}
	case []any:
		for _, x := range t {
			collectChanges(x, ids)
		}
	}
}

func hasChangesOf(outputs map[string]any, jobID string) bool {
	var ids []string
	collectChanges(outputs, &ids)
	return slices.Contains(ids, jobID)
}

func (e *Engine) skipRow(ctx context.Context, st *state, row *stepRow, reason string, finally bool) error {
	now := store.Millis(e.now())
	return e.tx(ctx, "skip-step", func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE run_steps SET state = 'skipped', error = ?, next_at = NULL, finished_at = ?, updated_at = ?
			WHERE id = ? AND state = 'running' AND `+runGuard(finally), reason, now, now, row.ID, st.run.ID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return nil
		}
		if _, err := tx.ExecContext(ctx, retireJobs+`row_id = ?`, row.ID); err != nil {
			return err
		}
		if err := releaseConsumed(ctx, tx, st.run.ID, row.Inputs); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE runs SET `+bumpRun+` WHERE id = ?`, now, st.run.ID)
		return err
	})
}

// failRow fails a step. Unless the step continues on failure (or runs in
// finally, where nothing changes the run's outcome) the run fails with it,
// in the same transaction.
func (e *Engine) failRow(ctx context.Context, st *state, s *workflow.Step, row *stepRow, reason string, finally bool) error {
	now := store.Millis(e.now())
	return e.tx(ctx, "fail-step", func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE run_steps SET state = 'failed', error = ?, next_at = NULL, finished_at = ?, updated_at = ?
			WHERE id = ? AND state = 'running' AND `+runGuard(finally), reason, now, now, row.ID, st.run.ID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return nil
		}
		if _, err := tx.ExecContext(ctx, retireJobs+`row_id = ?`, row.ID); err != nil {
			return err
		}
		if finally || s.OnFailure == workflow.OnFailureContinue {
			_, err = tx.ExecContext(ctx, `UPDATE runs SET `+bumpRun+` WHERE id = ?`, now, st.run.ID)
			return err
		}
		_, err = e.endRunTx(ctx, tx, st, []string{StateRunning}, ending{state: StateFailed, outcome: StateFailed,
			reason: reason, step: s.ID, row: row.ID})
		return err
	})
}

// failUnstarted fails the run over a step that could not start, writing
// the step's row as failed with it.
func (e *Engine) failUnstarted(ctx context.Context, st *state, s *workflow.Step, p, iter, reason string, finally bool) error {
	return e.tx(ctx, "fail-unstarted", func(tx *sql.Tx) error {
		id, err := insertRowTx(ctx, tx, e.now(), st.run.ID, finally, newRow{step: s, path: p, iter: iter, kind: rowKind(s),
			state: StateFailed, err: reason})
		if err != nil || id == "" || finally || s.OnFailure == workflow.OnFailureContinue {
			return err
		}
		_, err = e.endRunTx(ctx, tx, st, []string{StateRunning}, ending{state: StateFailed, outcome: StateFailed,
			reason: reason, step: s.ID, row: id})
		return err
	})
}

func (e *Engine) retryRow(ctx context.Context, st *state, s *workflow.Step, row *stepRow, reason string, cause error, finally bool) error {
	e.log.Warn("engine: step will be tried again", "run", st.run.ID, "step", stepLabel(s), "err", cause)
	tries := row.Tries + 1
	if tries >= maxActionTries {
		return e.failRow(ctx, st, s, row, reason+" Gave up after several tries.", finally)
	}
	wait := actionBackoff << (tries - 1)
	if rl, ok := forge.AsRateLimit(cause); ok && rl.RetryAt.After(e.now()) {
		wait = max(wait, rl.RetryAt.Sub(e.now()))
	}
	next := store.Millis(e.now().Add(wait))
	now := store.Millis(e.now())
	return e.tx(ctx, "retry-step", func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE run_steps SET tries = ?, next_at = ?, error = ?, updated_at = ?
			WHERE id = ? AND state = 'running' AND tries = ?`, tries, next, reason+" Retrying.", now, row.ID, row.Tries)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return nil
		}
		_, err = tx.ExecContext(ctx, `UPDATE runs SET next_at = ?, `+bumpRun+` WHERE id = ?`, next, now, st.run.ID)
		return err
	})
}

// openWait opens a wait. A command kept for it (early) is taken at once,
// oldest first, in the same transaction; otherwise the run parks until an
// event or the timeout.
//
// message is the wait's rendered message, kept in the row's inputs, where
// the run's page reads it: rendering it again later could show other text
// than the person was asked about when the wait opened.
func (e *Engine) openWait(ctx context.Context, st *state, s *workflow.Step, p, iter, message string) error {
	deadline := e.now().Add(time.Duration(s.Wait.Timeout))
	inputs := ""
	if message != "" {
		inputs = mustJSON(map[string]any{"message": message})
	}
	return e.tx(ctx, "open-wait", func(tx *sql.Tx) error {
		// The kept commands are read in the transaction that opens the wait:
		// one kept after it commits fails keepEarly's guard (the run moved)
		// and is offered to the open wait instead.
		early, err := e.earlyFor(ctx, tx, st, s)
		if err != nil {
			return err
		}
		id, err := insertRowTx(ctx, tx, e.now(), st.run.ID, false, newRow{step: s, path: p, iter: iter, kind: kindWait,
			state: StateWaiting, deadline: deadline, inputs: inputs})
		if err != nil || id == "" {
			return err
		}
		now := store.Millis(e.now())
		if early != nil {
			res, err := tx.ExecContext(ctx, `UPDATE run_events SET used_at = ? WHERE run_id = ? AND trigger_id = ? AND used_at IS NULL`,
				now, st.run.ID, early.triggerID)
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n == 1 {
				_, err = tx.ExecContext(ctx, `UPDATE run_steps SET state = 'done', outcome = ?, event = ?, finished_at = ?, updated_at = ?
					WHERE id = ?`, early.outcome, mustJSON(early.event), now, now, id)
				return err
			}
		}
		_, err = tx.ExecContext(ctx, `UPDATE runs SET state = 'waiting', next_at = ?, `+bumpRun+` WHERE id = ? AND state = 'running'`,
			store.Millis(deadline), now, st.run.ID)
		return err
	})
}

func (e *Engine) timeoutWait(ctx context.Context, st *state, s *workflow.Step, row *stepRow) error {
	now := store.Millis(e.now())
	return e.tx(ctx, "timeout-wait", func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE run_steps SET state = 'done', outcome = ?, finished_at = ?, updated_at = ?
			WHERE id = ? AND state = 'waiting'`, workflow.OutcomeTimeout, now, now, row.ID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return nil
		}
		if s.Wait.OnTimeout == workflow.OnTimeoutContinue {
			res, err := tx.ExecContext(ctx, `UPDATE runs SET state = 'running', next_at = NULL, `+bumpRun+`
				WHERE id = ? AND state = 'waiting'`, now, st.run.ID)
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n == 0 {
				return errLost
			}
			return nil
		}
		ok, err := e.endRunTx(ctx, tx, st, []string{StateWaiting}, timeoutEnding(s, row))
		if err == nil && !ok {
			err = errLost
		}
		return err
	})
}

// errLost rolls a transaction back whose guard found the run moved on.
var errLost = errors.New("engine: the run moved on")

// dryRunWait ends a dry run where the real run would wait: there is
// nothing to wait for in a run that writes nothing.
func (e *Engine) dryRunWait(ctx context.Context, st *state, s *workflow.Step) error {
	var parts []string
	for _, name := range slices.Sorted(maps.Keys(s.Wait.For)) {
		parts = append(parts, fmt.Sprintf("%s (%s)", name, e.describeCase(s.Wait.For[name])))
	}
	note := fmt.Sprintf("This dry run ends at the wait %s. A real run would wait up to %s for: %s.", s.ID,
		durationText(time.Duration(s.Wait.Timeout)), strings.Join(parts, "; "))
	return e.endRun(ctx, st, []string{StateRunning}, ending{state: StateDone, outcome: "dry_run", reason: note, step: s.ID, note: note})
}

// openDelay writes a delay's row with its deadline. The run stays running
// and parks until then (the walker blocks on the row), so the pause costs
// no worker and survives a restart: the deadline is the row's, never
// memory's.
func (e *Engine) openDelay(ctx context.Context, st *state, s *workflow.Step, p, iter string) error {
	return e.insertRow(ctx, st, false, newRow{step: s, path: p, iter: iter, kind: kindDelay, state: StateWaiting,
		deadline: e.now().Add(time.Duration(s.Delay.Duration))})
}

// finishDelay ends a delay whose deadline passed, only while the run is
// running and the row still waits, so a cancel committed meanwhile wins.
func (e *Engine) finishDelay(ctx context.Context, st *state, row *stepRow) error {
	now := store.Millis(e.now())
	return e.tx(ctx, "finish-delay", func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE run_steps SET state = 'done', outcome = ?, finished_at = ?, updated_at = ?
			WHERE id = ? AND state = 'waiting' AND `+runGuard(false), workflow.OutcomeElapsed, now, now, row.ID, st.run.ID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return errLost
		}
		_, err = tx.ExecContext(ctx, `UPDATE runs SET `+bumpRun+` WHERE id = ?`, now, st.run.ID)
		return err
	})
}

// dryRunDelay passes a delay at once in a dry run, with a note: nothing is
// waited for, and the steps after it still show what they would do.
func (e *Engine) dryRunDelay(ctx context.Context, st *state, s *workflow.Step, p, iter string) error {
	note := fmt.Sprintf("Dry run: a real run would pause here for %s.", durationText(time.Duration(s.Delay.Duration)))
	return e.insertRow(ctx, st, false, newRow{step: s, path: p, iter: iter, kind: kindDelay, state: StateDone,
		outcome: workflow.OutcomeElapsed, note: note})
}

// SkipArm is why a step of a branch arm that was not taken is skipped.
const SkipArm = "Its branch took another arm."

// startBranch writes a branch's row with the arm it takes as its outcome,
// and the first steps of the other arms as skipped, in one transaction: a
// replay reads the arm from the row and never decides again.
func (e *Engine) startBranch(ctx context.Context, st *state, s *workflow.Step, p, iter, arm string, finally bool) error {
	return e.tx(ctx, "start-branch", func(tx *sql.Tx) error {
		id, err := insertRowTx(ctx, tx, e.now(), st.run.ID, finally, newRow{step: s, path: p, iter: iter, kind: kindBranch,
			state: StateRunning, outcome: arm})
		if err != nil || id == "" {
			return err
		}
		for _, l := range s.Children(p) {
			if arm != "" && s.Arm(p, l.Path) == arm {
				continue
			}
			for i := range l.Steps {
				c := &l.Steps[i]
				if _, err := insertRowTx(ctx, tx, e.now(), st.run.ID, finally, newRow{step: c, path: fmt.Sprintf("%s[%d]", l.Path, i),
					iter: iter, kind: rowKind(c), state: StateSkipped, err: SkipArm}); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// finishContainer marks a branch or parallel done once what it holds is;
// a branch keeps the outcome it started with.
func (e *Engine) finishContainer(ctx context.Context, st *state, row *stepRow, finally bool) error {
	now := store.Millis(e.now())
	return e.tx(ctx, "finish-"+row.Kind, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE run_steps SET state = 'done', finished_at = ?, updated_at = ?
			WHERE id = ? AND state = 'running' AND `+runGuard(finally), now, now, row.ID, st.run.ID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return nil
		}
		_, err = tx.ExecContext(ctx, `UPDATE runs SET `+bumpRun+` WHERE id = ?`, now, st.run.ID)
		return err
	})
}

func (e *Engine) finishRepeat(ctx context.Context, st *state, row *stepRow, outcome string, n int, finally bool) error {
	now := store.Millis(e.now())
	return e.tx(ctx, "finish-repeat", func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE run_steps SET state = 'done', outcome = ?, outputs = ?, finished_at = ?, updated_at = ?
			WHERE id = ? AND state = 'running' AND `+runGuard(finally), outcome, mustJSON(map[string]any{"iterations": n}),
			now, now, row.ID, st.run.ID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return nil
		}
		_, err = tx.ExecContext(ctx, `UPDATE runs SET `+bumpRun+` WHERE id = ?`, now, st.run.ID)
		return err
	})
}

func (e *Engine) endStep(ctx context.Context, st *state, s *workflow.Step, p, iter string, end ending) error {
	return e.tx(ctx, "end-step", func(tx *sql.Tx) error {
		id, err := insertRowTx(ctx, tx, e.now(), st.run.ID, false, newRow{step: s, path: p, iter: iter, kind: kindEnd,
			state: StateDone, outcome: end.outcome})
		if err != nil || id == "" {
			return err
		}
		end.row = id
		ok, err := e.endRunTx(ctx, tx, st, []string{StateRunning}, end)
		if err == nil && !ok {
			err = errLost
		}
		return err
	})
}

// ending is how a run ended: run.state, run.outcome, run.reason, run.step
// and run.event in finally; row is where a retry resumes.
type ending struct {
	state   string
	outcome string
	reason  string
	step    string
	row     string
	event   map[string]any
	note    string
}

func (e *Engine) endRun(ctx context.Context, st *state, from []string, end ending) error {
	return e.tx(ctx, "end-run", func(tx *sql.Tx) error {
		_, err := e.endRunTx(ctx, tx, st, from, end)
		return err
	})
}

// endRunTx ends the run if it is in one of the states from. Steps still
// live under it are cancelled (their jobs are cancelled by the sweep), the
// change sets it kept are released, and finally is due unless the run was
// skipped or has none.
func (e *Engine) endRunTx(ctx context.Context, tx *sql.Tx, st *state, from []string, end ending) (bool, error) {
	now := store.Millis(e.now())
	fin := ""
	if len(st.def.Finally) > 0 && end.state != StateSkipped {
		fin = finallyPending
	}
	event := "{}"
	if len(end.event) > 0 {
		event = mustJSON(end.event)
	}
	q := `UPDATE runs SET state = ?, outcome = ?, reason = ?, end_step = ?, end_row = ?, end_event = ?, note = ?,
		finally_state = ?, ended_at = ?, next_at = NULL, ` + bumpRun + ` WHERE id = ? AND state IN (?` +
		strings.Repeat(", ?", len(from)-1) + `)`
	args := []any{end.state, end.outcome, clipText(end.reason, 2000), end.step, end.row, event, clipText(end.note, 2000),
		fin, now, now, st.run.ID}
	for _, f := range from {
		args = append(args, f)
	}
	res, err := tx.ExecContext(ctx, q, args...)
	if err != nil {
		return false, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return false, nil
	}
	if _, err := tx.ExecContext(ctx, `UPDATE run_steps SET state = 'cancelled', finished_at = ?, updated_at = ?
		WHERE run_id = ? AND state IN ('running', 'waiting') AND path NOT LIKE 'finally%'`, now, now, st.run.ID); err != nil {
		return false, err
	}
	// No main step needs a job or a kept change set any more; finally
	// steps get keys of their own.
	if _, err := tx.ExecContext(ctx, retireJobs+`run_id = ? AND row_id IN (SELECT id FROM run_steps
		WHERE run_id = ? AND path NOT LIKE 'finally%')`, st.run.ID, st.run.ID); err != nil {
		return false, err
	}
	return true, nil
}

func (e *Engine) finishFinally(ctx context.Context, st *state) error {
	now := store.Millis(e.now())
	return e.tx(ctx, "finish-finally", func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE runs SET finally_state = ?, `+bumpRun+` WHERE id = ? AND finally_state = ?`,
			finallyDone, now, st.run.ID, finallyPending)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return nil
		}
		_, err = tx.ExecContext(ctx, retireJobs+`run_id = ?`, st.run.ID)
		return err
	})
}

func clipText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return forge.ClipText(s, n)
}

func (e *Engine) impl(uses string) any {
	if steps.EngineImplemented(uses) {
		return nil
	}
	i, _ := e.o.Steps.Impl(uses)
	return i
}
