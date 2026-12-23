package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/jobs"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
)

// owner is the engine's jobs.Owner: agent steps queue their jobs under it.
// It keeps change sets (jobs.ChangeKeeper) until the step that uses them
// finished or the run ended; the sweep releases them.
type owner struct{ e *Engine }

// KeepsChanges implements jobs.ChangeKeeper.
func (owner) KeepsChanges() bool { return true }

// Prepare implements jobs.Owner. It finds the step row by the job's key
// and asks the step type, with the inputs the step resolves to at its
// place in the run. A step that is no longer running (its run was
// cancelled, or a retry gave it a new key) cancels the job.
func (o owner) Prepare(ctx context.Context, j jobs.Job) (jobs.Prepared, error) {
	e := o.e
	runID, err := e.runOfJobKey(ctx, j.DedupeKey)
	if err != nil {
		return jobs.Prepared{}, err
	}
	st, err := e.loadState(ctx, runID)
	if err != nil {
		return jobs.Prepared{}, err
	}
	var row *stepRow
	for i := range st.list {
		if st.list[i].JobKey == j.DedupeKey {
			row = &st.list[i]
		}
	}
	if row == nil || row.State != StateRunning {
		return jobs.Prepared{}, &jobs.SkipError{Reason: "The workflow step this job belonged to is no longer running."}
	}
	f := e.locate(st, row)
	if f == nil {
		return jobs.Prepared{}, &jobs.SkipError{Reason: "The workflow step this job belonged to is no longer running."}
	}
	impl, ok := e.o.Steps.Agent(f.step.Uses)
	if !ok {
		return jobs.Prepared{}, &jobs.SkipError{Reason: fmt.Sprintf("The step type %s is not available on this server.", f.step.Uses)}
	}
	env, err := e.env(ctx, st, f.step, row, f.data, f.loop)
	if bad, ok := errors.AsType[*inputsError](err); ok {
		// The next try would find the same data, so the step and its job end.
		if serr := e.envFailed(ctx, st, f.step, row, bad, strings.HasPrefix(row.Path, "finally")); serr != nil {
			return jobs.Prepared{}, serr
		}
		return jobs.Prepared{}, &jobs.SkipError{Reason: bad.reason}
	}
	if err != nil {
		return jobs.Prepared{}, err
	}
	p, err := impl.Prepare(ctx, env)
	reason := ""
	if skip, ok := errors.AsType[*steps.SkipError](err); ok {
		reason = skip.Reason
	} else if skip, ok := errors.AsType[*jobs.SkipError](err); ok {
		reason = skip.Reason
	}
	if reason != "" {
		// The job is cancelled with the reason; the step is skipped with
		// it, which the run reads once the job's end wakes it.
		if serr := e.skipRow(ctx, st, row, reason, strings.HasPrefix(row.Path, "finally")); serr != nil {
			return jobs.Prepared{}, serr
		}
		return jobs.Prepared{}, &jobs.SkipError{Reason: reason}
	}
	if err != nil {
		return p, err
	}
	// The commit the runner is given is the server's record of what the
	// job worked on: its change set must be based on it, whatever the
	// runner says. Stored on the row before the spec leaves the server, for
	// the attempt whose runner is about to fetch it.
	if _, err := e.o.DB.ExecContext(ctx, `UPDATE run_steps SET claim = ?, updated_at = ? WHERE id = ? AND job_key = ? AND state = 'running'`,
		mustJSON(agentClaim{Checkout: p.Refs.HeadSHA}), store.Millis(e.now()), row.ID, j.DedupeKey); err != nil {
		return jobs.Prepared{}, err
	}
	return p, nil
}

// agentClaim is what an agent step's row keeps in its claim column, which
// actions use for their own claims: the commit its job's runner was given.
type agentClaim struct {
	Checkout string `json:"checkout"`
}

// checkoutOf reads an agent row's pinned commit; "" when none was stored.
func checkoutOf(row *stepRow) string {
	var c agentClaim
	if len(row.Claim) == 0 || json.Unmarshal(row.Claim, &c) != nil {
		return ""
	}
	return c.Checkout
}

// ResultSchema implements jobs.Owner: the schema stored on the step row
// when the job was queued, so a later change of the step type cannot
// change what an accepted result was checked against.
func (o owner) ResultSchema(j jobs.Job) (json.RawMessage, error) {
	var schema string
	// The interface carries no context; the lookup is one indexed row.
	err := o.e.o.DB.QueryRowContext(context.Background(), `SELECT job_schema FROM run_steps WHERE job_key = ?`, j.DedupeKey).Scan(&schema)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && schema == "") {
		return nil, errors.New("engine: no result schema for this job")
	}
	if err != nil {
		return nil, err
	}
	return json.RawMessage(schema), nil
}

// StepsWording implements jobs.Wording through the step type of the job's
// row, so the sentence of a job out of steps names its work in the step type's
// words.
func (o owner) StepsWording(j jobs.Job) (what, setting string) {
	var uses string
	// The interface carries no context; the lookup is one indexed row.
	if err := o.e.o.DB.QueryRowContext(context.Background(), `SELECT uses FROM run_steps WHERE job_key = ?`, j.DedupeKey).Scan(&uses); err == nil {
		if w, ok := o.e.impl(uses).(steps.Wording); ok {
			return w.StepsWording()
		}
	}
	return "job", j.Kit
}

// JobEnded implements jobs.Owner. It only wakes the run; the run reads
// the job's row itself, so a lost call (a crash right after the job's
// commit) only delays it until the next look.
func (o owner) JobEnded(ctx context.Context, id string, _ jobs.State) {
	var runID string
	if err := o.e.o.DB.QueryRowContext(ctx, `SELECT run_id FROM run_jobs WHERE job_id = ? AND job_id != '' LIMIT 1`, id).Scan(&runID); err != nil {
		return
	}
	o.e.touch(ctx, runID)
}

func (e *Engine) runOfJobKey(ctx context.Context, key string) (string, error) {
	var runID string
	err := e.o.DB.QueryRowContext(ctx, `SELECT run_id FROM run_steps WHERE job_key = ?`, key).Scan(&runID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", &jobs.SkipError{Reason: "The workflow step this job belonged to no longer exists."}
	}
	return runID, err
}

// locate walks the run up to row and returns what the step sees there.
func (e *Engine) locate(st *state, row *stepRow) *found {
	w := newWalker(e, st)
	k := rowKey{row.Path, row.Iteration}
	if strings.HasPrefix(row.Path, "finally") {
		w.replay = true
		w.list(st.def.Steps, "steps", "", nil)
		w.replay, w.stopped, w.finally = false, false, true
		w.target = &k
		w.list(st.def.Finally, "finally", "", nil)
		return w.found
	}
	w.target = &k
	w.list(st.def.Steps, "steps", "", nil)
	return w.found
}
