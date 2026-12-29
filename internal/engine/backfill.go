package engine

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// MaxBackfill caps the runs one backfill request starts. Every run may be
// a full model run, so a large backlog has to go in several batches.
const MaxBackfill = 100

// BackfillRequest asks for runs of a workflow on some open issues, or on
// some open pull requests.
type BackfillRequest struct {
	WorkflowID   string
	RepositoryID string
	// Pulls says that Numbers are pull requests rather than issues.
	Pulls   bool
	Numbers []int
	DryRun  bool
	// By is the admin's login: event.author of the runs.
	By string
}

// BackfillSkip is a requested number that got no run, with why.
type BackfillSkip struct {
	Number int
	Reason string
}

// BackfillResult is what a backfill request started and skipped.
type BackfillResult struct {
	Started []Run
	Skipped []BackfillSkip
}

// Backfill starts the workflow on open issues that nobody handled yet: an
// issue the assistant did not open itself, without a real run that is live
// or finished, and that the workflow's step types do not refuse (a triage
// that has a triage comment already). With Pulls it does the same for open
// pull requests. If the workflow runs once per head, only runs on the current
// head count. The runs are manual, so no flood cap
// applies, but they sit under the key of the automatic trigger: an issue
// is run automatically or by a backfill, never both. A number that no
// longer qualifies is skipped with a reason, since the forge and the
// queue move while someone picks; an error is returned only when nothing
// was started.
func (e *Engine) Backfill(ctx context.Context, req BackfillRequest) (BackfillResult, error) {
	if len(req.Numbers) > MaxBackfill {
		return BackfillResult{}, &StateError{Msg: fmt.Sprintf("a backfill starts at most %d runs at a time", MaxBackfill)}
	}
	w, err := e.Workflow(ctx, req.WorkflowID)
	if err != nil {
		return BackfillResult{}, err
	}
	if !w.Enabled && !req.DryRun {
		return BackfillResult{}, &StateError{Msg: "The workflow is switched off; only a dry run can run it."}
	}
	if workflow.IsItemLess(w.run, e.catalog) {
		return BackfillResult{}, &StateError{Msg: "The workflow's triggers have no issue or pull request, so there is nothing open to start it on."}
	}
	var n int
	if err := e.o.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM workflow_repositories WHERE workflow_id = ? AND repository_id = ?`,
		w.ID, req.RepositoryID).Scan(&n); err != nil {
		return BackfillResult{}, err
	}
	if n == 0 {
		return BackfillResult{}, &StateError{Msg: "The workflow does not run on this repository."}
	}
	repo, err := e.o.Repos.GetRepository(ctx, req.RepositoryID)
	if err != nil {
		return BackfillResult{}, err
	}
	fg, err := e.o.Forges.ForConnection(ctx, repo.ConnectionID)
	if err != nil {
		return BackfillResult{}, err
	}
	items, _, err := e.openItems(ctx, fg, repo, w.run, req.Pulls)
	if err != nil {
		return BackfillResult{}, err
	}
	open := make(map[int]openItem, len(items))
	for _, it := range items {
		open[it.subject.Number] = it
	}

	out := BackfillResult{Started: []Run{}, Skipped: []BackfillSkip{}}
	seen := map[int]bool{}
	for i, num := range req.Numbers {
		if seen[num] {
			continue
		}
		seen[num] = true
		skip := func(why string) { out.Skipped = append(out.Skipped, BackfillSkip{Number: num, Reason: why}) }
		it, ok := open[num]
		if !ok {
			skip("It is not open any more, or it is not something this workflow runs on.")
			continue
		}
		status, err := e.backfillStatus(ctx, w.ID, repo.ID, it)
		if err != nil {
			return e.backfillFailed(out, req, i, err)
		}
		switch status {
		case StateRunning, StateWaiting:
			skip("A run is already waiting or running on it.")
			continue
		case StateDone:
			skip("It was handled already.")
			continue
		}
		if !e.mayBackfill(ctx, w, it) {
			skip("It is not open any more, or it is not something this workflow runs on.")
			continue
		}
		refused, err := e.startCheck(ctx, fg, repo, w.run, &incoming{subject: it.subject})
		if err != nil {
			return e.backfillFailed(out, req, i, err)
		}
		if refused {
			skip("It was handled already.")
			continue
		}
		run, started, err := e.startBackfill(ctx, w, repo, it, req)
		if err != nil {
			return e.backfillFailed(out, req, i, err)
		}
		if !started {
			skip("A run is already waiting or running on it.")
			continue
		}
		out.Started = append(out.Started, run)
	}
	if len(out.Started) > 0 {
		e.Wake()
	}
	return out, nil
}

// backfillFailed ends a batch on an error: when nothing was started the
// error is the answer; otherwise an error answer would hide the started
// runs and invite a second click, so the rest is reported as skipped.
func (e *Engine) backfillFailed(out BackfillResult, req BackfillRequest, at int, err error) (BackfillResult, error) {
	if len(out.Started) == 0 {
		return BackfillResult{}, err
	}
	e.log.Warn("engine: backfill stopped early", "repository", req.RepositoryID, "workflow", req.WorkflowID, "err", err)
	done := map[int]bool{}
	for _, s := range out.Skipped {
		done[s.Number] = true
	}
	for _, r := range out.Started {
		done[r.Subject.Number] = true
	}
	for _, rest := range req.Numbers[at:] {
		if !done[rest] {
			done[rest] = true
			out.Skipped = append(out.Skipped, BackfillSkip{Number: rest, Reason: "The batch stopped on an error before this one; try it again."})
		}
	}
	return out, nil
}

// backfillStatus folds the real (not dry run) runs of a workflow on an
// item into one state: live beats done, which beats the rest, "" for none.
// If the item has a head, runs that ended on another head are ignored.
func (e *Engine) backfillStatus(ctx context.Context, workflowID, repoID string, it openItem) (string, error) {
	rows, err := e.o.DB.QueryContext(ctx, `SELECT state FROM runs WHERE workflow_id = ? AND repository_id = ? AND item_kind = ?
		AND item_number = ? AND dry_run = 0
		AND (? = '' OR state NOT IN ('done', 'failed', 'cancelled', 'skipped') OR json_extract(data, '$.item.head_sha') = ?)`,
		workflowID, repoID, kindOf(it.subject), it.subject.Number, it.head, it.head)
	if err != nil {
		return "", err
	}
	defer func() { _ = rows.Close() }()
	rank := map[string]int{StateDone: 2, StateRunning: 3, StateWaiting: 3}
	best, bestRank := "", 0
	for rows.Next() {
		var st string
		if err := rows.Scan(&st); err != nil {
			return "", err
		}
		r, known := rank[st]
		if !known && st != StateFailed && st != StateCancelled && st != StateSkipped {
			// A state this version does not know is treated as live, so a
			// backfill never runs over it.
			st, r = StateRunning, 3
		}
		if r > bestRank {
			best, bestRank = st, r
		}
	}
	return best, rows.Err()
}

// startBackfill inserts the run under the automatic trigger's key; a
// failed, cancelled or skipped run under it steps aside, like a command
// lets it.
func (e *Engine) startBackfill(ctx context.Context, w Workflow, repo forge.Repository, it openItem,
	req BackfillRequest) (Run, bool, error) {
	s, scope := it.subject, "item"
	if it.head != "" {
		scope = "head:" + it.head
	}
	nr := newRun{workflow: w, repo: repo, subject: s, key: dedupeKey(w.ID, repo.ID, s, scope), item: it.data,
		event: eventData(backfillEvent(s), req.By, it.data, nil, nil), author: req.By, dryRun: req.DryRun}
	if req.DryRun {
		nr.key = dedupeKey(w.ID, repo.ID, s, "backfill:"+store.NewID(""))
	}
	var id string
	err := e.tx(ctx, "backfill-run", func(tx *sql.Tx) error {
		id = ""
		if open, err := stillOpen(ctx, tx, w.ID, req.DryRun); err != nil {
			return err
		} else if !open {
			return errClosed
		}
		if !req.DryRun {
			var oid, cur string
			err := tx.QueryRowContext(ctx, `SELECT id, state FROM runs WHERE dedupe_key = ?`, nr.key).Scan(&oid, &cur)
			switch {
			case errors.Is(err, sql.ErrNoRows):
			case err != nil:
				return err
			case cur == StateFailed || cur == StateCancelled || cur == StateSkipped:
				if err := supersedeTx(ctx, tx, oid); err != nil {
					return err
				}
			default:
				return nil
			}
			live, err := liveRunsOf(ctx, tx, w.ID, repo.ID, s)
			if err != nil {
				return err
			}
			if len(live) > 0 {
				return nil
			}
		}
		var err error
		id, err = e.insertRunTx(ctx, tx, nr)
		return err
	})
	if err != nil || id == "" {
		return Run{}, false, err
	}
	run, err := getRun(ctx, e.o.DB, id)
	return run, err == nil, err
}
