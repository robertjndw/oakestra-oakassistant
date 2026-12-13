package fixissue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/robertjndw/oakestra-oakassistant/internal/featurekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/features"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
)

// Reasons a job is skipped, as the job list shows them.
const (
	skipBuilding  = "A fix for this issue is already being built; /oak stop ends it."
	skipNoPlan    = "There is no approved plan for this issue any more."
	skipNotApply  = "Fix issue is not set to apply for this repository, so nothing is built."
	skipNoCommits = "This forge connection cannot push branches or open pull requests, so nothing is built."
	skipNoRun     = "This pull request is not one OakAssistant is working on any more."
	skipPullGone  = "The pull request was merged or closed before the job started."
	skipNoItems   = "There is no review feedback left to answer."
)

// phaseOf is the job's phase; jobs queued without one (an older row, a
// manual run of another version) plan.
func phaseOf(job features.Job) string {
	if job.Phase == "" {
		return features.PhasePlan
	}
	return job.Phase
}

// Prepare implements features.Feature. A plan job reads the default
// branch with read-only tools. An implement job edits a copy pinned to the
// default branch head, which is remembered as the commit the change must
// be based on. A feedback job edits the head of the bot's own branch, so
// no fork's code is ever checked out with the edit or run tools.
func (f *Feature) Prepare(ctx context.Context, fg forge.Forge, repo forge.Repository, job features.Job) (features.Prepared, error) {
	o := features.ParseOptions[Options](job.Options)
	switch phaseOf(job) {
	case features.PhasePlan:
		return f.preparePlan(ctx, fg, repo, job, o)
	case features.PhaseImplement:
		return f.prepareImplement(ctx, fg, repo, job, o)
	case features.PhaseFeedback:
		return f.prepareFeedback(ctx, fg, repo, job, o)
	}
	return features.Prepared{}, features.Permanent(fmt.Errorf("fix issue has no phase %q", job.Phase))
}

func baseInputs(o Options) featurekit.FixInputs {
	return featurekit.FixInputs{MaxChangedFiles: o.maxChangedFiles(), ProtectedPaths: o.protectedPaths(), Instructions: o.instructions()}
}

func prepared(o Options, subject jobapi.Subject, comments []jobapi.Comment, refs jobapi.Repo, in featurekit.FixInputs, toolSet string) (features.Prepared, error) {
	raw, err := json.Marshal(in)
	if err != nil {
		return features.Prepared{}, err
	}
	return features.Prepared{Subject: subject, Comments: comments, Refs: refs, Inputs: raw, ToolSet: toolSet,
		MaxChangedFiles: o.maxChangedFiles()}, nil
}

func (f *Feature) preparePlan(ctx context.Context, fg forge.Forge, repo forge.Repository, job features.Job, o Options) (features.Prepared, error) {
	if job.Subject.Pull {
		return features.Prepared{}, features.Permanent(errors.New("fix issue plans issues, not pull requests"))
	}
	ic, err := features.ReadIssue(ctx, fg, repo.Repo, job.Subject.Number, job.DryRun)
	if err != nil {
		return features.Prepared{}, err
	}
	r, found, err := f.get(ctx, repo.ID, job.Subject.Number)
	if err != nil {
		return features.Prepared{}, err
	}
	in := baseInputs(o)
	in.Note, in.NoteAuthor = f.eventNote(fg, job.Event)
	// A note on an issue that has a plan asks to change that plan, also
	// when the run was stopped since: the next plan should not repeat what
	// was just turned down or found impossible.
	if p, ok := r.planned(); found && ok && in.Note != "" && r.state != stateDone {
		in.Previous = &featurekit.FixPrevious{Plan: p}
		if r.state == stateStopped {
			in.Previous.Outcome = r.status
		}
	}
	if !job.DryRun {
		// The run goes back to planning here and not when the command was
		// seen, so a thumbs-up that lands on the old text while the new one
		// is written approves nothing.
		ok, err := f.begin(ctx, repo.ID, job.Subject.Number)
		if err != nil {
			return features.Prepared{}, err
		}
		if !ok {
			return features.Prepared{}, features.Skip(skipBuilding)
		}
	}
	return prepared(o, ic.Subject(), ic.Comments, ic.Refs(), in, jobapi.ToolSetReadOnly)
}

func (f *Feature) prepareImplement(ctx context.Context, fg forge.Forge, repo forge.Repository, job features.Job, o Options) (features.Prepared, error) {
	if job.Subject.Pull {
		return features.Prepared{}, features.Permanent(errors.New("fix issue implements plans of issues, not pull requests"))
	}
	if job.Mode != features.ModeApply {
		return features.Prepared{}, features.Skip(skipNotApply)
	}
	if !fg.Capabilities().Commits {
		return features.Prepared{}, features.Skip(skipNoCommits)
	}
	ic, err := features.ReadIssue(ctx, fg, repo.Repo, job.Subject.Number, job.DryRun)
	if err != nil {
		return features.Prepared{}, err
	}
	r, found, err := f.get(ctx, repo.ID, job.Subject.Number)
	if err != nil {
		return features.Prepared{}, err
	}
	p, ok := r.planned()
	if !found || !ok || (r.state != stateAwaiting && r.state != stateImplement) {
		return features.Prepared{}, features.Skip(skipNoPlan)
	}
	if !job.DryRun {
		moved, err := f.update(ctx, r, []string{stateAwaiting, stateImplement},
			set{"state", stateImplement}, set{"base_sha", ic.Branch.SHA})
		if err != nil {
			return features.Prepared{}, err
		}
		if !moved {
			return features.Prepared{}, features.Skip(skipNoPlan)
		}
		if _, err := f.writeStatus(ctx, fg, repo, r, statusApproved(r.approvedBy)); err != nil {
			return features.Prepared{}, err
		}
	}
	in := baseInputs(o)
	in.Plan = &p
	// The job asks for the run tool; package jobs grants it only where the
	// repository has reproduction on, and the runner only when it can
	// confine commands.
	return prepared(o, ic.Subject(), ic.Comments, ic.Refs(), in, jobapi.ToolSetEditRun)
}

func (f *Feature) prepareFeedback(ctx context.Context, fg forge.Forge, repo forge.Repository, job features.Job, o Options) (features.Prepared, error) {
	if !job.Subject.Pull {
		return features.Prepared{}, features.Permanent(errors.New("fix issue answers feedback on pull requests, not issues"))
	}
	if job.Mode != features.ModeApply {
		return features.Prepared{}, features.Skip(skipNotApply)
	}
	r, found, err := f.byPull(ctx, repo.ID, job.Subject.Number)
	if err != nil {
		return features.Prepared{}, err
	}
	if !found || r.state != statePROpen {
		return features.Prepared{}, features.Skip(skipNoRun)
	}
	pull, err := fg.GetPull(ctx, repo.Repo, r.prNumber)
	if err != nil {
		return features.Prepared{}, err
	}
	if pull.State != forge.StateOpen {
		return features.Prepared{}, features.Skip(skipPullGone)
	}
	// The run only ever writes to its own branch in this repository. A
	// pull request that no longer comes from it is not the bot's to edit.
	if pull.IsFork || pull.HeadRef != r.branch {
		return features.Prepared{}, features.Skip(skipNoRun)
	}
	who, err := newApprovers(ctx, fg, repo.Repo, o)
	if err != nil {
		return features.Prepared{}, err
	}
	items, err := f.pending(ctx, fg, repo, r, who, job.Event)
	if err != nil {
		return features.Prepared{}, err
	}
	if len(items) == 0 {
		return features.Prepared{}, features.Skip(skipNoItems)
	}
	in := baseInputs(o)
	if p, ok := r.planned(); ok {
		in.Plan = &p
	}
	if is, err := fg.GetIssue(ctx, repo.Repo, r.issue); err == nil {
		in.Issue = &featurekit.FixIssueRef{Number: is.Number, Title: is.Title, Body: is.Body}
	} else if !errors.Is(err, forge.ErrNotFound) {
		return features.Prepared{}, err
	}
	for _, it := range items {
		in.Feedback = append(in.Feedback, featurekit.FixFeedback{ID: it.id, Kind: it.kind, Author: it.fb.Author,
			Path: it.fb.Path, Line: it.fb.Line, DiffHunk: it.fb.DiffHunk, Body: it.fb.Body})
	}
	subject := jobapi.Subject{Kind: jobapi.SubjectPull, Number: pull.Number, Title: pull.Title, Body: pull.Body,
		Author: pull.Author.Login, URL: pull.URL, Draft: pull.Draft, Labels: pull.Labels}
	// The checkout is the branch head as it is now, not the head the
	// trigger saw: the commit has to go on top of the current one anyway,
	// and a job on a stale head could only end in a conflict.
	refs := jobapi.Repo{HeadSHA: pull.HeadSHA, HeadRef: pull.HeadRef, BaseSHA: pull.BaseSHA, BaseRef: pull.BaseRef}
	return prepared(o, subject, nil, refs, in, jobapi.ToolSetEditRun)
}
