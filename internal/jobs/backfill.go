package jobs

import (
	"context"
	"errors"
	"fmt"

	"github.com/robertjndw/oakestra-oakassistant/internal/features"
)

// MaxBackfill caps the jobs one backfill request queues. Every job is a
// full model run, so a large backlog has to go in several batches.
const MaxBackfill = 100

// ErrNoBackfill means the feature cannot run on existing items.
var ErrNoBackfill = errors.New("jobs: feature has no backfill")

// BackfillStatus says where a backfill candidate stands.
type BackfillStatus string

// Statuses of a backfill candidate. Only dry runs are ignored: a dry run
// never stands in for the real job.
const (
	// BackfillNew has no job of the feature yet.
	BackfillNew BackfillStatus = "new"
	// BackfillFailed has only jobs that failed or were cancelled.
	BackfillFailed BackfillStatus = "failed"
	// BackfillActive has a job waiting or running.
	BackfillActive BackfillStatus = "active"
	// BackfillDone has a job that finished.
	BackfillDone BackfillStatus = "done"
)

// Queueable reports whether a backfill may queue a job for the status.
func (s BackfillStatus) Queueable() bool { return s == BackfillNew || s == BackfillFailed }

// BackfillItem is one candidate with its status.
type BackfillItem struct {
	features.BackfillCandidate
	Status BackfillStatus
	// JobID is the job behind Status (the newest of its kind), "" for new.
	JobID string
}

// BackfillPlan is what a backfill of a repository's feature would cover.
type BackfillPlan struct {
	// Mode is the repository's mode of the feature, possibly off.
	Mode  features.Mode
	Items []BackfillItem
	// Truncated reports a forge listing cut at its page cap: there are
	// older items the plan does not show.
	Truncated bool
}

// BackfillRequest asks for jobs on some of a plan's items.
type BackfillRequest struct {
	RepositoryID string
	Feature      string
	Numbers      []int
	DryRun       bool
}

// BackfillSkip is a requested number that got no job, with why.
type BackfillSkip struct {
	Number int
	Reason string
}

// BackfillResult is what a backfill request queued and skipped.
type BackfillResult struct {
	Queued  []Job
	Skipped []BackfillSkip
}

// PlanBackfill lists what a backfill of feature on the repository could
// queue: the feature's candidates from the forge, each with the status of
// the jobs it has already. It writes nothing.
func (m *Manager) PlanBackfill(ctx context.Context, repositoryID, feature string) (BackfillPlan, error) {
	t, err := m.target(ctx, repositoryID, feature)
	if err != nil {
		return BackfillPlan{}, err
	}
	return m.plan(ctx, t)
}

func (m *Manager) plan(ctx context.Context, t target) (BackfillPlan, error) {
	b, ok := t.feature.(features.Backfiller)
	if !ok {
		return BackfillPlan{}, ErrNoBackfill
	}
	cands, truncated, err := b.BackfillCandidates(ctx, t.forge, t.repo)
	if err != nil {
		return BackfillPlan{}, err
	}
	known, err := m.subjectJobs(ctx, t.repo.ID, t.feature.Info().ID)
	if err != nil {
		return BackfillPlan{}, err
	}
	out := BackfillPlan{Mode: t.mode, Items: make([]BackfillItem, 0, len(cands)), Truncated: truncated}
	for _, c := range cands {
		it := BackfillItem{BackfillCandidate: c, Status: BackfillNew}
		if k, ok := known[subjectKey{c.Trigger.Subject.Pull, c.Trigger.Subject.Number}]; ok {
			it.Status, it.JobID = k.status, k.jobID
		}
		out.Items = append(out.Items, it)
	}
	return out, nil
}

// Backfill queues jobs on the requested numbers of a fresh plan. A number
// that is no longer a candidate, or got a job since the plan was shown,
// is skipped with a reason rather than failing the request, since the
// forge and the queue move while someone picks. An error is returned only
// when nothing was queued.
func (m *Manager) Backfill(ctx context.Context, req BackfillRequest) (BackfillResult, error) {
	if len(req.Numbers) > MaxBackfill {
		return BackfillResult{}, &StateError{Msg: fmt.Sprintf("a backfill queues at most %d jobs at a time", MaxBackfill)}
	}
	t, err := m.target(ctx, req.RepositoryID, req.Feature)
	if err != nil {
		return BackfillResult{}, err
	}
	mode, err := runMode(t.mode, req.DryRun)
	if err != nil {
		return BackfillResult{}, err
	}
	p, err := m.plan(ctx, t)
	if err != nil {
		return BackfillResult{}, err
	}
	byNumber := make(map[int]BackfillItem, len(p.Items))
	for _, it := range p.Items {
		byNumber[it.Trigger.Subject.Number] = it
	}
	out := BackfillResult{Queued: []Job{}, Skipped: []BackfillSkip{}}
	seen := map[int]bool{}
	for i, n := range req.Numbers {
		if seen[n] {
			continue
		}
		seen[n] = true
		it, ok := byNumber[n]
		switch {
		case !ok:
			out.Skipped = append(out.Skipped, BackfillSkip{Number: n, Reason: "It is not open any more, or it is not something this feature runs on."})
			continue
		case it.Status == BackfillActive:
			out.Skipped = append(out.Skipped, BackfillSkip{Number: n, Reason: "A job is already waiting or running on it."})
			continue
		case it.Status == BackfillDone:
			out.Skipped = append(out.Skipped, BackfillSkip{Number: n, Reason: "It was handled already."})
			continue
		}
		tr := it.Trigger
		// Manual lets a failed or cancelled job under the same key run
		// again instead of standing in the way.
		tr.Manual = true
		j, created, err := m.Enqueue(ctx, Enqueue{Repo: t.repo, Kind: t.forge.Kind(), Feature: req.Feature, Trigger: tr,
			Mode: mode, DryRun: req.DryRun})
		if err != nil {
			if len(out.Queued) == 0 {
				return BackfillResult{}, err
			}
			// Jobs are queued already: an error answer would hide them
			// and invite a second click, so the rest are reported as
			// skipped instead.
			m.log.Warn("jobs: backfill stopped early", "repository", req.RepositoryID, "feature", req.Feature, "err", err)
			delete(seen, n)
			for _, rest := range req.Numbers[i:] {
				if !seen[rest] {
					seen[rest] = true
					out.Skipped = append(out.Skipped, BackfillSkip{Number: rest, Reason: "The batch stopped on an error before this one; try it again."})
				}
			}
			return out, nil
		}
		if !created {
			out.Skipped = append(out.Skipped, BackfillSkip{Number: n, Reason: "A job is already waiting or running on it."})
			continue
		}
		out.Queued = append(out.Queued, j)
	}
	return out, nil
}

type subjectKey struct {
	pull   bool
	number int
}

type subjectJob struct {
	status BackfillStatus
	jobID  string
}

// subjectJobs folds the real (not dry run) jobs of a repository's feature
// into one status per subject: waiting or running beats finished, which
// beats failed, and within a status the newest job wins.
func (m *Manager) subjectJobs(ctx context.Context, repositoryID, feature string) (map[subjectKey]subjectJob, error) {
	rows, err := m.o.DB.QueryContext(ctx, `SELECT id, subject_kind, number, state FROM jobs
		WHERE repository_id = ? AND feature = ? AND dry_run = 0 ORDER BY created_at DESC`, repositoryID, feature)
	if err != nil {
		return nil, fmt.Errorf("jobs: backfill status: %w", err)
	}
	defer rows.Close()
	rank := map[BackfillStatus]int{BackfillFailed: 1, BackfillDone: 2, BackfillActive: 3}
	out := map[subjectKey]subjectJob{}
	for rows.Next() {
		var id, kind string
		var number int
		var state State
		if err := rows.Scan(&id, &kind, &number, &state); err != nil {
			return nil, fmt.Errorf("jobs: backfill status: %w", err)
		}
		var st BackfillStatus
		switch state {
		case StateQueued, StateLaunching, StateRunning, StatePublishing:
			st = BackfillActive
		case StateDone:
			st = BackfillDone
		case StateFailed, StateCancelled:
			st = BackfillFailed
		default:
			// A state this version does not know is treated as live, so a
			// backfill never runs over it.
			st = BackfillActive
		}
		k := subjectKey{kind == "pull", number}
		if cur, ok := out[k]; !ok || rank[st] > rank[cur.status] {
			out[k] = subjectJob{status: st, jobID: id}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("jobs: backfill status: %w", err)
	}
	return out, nil
}
