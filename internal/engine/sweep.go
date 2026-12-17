package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobs"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// Bounds on the sweep's work per tick.
const (
	maxSweepRows       = 50
	maxOutcomesPerTick = 3
	// maxOutcomeTries is how many failed checks a step gets before it is
	// left without an outcome; outcomeBackoff is the wait after the first,
	// doubled per try.
	maxOutcomeTries = 5
	outcomeBackoff  = 15 * time.Minute
	// outcomeMaxAge stops checking writes made long ago: a backlog (a server
	// that was down) is worked off only as far as the numbers still mean
	// something.
	outcomeMaxAge = 60 * 24 * time.Hour
	// outcomeSkip postpones the checks of a repository that is disabled, so
	// they do not keep the batch from the other repositories' checks.
	outcomeSkip = 24 * time.Hour
)

// goneOutcome is stored when the item cannot be read any more.
var goneOutcome = json.RawMessage(`{"gone":true}`)

// postponed is what a check answers when it should be tried again later
// without using up one of its tries: a forge's rate limit or a disabled
// repository.
type postponed struct{ until time.Time }

func (p *postponed) Error() string { return "engine: outcome check postponed" }

// sweep does the work that follows from committed state, each part safe
// to repeat after a crash: jobs of retired keys are cancelled, change sets
// marked for release are released (then marked released), skipped runs
// past SkippedRetention are pruned. Due outcome checks (checkOutcomes) run
// beside the ticks.
func (e *Engine) sweep(ctx context.Context) {
	e.cancelJobs(ctx)
	e.releaseChanges(ctx)
	e.pruneSkipped(ctx)
}

// ledgerEntry is a run_jobs row the sweep works on.
type ledgerEntry struct{ key, job string }

func (e *Engine) ledger(ctx context.Context, what, where string) []ledgerEntry {
	rows, err := e.o.DB.QueryContext(ctx, `SELECT job_key, job_id FROM run_jobs WHERE `+where+` LIMIT ?`, maxSweepRows)
	if err != nil {
		e.log.Warn("engine: cannot list "+what, "err", err)
		return nil
	}
	defer func() { _ = rows.Close() }()
	var list []ledgerEntry
	for rows.Next() {
		var l ledgerEntry
		if err := rows.Scan(&l.key, &l.job); err == nil {
			list = append(list, l)
		}
	}
	return list
}

// jobOf finds the job of a ledger entry; ok is false when none was ever
// queued under its key.
func (e *Engine) jobOf(ctx context.Context, l ledgerEntry) (j jobs.Job, ok bool, err error) {
	if l.job != "" {
		j, err = e.o.Jobs.Get(ctx, l.job)
	} else {
		j, err = e.o.Jobs.GetByKey(ctx, l.key)
	}
	if errors.Is(err, jobs.ErrNotFound) {
		return jobs.Job{}, false, nil
	}
	return j, err == nil, err
}

// releaseChanges releases the change sets nobody needs any more, found by
// their key. A retired key's job is cancelled first, so it cannot upload a
// set after it was released.
func (e *Engine) releaseChanges(ctx context.Context) {
	for _, l := range e.ledger(ctx, "change sets to release", `changes = 'release' AND (retired = 0 OR cancelled = 1)`) {
		j, ok, err := e.jobOf(ctx, l)
		if err != nil {
			e.log.Warn("engine: cannot find a job to release its change set", "key", l.key, "err", err)
			continue
		}
		if ok {
			e.at("job:release")
			if err := e.o.Jobs.ReleaseChanges(ctx, j.ID); err != nil {
				e.log.Warn("engine: cannot release a change set", "job", j.ID, "err", err)
				continue
			}
		}
		e.at("db:released")
		if _, err := e.o.DB.ExecContext(ctx, `UPDATE run_jobs SET changes = 'released' WHERE job_key = ? AND changes = 'release'
			AND job_id = ?`, l.key, l.job); err != nil {
			e.log.Warn("engine: cannot mark a change set released", "err", err)
		}
	}
}

// cancelJobs cancels the jobs of retired keys, found by id or, when the
// engine stopped before recording it, by key. A job that delivered its
// result or ended is left as it is.
func (e *Engine) cancelJobs(ctx context.Context) {
	for _, l := range e.ledger(ctx, "jobs to cancel", `retired = 1 AND cancelled = 0`) {
		j, ok, err := e.jobOf(ctx, l)
		if err != nil {
			e.log.Warn("engine: cannot find a job to cancel", "key", l.key, "err", err)
			continue
		}
		if ok && !j.State.Terminal() && j.Outcome == "" {
			e.at("job:cancel")
			if _, err := e.o.Jobs.Cancel(ctx, j.ID, "The workflow run no longer needs this job."); err != nil && !errors.Is(err, jobs.ErrState) {
				e.log.Warn("engine: cannot cancel a job", "job", j.ID, "err", err)
				continue
			}
		}
		// Guarded by the id read: a job queued under the key meanwhile
		// resets cancelled and is looked at again.
		if _, err := e.o.DB.ExecContext(ctx, `UPDATE run_jobs SET cancelled = 1, job_id = CASE WHEN job_id = '' THEN ? ELSE job_id END
			WHERE job_key = ? AND job_id = ?`, j.ID, l.key, l.job); err != nil {
			e.log.Warn("engine: cannot mark a job cancelled", "err", err)
		}
	}
}

// pruneSkipped deletes skipped runs older than SkippedRetention with
// their rows; they only record that a condition said no.
func (e *Engine) pruneSkipped(ctx context.Context) {
	cutoff := store.Millis(e.now().Add(-SkippedRetention))
	err := e.o.DB.Tx(ctx, func(tx *sql.Tx) error {
		for _, q := range []string{
			`DELETE FROM run_steps WHERE run_id IN (SELECT id FROM runs WHERE state = 'skipped' AND updated_at < ?)`,
			`DELETE FROM run_events WHERE run_id IN (SELECT id FROM runs WHERE state = 'skipped' AND updated_at < ?)`,
			`DELETE FROM run_jobs WHERE run_id IN (SELECT id FROM runs WHERE state = 'skipped' AND updated_at < ?)`,
			`DELETE FROM run_targets WHERE run_id IN (SELECT id FROM runs WHERE state = 'skipped' AND updated_at < ?)`,
			`DELETE FROM runs WHERE state = 'skipped' AND updated_at < ?`,
		} {
			if _, err := tx.ExecContext(ctx, q, cutoff); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		e.log.Warn("engine: cannot prune skipped runs", "err", err)
	}
}

// checkOutcomes runs due outcome checks of steps that wrote for real. A
// check only reads the forge; a failed one is tried again later, a few
// times at most, and one that finds the item gone stores that.
func (e *Engine) checkOutcomes(ctx context.Context) {
	now := e.now()
	rows, err := e.o.DB.QueryContext(ctx, `SELECT id, run_id, outcome_tries FROM run_steps WHERE outcome_due_at IS NOT NULL AND outcome_due_at <= ?
		AND outcome_check = '' AND finished_at >= ? ORDER BY outcome_due_at LIMIT ?`,
		store.Millis(now), store.Millis(now.Add(-outcomeMaxAge)), maxOutcomesPerTick)
	if err != nil {
		e.log.Warn("engine: cannot list due outcome checks", "err", err)
		return
	}
	type item struct {
		row, run string
		tries    int
	}
	var list []item
	for rows.Next() {
		var p item
		if err := rows.Scan(&p.row, &p.run, &p.tries); err == nil {
			list = append(list, p)
		}
	}
	_ = rows.Close()
	for _, p := range list {
		if ctx.Err() != nil {
			return
		}
		result, err := e.checkOutcome(ctx, p.run, p.row)
		if errors.Is(err, forge.ErrNotFound) {
			result, err = goneOutcome, nil
		}
		var later *postponed
		switch {
		case errors.As(err, &later):
			e.postponeOutcome(ctx, p.row, later.until)
			continue
		case err != nil:
			if ctx.Err() != nil {
				return
			}
			if rl, ok := forge.AsRateLimit(err); ok && rl.RetryAt.After(now) {
				e.postponeOutcome(ctx, p.row, rl.RetryAt)
				continue
			}
			e.log.Warn("engine: outcome check failed", "run", p.run, "err", err)
			tries := p.tries + 1
			_, err = e.o.DB.ExecContext(ctx, `UPDATE run_steps SET outcome_tries = ?,
				outcome_due_at = CASE WHEN ? >= ? THEN NULL ELSE ? END WHERE id = ?`,
				tries, tries, maxOutcomeTries, store.Millis(now.Add(outcomeBackoff<<(tries-1))), p.row)
			if err != nil {
				e.log.Warn("engine: cannot record a failed outcome check", "err", err)
			}
			continue
		}
		if _, err := e.o.DB.ExecContext(ctx, `UPDATE run_steps SET outcome_check = ?, outcome_due_at = NULL WHERE id = ?`,
			string(result), p.row); err != nil {
			e.log.Warn("engine: cannot store an outcome check", "err", err)
		}
	}
}

func (e *Engine) postponeOutcome(ctx context.Context, row string, until time.Time) {
	if _, err := e.o.DB.ExecContext(ctx, `UPDATE run_steps SET outcome_due_at = ? WHERE id = ? AND outcome_check = ''`,
		store.Millis(until), row); err != nil {
		e.log.Warn("engine: cannot postpone an outcome check", "err", err)
	}
}

func (e *Engine) checkOutcome(ctx context.Context, runID, rowID string) (json.RawMessage, error) {
	st, err := e.loadState(ctx, runID)
	if err != nil {
		return nil, err
	}
	var row *stepRow
	for i := range st.list {
		if st.list[i].ID == rowID {
			row = &st.list[i]
		}
	}
	if row == nil {
		return nil, ErrNotFound
	}
	checker, ok := e.impl(row.Uses).(steps.OutcomeChecker)
	if !ok || st.run.ItemLess {
		return json.RawMessage(`{}`), nil
	}
	f := e.locate(st, row)
	if f == nil {
		return nil, ErrNotFound
	}
	repo, err := e.o.Repos.GetRepository(ctx, st.run.RepositoryID)
	if err != nil {
		return nil, err
	}
	if !repo.Enabled {
		return nil, &postponed{until: e.now().Add(outcomeSkip)}
	}
	env, err := e.env(ctx, st, f.step, row, f.data, f.loop)
	if err != nil {
		return nil, err
	}
	var preview *steps.Preview
	if len(row.Preview) > 0 {
		var p steps.Preview
		if json.Unmarshal(row.Preview, &p) == nil {
			preview = &p
		}
	}
	cctx, cancel := e.callCtx(ctx)
	defer cancel()
	out, err := checker.CheckOutcome(cctx, env, steps.Done{Outputs: row.Outputs, Outcome: row.Outcome, Preview: preview,
		FinishedAt: row.FinishedAt, Writes: writesUsing(st, row)})
	e.o.Forges.Observe(repo.ConnectionID, err)
	if err != nil {
		return nil, err
	}
	if len(out) == 0 || len(out) > maxPreviewBytes || !json.Valid(out) {
		return json.RawMessage(`{}`), nil
	}
	return out, nil
}

// writesUsing lists the steps of the run that took the outputs of host and
// wrote to the forge for real, oldest first.
func writesUsing(st *state, host *stepRow) []steps.Write {
	var out []steps.Write
	for i := range st.list {
		r := &st.list[i]
		if r.ID == host.ID || r.State != StateDone || len(r.Preview) == 0 {
			continue
		}
		var pv steps.Preview
		if json.Unmarshal(r.Preview, &pv) != nil || !pv.Posted {
			continue
		}
		def := st.def.StepByID(r.StepID)
		if def == nil || !readsStep(def.With, host.StepID) {
			continue
		}
		out = append(out, steps.Write{StepID: r.StepID, Uses: r.Uses, Outputs: r.Outputs, Preview: &pv, FinishedAt: r.FinishedAt})
	}
	slices.SortStableFunc(out, func(a, b steps.Write) int { return a.FinishedAt.Compare(b.FinishedAt) })
	return out
}

// readsStep reports whether a with value holds a template that reads an
// output of step id.
func readsStep(with map[string]any, id string) bool {
	for _, v := range with {
		for _, p := range workflow.References(v) {
			if seg := strings.Split(p, "."); len(seg) >= 2 && seg[0] == "steps" && seg[1] == id {
				return true
			}
		}
	}
	return false
}

// armOutcomes starts the outcome clock of the producers of a step that wrote
// for real: a step type that decides what others write (triage) is checked
// OutcomeDelay after the first write that used its outputs. A producer is
// armed once; one that has a check, tries or a clock already is left alone.
func armOutcomes(ctx context.Context, tx *sql.Tx, e *Engine, st *state, s *workflow.Step, due int64) error {
	seen := map[string]bool{}
	for _, v := range s.With {
		for _, p := range workflow.References(v) {
			seg := strings.Split(p, ".")
			if len(seg) < 2 || seg[0] != "steps" || seen[seg[1]] {
				continue
			}
			seen[seg[1]] = true
			src := st.def.StepByID(seg[1])
			if src == nil {
				continue
			}
			if _, ok := e.impl(src.Uses).(steps.OutcomeChecker); !ok {
				continue
			}
			if _, err := tx.ExecContext(ctx, `UPDATE run_steps SET outcome_due_at = ? WHERE run_id = ? AND step_id = ? AND state = 'done'
				AND outcome_due_at IS NULL AND outcome_check = '' AND outcome_tries = 0`, due, st.run.ID, seg[1]); err != nil {
				return err
			}
		}
	}
	return nil
}

// OutcomeWindow is what the admin API summarizes for one step type of a
// workflow on one repository.
type OutcomeWindow struct {
	StepID string
	Uses   string
	// Outcomes are the checked outcomes of writes in the window, oldest
	// first.
	Outcomes []json.RawMessage
	// Pending counts writes in the window still to be checked: younger than
	// the delay, or waiting for another try.
	Pending int
	// Delay is the time between the write and the check.
	Delay time.Duration
	// Summary is the step type's aggregate of Outcomes (JSON null when none
	// counts), set by OutcomeSummaries.
	Summary json.RawMessage
}

// OutcomeWindows reads the outcomes of workflow id's steps on repository
// repoID whose write finished at or after since, one window per step with
// a checking step type. It reads only the database.
func (e *Engine) OutcomeWindows(ctx context.Context, workflowID, repoID string, since time.Time) ([]OutcomeWindow, error) {
	rows, err := e.o.DB.QueryContext(ctx, `SELECT s.step_id, s.uses, s.outcome_check, s.outcome_due_at IS NOT NULL, s.finished_at
		FROM run_steps s JOIN runs r ON r.id = s.run_id
		WHERE r.workflow_id = ? AND r.repository_id = ? AND r.dry_run = 0 AND s.finished_at >= ?
		  AND (s.outcome_check != '' OR s.outcome_due_at IS NOT NULL)
		ORDER BY s.finished_at, s.id`, workflowID, repoID, store.Millis(since))
	if err != nil {
		return nil, fmt.Errorf("engine: outcomes: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []OutcomeWindow
	byStep := map[string]int{}
	oldest := store.Millis(e.now().Add(-outcomeMaxAge))
	for rows.Next() {
		var stepID, uses, check string
		var armed bool
		var finished int64
		if err := rows.Scan(&stepID, &uses, &check, &armed, &finished); err != nil {
			return nil, err
		}
		if _, ok := e.impl(uses).(steps.OutcomeChecker); !ok {
			continue
		}
		i, ok := byStep[stepID]
		if !ok {
			i = len(out)
			byStep[stepID] = i
			out = append(out, OutcomeWindow{StepID: stepID, Uses: uses, Outcomes: []json.RawMessage{}, Delay: OutcomeDelay})
		}
		switch {
		case check != "":
			out[i].Outcomes = append(out[i].Outcomes, json.RawMessage(check))
		case armed && finished >= oldest:
			// Too old to be checked any more is not pending either.
			out[i].Pending++
		}
	}
	return out, rows.Err()
}

// OutcomeSummaries is OutcomeWindows with each window's Summary filled in
// by its step type.
func (e *Engine) OutcomeSummaries(ctx context.Context, workflowID, repoID string, since time.Time) ([]OutcomeWindow, error) {
	wins, err := e.OutcomeWindows(ctx, workflowID, repoID, since)
	if err != nil {
		return nil, err
	}
	for i := range wins {
		if c, ok := e.impl(wins[i].Uses).(steps.OutcomeChecker); ok {
			if wins[i].Summary, err = c.SummarizeOutcomes(wins[i].Outcomes); err != nil {
				return nil, err
			}
		}
	}
	return wins, nil
}
