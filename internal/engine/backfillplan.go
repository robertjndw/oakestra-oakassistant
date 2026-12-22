package engine

import (
	"context"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
)

// Statuses of a backfill candidate, folded from the workflow's real runs
// on the issue. Dry runs never count: a dry run is not the real thing.
const (
	// BackfillNew has no run of the workflow yet.
	BackfillNew = "new"
	// BackfillFailed has only runs that failed, were cancelled or skipped,
	// which a backfill may run again.
	BackfillFailed = "failed"
	// BackfillActive has a run going or waiting.
	BackfillActive = "active"
	// BackfillDone has a run that finished.
	BackfillDone = "done"
)

// BackfillCandidate is one open issue a backfill could start the workflow
// on, with what the picker shows.
type BackfillCandidate struct {
	Number    int
	Title     string
	URL       string
	Author    string
	Labels    []string
	CreatedAt time.Time
	// Status is one of the Backfill* statuses; RunID the newest real run
	// behind it, "" for new.
	Status string
	RunID  string
}

// BackfillPlan is what a backfill of a workflow on one repository could
// cover.
type BackfillPlan struct {
	Candidates []BackfillCandidate
	// Truncated reports a forge listing cut at its page cap: older issues
	// are not shown.
	Truncated bool
}

// PlanBackfill lists the open issues of the repository that a backfill of
// the workflow could start on, newest first: not opened by the assistant
// and passing the workflow's field checks, each with the status of the
// workflow's real runs on it. It reads the forge once for the listing and
// never asks a model; whether a step type refuses an issue (a triage that
// has its comment already) is only checked when the backfill starts.
func (e *Engine) PlanBackfill(ctx context.Context, workflowID, repoID string) (BackfillPlan, error) {
	w, err := e.Workflow(ctx, workflowID)
	if err != nil {
		return BackfillPlan{}, err
	}
	var n int
	if err := e.o.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM workflow_repositories WHERE workflow_id = ? AND repository_id = ?`,
		w.ID, repoID).Scan(&n); err != nil {
		return BackfillPlan{}, err
	}
	if n == 0 {
		return BackfillPlan{}, &StateError{Msg: "The workflow does not run on this repository."}
	}
	repo, err := e.o.Repos.GetRepository(ctx, repoID)
	if err != nil {
		return BackfillPlan{}, err
	}
	fg, err := e.o.Forges.ForConnection(ctx, repo.ConnectionID)
	if err != nil {
		return BackfillPlan{}, err
	}
	issues, truncated, err := fg.ListOpenIssues(ctx, repo.Repo)
	if err != nil {
		return BackfillPlan{}, err
	}
	me, err := selfOf(ctx, fg)
	if err != nil {
		return BackfillPlan{}, err
	}
	ref, err := e.repoRef(ctx, repo)
	if err != nil {
		return BackfillPlan{}, err
	}
	known, err := e.backfillRuns(ctx, w.ID, repo.ID)
	if err != nil {
		return BackfillPlan{}, err
	}
	out := BackfillPlan{Candidates: []BackfillCandidate{}, Truncated: truncated}
	for _, is := range issues {
		if me.is(is.Author.Login) {
			continue
		}
		item := issueData(is, ref, me)
		if ok, decided := e.freeCheck(ctx, w.Name, w.run.If, map[string]any{"item": item,
			"event": map[string]any{"name": "backfill", "item": item}}); decided && !ok {
			continue
		}
		c := BackfillCandidate{Number: is.Number, Title: is.Title, URL: is.URL, Author: is.Author.Login,
			Labels: append([]string{}, is.Labels...), CreatedAt: is.CreatedAt, Status: BackfillNew}
		if k, ok := known[is.Number]; ok {
			c.Status, c.RunID = k.status, k.runID
		}
		out.Candidates = append(out.Candidates, c)
	}
	return out, nil
}

type backfillRun struct {
	status, runID string
}

// backfillRuns folds the real runs of a workflow on a repository's issues
// into one status per issue, as backfillStatus does for one: live beats
// done, which beats the rest; within a status the newest run wins.
func (e *Engine) backfillRuns(ctx context.Context, workflowID, repoID string) (map[int]backfillRun, error) {
	rows, err := e.o.DB.QueryContext(ctx, `SELECT id, item_number, state FROM runs WHERE workflow_id = ? AND repository_id = ?
		AND item_kind = ? AND dry_run = 0 ORDER BY created_at DESC, id DESC`, workflowID, repoID, kindOf(forge.IssueSubject(0)))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	rank := map[string]int{BackfillFailed: 1, BackfillDone: 2, BackfillActive: 3}
	out := map[int]backfillRun{}
	for rows.Next() {
		var id, state string
		var num int
		if err := rows.Scan(&id, &num, &state); err != nil {
			return nil, err
		}
		var st string
		switch state {
		case StateDone:
			st = BackfillDone
		case StateFailed, StateCancelled, StateSkipped:
			st = BackfillFailed
		default:
			// Running, waiting, or a state this version does not know: a
			// backfill never runs over it.
			st = BackfillActive
		}
		if cur, ok := out[num]; !ok || rank[st] > rank[cur.status] {
			out[num] = backfillRun{status: st, runID: id}
		}
	}
	return out, rows.Err()
}
