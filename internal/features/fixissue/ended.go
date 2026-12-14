package fixissue

import (
	"context"
	"fmt"
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/features"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
)

var _ features.JobEndObserver = (*Feature)(nil)

// maxEndReason caps the reason a status line quotes: one sentence, not the
// whole error.
const maxEndReason = 160

// JobEnded implements features.JobEndObserver: a plan or implement job that
// ended without publishing stops its run, and the plan comment says why in
// one line and how to try again, instead of "working on it" for good.
//
// It acts only while the run is still where the job put it (planning for
// a plan job, implementing for an implement job). Package jobs leaves the
// call out while another job on the issue is live, the only other job
// that could have put the run there. Everywhere else the feature has said
// its word already: a Skip of its own (closed issue, stopped run, not apply), a
// refused change set (giveUp) or a person's /oak stop.
//
// A feedback job changes nothing: the pull request stays open and
// watched. Its watch key stays too, on purpose. Clearing it would make
// the next Watch return the same manual trigger, which reruns the failed
// job, and a job that fails for good (steps, budget) would then run after
// every poll. New feedback, a new head or "/oak fix <change>" on the pull
// request each start a job of their own, and that job takes up the
// unanswered feedback with it.
func (f *Feature) JobEnded(ctx context.Context, fg forge.Forge, repo forge.Repository, job features.Job, reason string) error {
	if job.DryRun || job.Subject.Pull {
		return nil
	}
	r, found, err := f.get(ctx, repo.ID, job.Subject.Number)
	if err != nil || !found {
		return err
	}
	why := endReason(reason)
	var status string
	var from string
	switch phaseOf(job) {
	case features.PhasePlan:
		from = statePlanning
		status = f.statusNoPlan(why, r)
	case features.PhaseImplement:
		from = stateImplement
		status = f.statusFailed(why)
	default:
		return nil
	}
	if r.state != from {
		return nil
	}
	moved, err := f.update(ctx, r, []string{from}, set{"state", stateStopped})
	if err != nil || !moved {
		return err
	}
	_, err = f.writeStatus(ctx, fg, repo, r, status)
	return err
}

// statusNoPlan is the status of a plan job that ended without a plan. On a
// revision the comment still shows the earlier plan, so the line says that
// no new one came of the request.
func (f *Feature) statusNoPlan(why string, r run) string {
	if _, ok := r.planned(); ok {
		return fmt.Sprintf("No new plan: %s %s to try again.", why, f.command(CommandFix+" <change>"))
	}
	return fmt.Sprintf("No plan: %s %s to try again.", why, f.command(CommandFix))
}

// endReason makes a job's stored error the sentence of a status line: its
// first sentence, on one line, clipped and safe to post. The error is plain
// language already; this keeps a long one from filling the comment.
func endReason(reason string) string {
	s := features.OneLine(reason)
	if i := strings.Index(s, ". "); i >= 0 {
		s = s[:i+1]
	}
	if s == "" {
		s = "The job ended without a result."
	}
	if c, cut := features.Clip(s, maxEndReason); cut {
		s = strings.TrimRight(c, " .,;:") + "..."
	}
	if !strings.HasSuffix(s, ".") && !strings.HasSuffix(s, "!") && !strings.HasSuffix(s, "?") {
		s += "."
	}
	return features.SafeText(s)
}
