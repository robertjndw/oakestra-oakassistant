package engine

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// Statuses of a backfill candidate, folded from the workflow's real runs
// on the item (for a workflow that runs once per head, on its current head).
// Dry runs never count: a dry run is not the real thing.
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

// BackfillCandidate is one open issue or pull request a backfill could
// start the workflow on, with what the picker shows.
type BackfillCandidate struct {
	Number    int
	Title     string
	URL       string
	Author    string
	Labels    []string
	CreatedAt time.Time
	// Draft is only ever true for a pull request.
	Draft bool
	// Status is one of the Backfill* statuses; RunID the newest real run
	// behind it, "" for new.
	Status string
	RunID  string
}

// BackfillPlan is what a backfill of a workflow on one repository could
// cover.
type BackfillPlan struct {
	Candidates []BackfillCandidate
	// Truncated reports a forge listing cut at its page cap: older items
	// are not shown.
	Truncated bool
}

// PlanBackfill lists the open issues of the repository, or its open pull
// requests, that a backfill of the workflow could start on, newest first:
// the ones that pass the workflow's field checks, each with the status of the
// workflow's real runs on it. It reads the forge once for the
// listing and never asks a model; whether a step type refuses an item (a
// triage that has its comment already) is only checked when the backfill
// starts.
func (e *Engine) PlanBackfill(ctx context.Context, workflowID, repoID string, pulls bool) (BackfillPlan, error) {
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
	items, truncated, err := e.openItems(ctx, fg, repo, w.run, pulls)
	if err != nil {
		return BackfillPlan{}, err
	}
	known, err := e.backfillRuns(ctx, w.ID, repo.ID, items)
	if err != nil {
		return BackfillPlan{}, err
	}
	out := BackfillPlan{Candidates: []BackfillCandidate{}, Truncated: truncated}
	for _, it := range items {
		if !e.mayBackfill(ctx, w, it) {
			continue
		}
		c := it.show
		if k, ok := known[c.Number]; ok {
			c.Status, c.RunID = k.status, k.runID
		}
		out.Candidates = append(out.Candidates, c)
	}
	return out, nil
}

// openItem is an open issue or pull request as a backfill sees it.
type openItem struct {
	subject forge.Subject
	// head is the pull request's head commit if the workflow runs once per
	// head, else "".
	head string
	data map[string]any
	show BackfillCandidate
}

// openItems reads the open issues or pull requests of a repository, newest
// first. Issues the assistant opened are left out. Its pull requests stay in:
// the workflow's condition decides about them, as for an automatic trigger.
func (e *Engine) openItems(ctx context.Context, fg forge.Forge, repo forge.Repository, def *workflow.Definition, pulls bool) ([]openItem, bool, error) {
	me, err := selfOf(ctx, fg)
	if err != nil {
		return nil, false, err
	}
	ref, err := e.repoRef(ctx, repo)
	if err != nil {
		return nil, false, err
	}
	out := []openItem{}
	if !pulls {
		issues, truncated, err := fg.ListOpenIssues(ctx, repo.Repo)
		if err != nil {
			return nil, false, err
		}
		for _, is := range issues {
			if me.is(is.Author.Login) {
				continue
			}
			out = append(out, openItem{subject: forge.IssueSubject(is.Number), data: issueData(is, ref, me),
				show: BackfillCandidate{Number: is.Number, Title: is.Title, URL: is.URL, Author: is.Author.Login,
					Labels: append([]string{}, is.Labels...), CreatedAt: is.CreatedAt, Status: BackfillNew}})
		}
		return out, truncated, nil
	}
	list, truncated, err := fg.ListOpenPulls(ctx, repo.Repo)
	if err != nil {
		return nil, false, err
	}
	perHead := slices.ContainsFunc(def.Listeners(), func(l workflow.Listener) bool {
		return cmp.Or(l.Match.OncePer, def.OncePer) == workflow.OncePerHead
	})
	for _, p := range list {
		it := openItem{subject: forge.PullSubject(p.Number), data: pullData(p, ref, me),
			show: BackfillCandidate{Number: p.Number, Title: p.Title, URL: p.URL, Author: p.Author.Login,
				Labels: append([]string{}, p.Labels...), CreatedAt: p.CreatedAt, Draft: p.Draft, Status: BackfillNew}}
		if perHead {
			it.head = p.HeadSHA
		}
		out = append(out, it)
	}
	return out, truncated, nil
}

// backfillEvent is event.name of a backfilled run. Pull requests use "manual"
// because the review template's condition only accepts drafts under that name;
// with "backfill" the picker would hide them.
func backfillEvent(s forge.Subject) string {
	if s.Pull {
		return "manual"
	}
	return "backfill"
}

// mayBackfill is false when the field checks of the workflow's condition
// already refuse the item. Questions to a model are left to the run.
func (e *Engine) mayBackfill(ctx context.Context, w Workflow, it openItem) bool {
	ok, decided := e.freeCheck(ctx, w.Name, w.run.If, map[string]any{"item": it.data,
		"event": map[string]any{"name": backfillEvent(it.subject), "item": it.data}})
	return ok || !decided
}

type backfillRun struct {
	status, runID string
}

// backfillRuns folds the real runs of a workflow on the items (all of one
// kind) into one status per item, as backfillStatus does for one: live beats
// done, which beats the rest; within a status the newest run wins.
func (e *Engine) backfillRuns(ctx context.Context, workflowID, repoID string, items []openItem) (map[int]backfillRun, error) {
	out := map[int]backfillRun{}
	if len(items) == 0 {
		return out, nil
	}
	heads := make(map[int]string, len(items))
	for _, it := range items {
		heads[it.subject.Number] = it.head
	}
	rows, err := e.o.DB.QueryContext(ctx, `SELECT id, item_number, state, COALESCE(json_extract(data, '$.item.head_sha'), '') FROM runs WHERE workflow_id = ? AND repository_id = ?
		AND item_kind = ? AND dry_run = 0 ORDER BY created_at DESC, id DESC`, workflowID, repoID, kindOf(items[0].subject))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	rank := map[string]int{BackfillFailed: 1, BackfillDone: 2, BackfillActive: 3}
	for rows.Next() {
		var id, state, head string
		var num int
		if err := rows.Scan(&id, &num, &state, &head); err != nil {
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
		if want := heads[num]; want != "" && head != want && st != BackfillActive {
			continue
		}
		if cur, ok := out[num]; !ok || rank[st] > rank[cur.status] {
			out[num] = backfillRun{status: st, runID: id}
		}
	}
	return out, rows.Err()
}
