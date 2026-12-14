package fixissue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/features"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
)

// maxNoteBytes caps what a maintainer wrote after "/oak fix" on its way
// into a prompt.
const maxNoteBytes = 4 << 10

// Triggers implements features.Feature.
func (f *Feature) Triggers(ctx context.Context, fg forge.Forge, repo forge.Repository, ev forge.Event, mode features.Mode, options json.RawMessage) ([]features.Trigger, error) {
	switch ev.Kind {
	case forge.EventIssueAssigned:
		ok, err := features.IssueEligible(ctx, fg, ev)
		if err != nil || !ok {
			return nil, err
		}
		r, found, err := f.get(ctx, repo.ID, ev.Issue.Number)
		if err != nil {
			return nil, err
		}
		// Past planning the assignment has nothing to add: the plan waits
		// for its approval or is being built.
		if found && (r.state == stateAwaiting || r.building()) {
			return nil, nil
		}
		// The event does not say who assigned, so the job stays under the
		// caps for automatic jobs; Rerun because assigning again is the
		// natural way to ask once more after a failed plan.
		t := features.IssueTrigger(*ev.Issue, ev.TriggerID(), false)
		t.Phase, t.Rerun = features.PhasePlan, true
		return []features.Trigger{t}, nil
	case forge.EventIssueClosed:
		// A closed issue needs no plan. A run that is being built ends with
		// its pull request instead, which usually is what closed the issue.
		if ev.Subject.Pull {
			return nil, nil
		}
		r, found, err := f.get(ctx, repo.ID, ev.Subject.Number)
		if err != nil || !found {
			return nil, err
		}
		_, err = f.update(ctx, r, []string{statePlanning, stateAwaiting}, set{"state", stateStopped})
		return nil, err
	case forge.EventCommentCreated:
		return f.onCommand(ctx, fg, repo, ev, mode, features.ParseOptions[Options](options))
	default:
		return nil, nil
	}
}

var _ features.QueuedObserver = (*Feature)(nil)

// TriggerQueued implements features.QueuedObserver. The plan takes a few
// minutes and an assignment has no comment to react to, so the thumbs-up
// goes on the issue. It has to wait for the queued job: an assignment over
// a flood cap starts nothing. Commands already react in onCommand.
func (*Feature) TriggerQueued(ctx context.Context, fg forge.Forge, repo forge.Repository, ev forge.Event, _ features.Trigger) {
	if ev.Kind != forge.EventIssueAssigned || !fg.Capabilities().Reactions {
		return
	}
	_ = fg.AddReaction(ctx, repo.Repo, forge.ReactionTarget{Subject: ev.Subject}, forge.ReactionThumbsUp)
}

func (f *Feature) onCommand(ctx context.Context, fg forge.Forge, repo forge.Repository, ev forge.Event, mode features.Mode, o Options) ([]features.Trigger, error) {
	c := ev.Comment
	if c == nil {
		return nil, nil
	}
	cmd, ok := forge.ParseCommandFor(c.Body, f.Trigger, fg.Handle())
	if !ok || (cmd.Name != CommandFix && cmd.Name != CommandApprove && cmd.Name != CommandStop) {
		return nil, nil
	}
	var r run
	var found bool
	var err error
	if ev.Subject.Pull {
		// Commands on a pull request only mean something on the bot's own;
		// on any other they are not for this feature, so not even a
		// reaction.
		if r, found, err = f.byPull(ctx, repo.ID, ev.Subject.Number); err != nil || !found {
			return nil, err
		}
	} else if r, found, err = f.get(ctx, repo.ID, ev.Subject.Number); err != nil {
		return nil, err
	}
	who, err := newApprovers(ctx, fg, repo.Repo, o)
	if err != nil {
		return nil, err
	}
	if ok, err := who.ok(ctx, c.Author.Login); err != nil || !ok {
		return nil, err
	}
	react := func(re forge.Reaction) {
		if fg.Capabilities().Reactions {
			// Only a courtesy; what the command did holds without it.
			_ = fg.AddReaction(ctx, repo.Repo, forge.ReactionTarget{Subject: ev.Subject, CommentID: c.ID}, re)
		}
	}
	login := c.Author.Login
	build := canBuild(mode, fg.Capabilities())

	switch {
	case cmd.Name == CommandStop:
		if !found || r.ended() {
			react(forge.ReactionConfused)
			return nil, nil
		}
		if err := f.stop(ctx, fg, repo, r, login); err != nil {
			return nil, err
		}
		react(forge.ReactionThumbsUp)
		return nil, nil

	case cmd.Name == CommandApprove:
		// A run that is already implementing takes the command again: its
		// job may have failed, and the same key reruns exactly that job
		// and does nothing while it is alive.
		if ev.Subject.Pull || !found || !build || (r.state != stateAwaiting && r.state != stateImplement) {
			react(forge.ReactionConfused)
			return nil, nil
		}
		is, err := fg.GetIssue(ctx, repo.Repo, r.issue)
		if err != nil {
			return nil, err
		}
		if _, planned := r.planned(); !planned || is.State != forge.StateOpen {
			react(forge.ReactionConfused)
			return nil, nil
		}
		if r.state == stateAwaiting {
			if err := f.approve(ctx, r, login); err != nil {
				return nil, err
			}
		}
		react(forge.ReactionEyes)
		return []features.Trigger{implementTrigger(is, r, login, true)}, nil

	case ev.Subject.Pull:
		note := commandNote(c.Body, cmd)
		if !build || r.state != statePROpen || note == "" {
			react(forge.ReactionConfused)
			return nil, nil
		}
		if r.feedbackRounds >= o.maxFeedbackRounds() {
			react(forge.ReactionConfused)
			return nil, f.handOver(ctx, fg, repo, r)
		}
		pull, err := fg.GetPull(ctx, repo.Repo, r.prNumber)
		if err != nil {
			return nil, err
		}
		if pull.State != forge.StateOpen {
			react(forge.ReactionConfused)
			return nil, nil
		}
		react(forge.ReactionEyes)
		return []features.Trigger{feedbackTrigger(pull, ev.TriggerID(), login)}, nil

	default:
		is, err := fg.GetIssue(ctx, repo.Repo, ev.Subject.Number)
		if err != nil {
			return nil, err
		}
		if is.State != forge.StateOpen || (found && r.building()) {
			react(forge.ReactionConfused)
			return nil, nil
		}
		react(forge.ReactionEyes)
		t := features.IssueTrigger(is, ev.TriggerID(), true)
		t.Phase, t.Author = features.PhasePlan, login
		return []features.Trigger{t}, nil
	}
}

// commandNote is what the author wrote after the command name, through to
// the end of the comment: a change request often needs more than a line.
func commandNote(body string, cmd forge.Command) string {
	args := strings.TrimSpace(cmd.Args)
	if args == "" {
		return ""
	}
	note := args
	if i := strings.Index(body, args); i >= 0 {
		note = strings.TrimSpace(body[i:])
	}
	return forge.ClipText(note, maxNoteBytes)
}

// eventNote is the note of the "/oak fix" comment that started a job, ""
// for any other event.
func (f *Feature) eventNote(fg forge.Forge, ev forge.Event) (note, author string) {
	c := ev.Comment
	if ev.Kind != forge.EventCommentCreated || c == nil {
		return "", ""
	}
	cmd, ok := forge.ParseCommandFor(c.Body, f.Trigger, fg.Handle())
	if !ok || cmd.Name != CommandFix {
		return "", ""
	}
	return commandNote(c.Body, cmd), c.Author.Login
}

// implementTrigger is the job that builds revision r.planRevision of the
// plan. The key holds the revision, so one plan is built once however the
// approval arrived, and a revised plan gets a job of its own.
func implementTrigger(is forge.Issue, r run, by string, manual bool) features.Trigger {
	t := features.IssueTrigger(is, "implement:"+strconv.Itoa(r.planRevision), manual)
	t.Phase, t.Author = features.PhaseImplement, by
	return t
}

// feedbackTrigger is a job that answers feedback on the bot's pull request
// at its current head.
func feedbackTrigger(pull forge.PullRequest, key, by string) features.Trigger {
	return features.Trigger{Subject: forge.PullSubject(pull.Number), HeadSHA: pull.HeadSHA, Key: key, Title: pull.Title,
		URL: pull.URL, Manual: true, Phase: features.PhaseFeedback, Author: by}
}

// approve records who approved the plan and moves the run on at once, not
// when the job starts: the watcher would otherwise return the same manual
// trigger after every poll, and a manual trigger reruns a failed job.
func (f *Feature) approve(ctx context.Context, r run, by string) error {
	_, err := f.update(ctx, r, []string{stateAwaiting}, set{"state", stateImplement}, set{"approved_by", by})
	return err
}

// writeStatus rewrites the plan comment of r with status as its last line
// and remembers the line.
func (f *Feature) writeStatus(ctx context.Context, fg forge.Forge, repo forge.Repository, r run, status string) (forge.Comment, error) {
	body := features.CapComment(runComment(r, status), fg.Capabilities())
	c, err := fg.UpsertComment(ctx, repo.Repo, forge.IssueSubject(r.issue), Marker, body)
	if err != nil {
		return forge.Comment{}, err
	}
	_, err = f.update(ctx, r, nil, set{"status", status}, set{"plan_comment_id", c.ID})
	return c, err
}

// stop ends a run on a person's word. The state goes first, so a job that
// is still running publishes nothing; the pull request, if there is one,
// stays open for people.
func (f *Feature) stop(ctx context.Context, fg forge.Forge, repo forge.Repository, r run, by string) error {
	if _, err := f.update(ctx, r, nil, set{"state", stateStopped}); err != nil {
		return err
	}
	if _, err := f.writeStatus(ctx, fg, repo, r, f.statusStopped(by, r.prNumber)); err != nil {
		return err
	}
	return unassign(ctx, fg, repo.Repo, r.issue)
}

// unassign takes the bot off the issue's assignees: its own account and
// the handle that stands in for it. SetAssignees replaces the list, so
// everyone else is passed back.
func unassign(ctx context.Context, fg forge.Forge, repo forge.Repo, issue int) error {
	is, err := fg.GetIssue(ctx, repo, issue)
	if errors.Is(err, forge.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	self, err := fg.Self(ctx)
	if err != nil {
		return err
	}
	keep := make([]string, 0, len(is.Assignees))
	for _, a := range is.Assignees {
		if strings.EqualFold(a, self.Login) || (fg.Handle() != "" && strings.EqualFold(a, fg.Handle())) {
			continue
		}
		keep = append(keep, a)
	}
	if len(keep) == len(is.Assignees) {
		return nil
	}
	return fg.SetAssignees(ctx, repo, forge.IssueSubject(issue), keep)
}

// handOver ends the bot's part in a pull request that used up its feedback
// rounds: one comment there, a status on the plan, and no further jobs.
// Both comments are upserts, so a second call changes nothing.
func (f *Feature) handOver(ctx context.Context, fg forge.Forge, repo forge.Repository, r run) error {
	body := fmt.Sprintf("OakAssistant stops here after %d rounds of feedback. The pull request is yours: push to %s or merge it as it is.\n",
		r.feedbackRounds, features.Code(r.branch))
	if _, err := fg.UpsertComment(ctx, repo.Repo, forge.PullSubject(r.prNumber), Marker, features.CapComment(body, fg.Capabilities())); err != nil {
		return err
	}
	status := fmt.Sprintf("Opened #%d. Handed over to people after %d rounds of feedback.", r.prNumber, r.feedbackRounds)
	if _, err := f.writeStatus(ctx, fg, repo, r, status); err != nil {
		return err
	}
	_, err := f.update(ctx, r, []string{statePROpen}, set{"state", stateHandedOver})
	return err
}
