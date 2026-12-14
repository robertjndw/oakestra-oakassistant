package fixissue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/featurekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/features"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
)

// Kinds of a feedback item beside the forge's own: a "/oak fix <change>"
// comment in the pull request's conversation.
const kindComment = "comment"

// maxFeedbackItems bounds the feedback one job answers; the rest waits
// for the next job.
const maxFeedbackItems = featurekit.MaxFixReplies

// item is one piece of feedback waiting for an answer.
type item struct {
	// id is the kind and the forge's id ("inline:123"): ids are only
	// unique within a kind.
	id   string
	kind string
	fb   forge.Feedback
}

func itemID(kind string, id int64) string { return kind + ":" + strconv.FormatInt(id, 10) }

// Watch implements features.Watcher. It looks at the runs of repo that
// wait for something no event reports: a thumbs-up on a plan, feedback on
// a pull request, the pull request being merged or closed. Without such a
// run it costs one query. In suggest mode nothing is watched, because
// nothing may follow a plan there.
//
// One run's forge trouble must not cost the others their turn, and a
// trigger of a run that already moved on must not be dropped, so an error
// is only returned when no trigger came of the call; the next poll looks
// again either way.
func (f *Feature) Watch(ctx context.Context, fg forge.Forge, repo forge.Repository, mode features.Mode, options json.RawMessage) ([]features.Trigger, error) {
	if !canBuild(mode, fg.Capabilities()) {
		return nil, nil
	}
	runs, err := f.waiting(ctx, repo.ID)
	if err != nil || len(runs) == 0 {
		return nil, err
	}
	o := features.ParseOptions[Options](options)
	who, err := newApprovers(ctx, fg, repo.Repo, o)
	if err != nil {
		return nil, err
	}
	var out []features.Trigger
	var errs []error
	for _, r := range runs {
		var t *features.Trigger
		var err error
		if r.state == stateAwaiting {
			t, err = f.watchPlan(ctx, fg, repo, r, o, who)
		} else {
			t, err = f.watchPull(ctx, fg, repo, r, o, who)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("issue #%d: %w", r.issue, err))
			continue
		}
		if t != nil {
			out = append(out, *t)
		}
	}
	if len(out) > 0 {
		return out, nil
	}
	return nil, errors.Join(errs...)
}

// watchPlan looks for the approval of a posted plan.
func (f *Feature) watchPlan(ctx context.Context, fg forge.Forge, repo forge.Repository, r run, o Options, who *approvers) (*features.Trigger, error) {
	if _, ok := r.planned(); !ok {
		return nil, nil
	}
	if posted := store.FromMillis(r.planPostedAt); f.now().Sub(posted) > o.planExpiry() {
		if _, err := f.update(ctx, r, []string{stateAwaiting}, set{"state", stateStopped}); err != nil {
			return nil, err
		}
		_, err := f.writeStatus(ctx, fg, repo, r, fmt.Sprintf("Expired: nobody approved this plan in %d days. %s starts over.",
			int(o.planExpiry().Hours()/24), f.command(CommandFix)))
		return nil, err
	}
	by := ""
	if o.requireApproval() {
		if !fg.Capabilities().ReactionUsers || r.planCommentID == 0 {
			return nil, nil
		}
		rs, err := fg.ListCommentReactions(ctx, repo.Repo, r.planCommentID)
		if errors.Is(err, forge.ErrNotFound) {
			// Someone deleted the plan; there is nothing left to approve,
			// and posting it again would undo what they did.
			_, err = f.update(ctx, r, []string{stateAwaiting}, set{"state", stateStopped})
			return nil, err
		}
		if err != nil {
			return nil, err
		}
		for _, re := range rs {
			// A thumbs-up from before the current text was written approved
			// an earlier revision, not this one.
			if re.Reaction != forge.ReactionThumbsUp || re.At.IsZero() || store.Millis(re.At) < r.planPostedAt {
				continue
			}
			ok, err := who.ok(ctx, re.Login)
			if err != nil {
				return nil, err
			}
			if ok {
				by = re.Login
				break
			}
		}
		if by == "" {
			return nil, nil
		}
	}
	is, err := fg.GetIssue(ctx, repo.Repo, r.issue)
	if err != nil {
		return nil, err
	}
	if is.State != forge.StateOpen {
		_, err = f.update(ctx, r, []string{stateAwaiting}, set{"state", stateStopped})
		return nil, err
	}
	if by == "" {
		// Nobody asked, so the job is an automatic one under the caps. It
		// never reruns, which makes returning it after every poll harmless
		// until Prepare moves the run on.
		t := implementTrigger(is, r, "", false)
		return &t, nil
	}
	if err := f.approve(ctx, r, by); err != nil {
		return nil, err
	}
	t := implementTrigger(is, r, by, true)
	return &t, nil
}

// watchPull looks at the run's pull request: gone, merged or closed ends
// the run; feedback from approvers that has no answer yet starts a job.
func (f *Feature) watchPull(ctx context.Context, fg forge.Forge, repo forge.Repository, r run, o Options, who *approvers) (*features.Trigger, error) {
	pull, err := fg.GetPull(ctx, repo.Repo, r.prNumber)
	gone := errors.Is(err, forge.ErrNotFound)
	if err != nil && !gone {
		return nil, err
	}
	if gone || pull.State != forge.StateOpen {
		status := fmt.Sprintf("#%d was closed without merging. %s starts over.", r.prNumber, f.command(CommandFix))
		if pull.Merged {
			status = fmt.Sprintf("Merged in #%d.", r.prNumber)
		}
		if _, err := f.update(ctx, r, []string{statePROpen, stateHandedOver}, set{"state", stateDone}); err != nil {
			return nil, err
		}
		_, err := f.writeStatus(ctx, fg, repo, r, status)
		return nil, err
	}
	if r.state != statePROpen {
		return nil, nil
	}
	items, err := f.pending(ctx, fg, repo, r, who, forge.Event{})
	if err != nil || len(items) == 0 {
		return nil, err
	}
	if r.feedbackRounds >= o.maxFeedbackRounds() {
		return nil, f.handOver(ctx, fg, repo, r)
	}
	// The newest item is part of the key: new feedback or a new head makes
	// a new job, and the same feedback on the same head never a second one.
	var newest int64
	by := ""
	for _, it := range items {
		if it.fb.ID >= newest {
			newest, by = it.fb.ID, it.fb.Author
		}
	}
	key := "feedback:" + pull.HeadSHA + ":" + strconv.FormatInt(newest, 10)
	if key == r.feedbackKey {
		// Asked for already. The trigger is manual (an approver wrote the
		// feedback), and returning a manual trigger again would rerun its
		// job every poll once it failed.
		return nil, nil
	}
	if _, err := f.update(ctx, r, []string{statePROpen}, set{"feedback_key", key}); err != nil {
		return nil, err
	}
	t := feedbackTrigger(pull, key, by)
	return &t, nil
}

// pending lists the feedback on r's pull request that waits for an
// answer, oldest first: review texts and inline comments by approvers that
// are not answered yet, and the "/oak fix <change>" comment of ev when
// that is what started the job. The bot's own replies never count, and an
// approving review is not a request.
func (f *Feature) pending(ctx context.Context, fg forge.Forge, repo forge.Repository, r run, who *approvers, ev forge.Event) ([]item, error) {
	var out []item
	if fg.Capabilities().ReviewReplies {
		fbs, err := fg.ListPullFeedback(ctx, repo.Repo, r.prNumber)
		if err != nil {
			return nil, err
		}
		for _, fb := range fbs {
			id := itemID(string(fb.Kind), fb.ID)
			if who.isSelf(fb.Author) || r.wasAnswered(id) || strings.TrimSpace(fb.Body) == "" ||
				(fb.Kind == forge.FeedbackReview && fb.State == forge.ReviewApproved) {
				continue
			}
			ok, err := who.ok(ctx, fb.Author)
			if err != nil {
				return nil, err
			}
			if ok {
				out = append(out, item{id: id, kind: string(fb.Kind), fb: fb})
			}
		}
	}
	if c := ev.Comment; c != nil && ev.Subject == forge.PullSubject(r.prNumber) {
		if note, _ := f.eventNote(fg, ev); note != "" && !r.wasAnswered(itemID(kindComment, c.ID)) {
			// Answered like a review text: a conversation comment has no
			// thread to reply in.
			out = append(out, item{id: itemID(kindComment, c.ID), kind: kindComment,
				fb: forge.Feedback{ID: c.ID, Kind: forge.FeedbackReview, Author: c.Author.Login, Body: note, CreatedAt: c.CreatedAt}})
		}
	}
	if len(out) > maxFeedbackItems {
		out = out[:maxFeedbackItems]
	}
	return out, nil
}
