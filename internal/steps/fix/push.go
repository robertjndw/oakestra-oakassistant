package fix

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"

	"github.com/robertjndw/oakestra-oakassistant/internal/featurekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/fixplan"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/safetext"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
)

// PushAndReply is the action step type fix.push_and_reply: it commits the
// feedback step's changes to the pull request's branch, only on top of the
// commit the job worked on, and answers each item once.
type PushAndReply struct{}

var _ steps.ActionStep = (*PushAndReply)(nil)

// pushClaim is what Run saves before each write. Commit is the commit
// this step made, Made the one it was about to move the branch to: the
// branch holds the step's commit only when its head is exactly that one.
// Answered are the items answered, and Replying the one whose answer was
// about to be written, with its text, so a retry after a crash finds that
// answer on the forge instead of writing it twice.
type pushClaim struct {
	Made     string   `json:"made,omitempty"`
	Commit   string   `json:"commit,omitempty"`
	Moved    bool     `json:"moved,omitempty"`
	Answered []string `json:"answered,omitempty"`
	Replying string   `json:"replying,omitempty"`
	Text     string   `json:"text,omitempty"`
}

// history is what the earlier rows of the step in this run did: the items
// they answered and the rounds they published.
func history(env steps.Env) (answered []string, rounds int) {
	for _, e := range env.Earlier {
		if e.State != "done" {
			continue
		}
		answered = addUnique(answered, stringList(e.Outputs["answered"])...)
		if e.Outcome == "pushed" || e.Outcome == "nothing" {
			rounds++
		}
	}
	return answered, rounds
}

// Run implements steps.ActionStep.
func (*PushAndReply) Run(ctx context.Context, env steps.Env, claim *steps.Claim) (steps.Result, error) {
	n, branch, err := ownPull(env)
	if err != nil {
		return steps.Result{}, err
	}
	if b := strIn(env.Inputs, "branch"); b != "" {
		branch = b
	}
	fg, repo := env.Forge, env.Repository.Repo
	replies, ok := roundTrip[[]featurekit.FixReply](env.Inputs["replies"])
	if !ok {
		return steps.Result{}, steps.Fail("The answers to post could not be read.", nil)
	}
	earlier, rounds := history(env)
	var cl pushClaim
	if _, err := claim.Load(&cl); err != nil {
		return steps.Result{}, err
	}
	pull, err := fg.GetPull(ctx, repo, n)
	if err != nil {
		return steps.Result{}, err
	}
	if pull.State != forge.StateOpen {
		return steps.Result{}, steps.Skip(skipPullGone)
	}
	if pull.IsFork || branch == "" || pull.HeadRef != branch {
		return steps.Result{}, steps.Skip(skipNoRun)
	}
	pv := steps.Preview{Kind: "feedback", Branch: branch, URL: pull.URL}
	moved := func() steps.Result {
		pv.Notes = append(pv.Notes, fixplan.ReasonConflict)
		pv.Body = "No feedback was answered.\n"
		return steps.Result{Outcome: "moved", Preview: &pv, Note: fixplan.ReasonConflict,
			Outputs: map[string]any{"answered": anyList(earlier), "rounds": int64(rounds)}}
	}
	if cl.Moved {
		return moved(), nil
	}

	whyNot := fixplan.WhyNotCommitted
	sha := cl.Commit
	if ref := env.Inputs["changes"]; ref != nil {
		ch, err := env.Changes(ctx, ref)
		if err != nil {
			return steps.Result{}, err
		}
		maxFiles, protected := limits(env)
		var files []forge.FileChange
		var shown []fixplan.File
		reason := ""
		switch {
		case ch == nil || ch.Set == nil:
			reason = "The changed files are no longer available."
		case ch.Repository == "" || ch.Repository != env.Repository.ID:
			// The job's row says which repository the files were made in;
			// they are committed to that one or not at all.
			reason = "The changed files were made in another repository than this pull request's, so they were not committed."
		default:
			files, shown, reason = fixplan.CheckChanges(ch.Set, "", maxFiles, protected)
		}
		for _, f := range shown {
			pv.Files = append(pv.Files, steps.PreviewFile{Path: f.Path, Deleted: f.Deleted})
		}
		switch {
		case reason != "":
			whyNot = fixplan.WhyNot(reason)
			pv.Notes = append(pv.Notes, reason)
		case env.Run.DryRun || sha != "":
		default:
			sha, err = commit(ctx, env, claim, &cl, branch, ch.Set.BaseSHA, files)
			if errors.Is(err, errMoved) {
				return moved(), nil
			}
			if err != nil {
				return steps.Result{}, err
			}
		}
	}
	pv.Commit = sha
	committed := sha != "" || (env.Run.DryRun && len(pv.Files) > 0)

	byID, err := feedbackByID(ctx, fg, repo, n)
	if err != nil {
		return steps.Result{}, err
	}
	var log strings.Builder
	done := map[string]bool{}
	for _, rp := range replies {
		kind, id, ok := parseItemID(rp.ID)
		if !ok || done[rp.ID] || slices.Contains(earlier, rp.ID) {
			continue
		}
		done[rp.ID] = true
		fb, known := byID[rp.ID]
		if kind == fixplan.KindComment {
			fb, known = forge.Feedback{ID: id, Kind: forge.FeedbackReview}, true
		}
		if !known {
			// Deleted since the round started: answered as far as anyone can.
			cl.Answered = addUnique(cl.Answered, rp.ID)
			continue
		}
		text, thumb := fixplan.Answer(rp, kind, committed, sha, whyNot, fg.Capabilities())
		switch {
		case thumb:
			fmt.Fprintf(&log, "- %s by %s: %s, thumbs-up\n", safetext.Code(rp.ID), safetext.Code(fb.Author), rp.Action)
		case text != "":
			fmt.Fprintf(&log, "- %s by %s: %s, reply: %s\n", safetext.Code(rp.ID), safetext.Code(fb.Author), rp.Action, safetext.OneLine(text))
		default:
			fmt.Fprintf(&log, "- %s by %s: %s, no answer\n", safetext.Code(rp.ID), safetext.Code(fb.Author), rp.Action)
		}
		if env.Run.DryRun || slices.Contains(cl.Answered, rp.ID) {
			continue
		}
		if thumb || text != "" {
			if err := answer(ctx, env, claim, &cl, n, rp.ID, fb, text, thumb); err != nil {
				return steps.Result{}, err
			}
			pv.Posted = true
		}
		cl.Answered = addUnique(cl.Answered, rp.ID)
		cl.Replying, cl.Text = "", ""
		if err := claim.Save(ctx, cl); err != nil {
			return steps.Result{}, err
		}
	}
	if sha != "" {
		pv.Posted = true
	}
	pv.Body = log.String()
	if pv.Body == "" {
		pv.Body = "No feedback was answered.\n"
	}
	outcome := "nothing"
	out := map[string]any{"answered": anyList(addUnique(slices.Clone(earlier), cl.Answered...)), "rounds": int64(rounds + 1)}
	if sha != "" {
		outcome, out["commit"] = "pushed", sha
	}
	if env.Run.DryRun {
		pv.Notes = append(pv.Notes, "Dry run: nothing was committed or answered.")
	}
	return steps.Result{Outcome: outcome, Outputs: out, Preview: &pv}, nil
}

var errMoved = errors.New("fix: the branch moved")

// commit makes the round's commit once. The parent is the commit the job
// worked on, which the engine checked against the commit it pinned, and
// CommitFiles only fast-forwards: someone who pushed while the job ran
// makes it a conflict (outcome moved), never an overwrite.
func commit(ctx context.Context, env steps.Env, claim *steps.Claim, cl *pushClaim, branch, base string, files []forge.FileChange) (string, error) {
	fg, repo := env.Forge, env.Repository.Repo
	if cl.Made != "" {
		// A try that was cut short: its commit landed only if the branch is
		// at it. Any other head is a push by someone else, which the commit
		// below runs into as a conflict.
		b, err := fg.GetBranch(ctx, repo, branch)
		if err != nil {
			return "", err
		}
		if b.SHA == cl.Made {
			cl.Commit = b.SHA
			return b.SHA, claim.Save(ctx, *cl)
		}
	}
	issue := 0
	if !env.Item.Subject.Pull {
		issue = env.Item.Subject.Number
	}
	sha, err := fg.CommitFiles(ctx, repo, forge.NewCommit{Branch: branch, ParentSHA: base, Message: fixplan.FeedbackCommitMessage(issue), Files: files,
		Created: func(ctx context.Context, sha string) error {
			cl.Made = sha
			return claim.Save(ctx, *cl)
		}})
	switch {
	case errors.Is(err, forge.ErrConflict):
		cl.Moved = true
		if err := claim.Save(ctx, *cl); err != nil {
			return "", err
		}
		return "", errMoved
	case errors.Is(err, forge.ErrForbidden):
		return "", steps.Fail(fixplan.ReasonForbidden, err)
	case errors.Is(err, forge.ErrInvalid):
		return "", steps.Fail(fixplan.ReasonRefused, err)
	case err != nil:
		return "", err
	}
	cl.Commit = sha
	return sha, claim.Save(ctx, *cl)
}

// answer writes one answer. The claim names it before the write; a retry
// that finds it named looks for it on the forge first. A thumbs-up is
// given again, which forges take as the same reaction.
func answer(ctx context.Context, env steps.Env, claim *steps.Claim, cl *pushClaim, pull int, id string, fb forge.Feedback, text string, thumb bool) error {
	fg, repo := env.Forge, env.Repository.Repo
	if !thumb && cl.Replying == id && cl.Text == text {
		found, err := replied(ctx, fg, repo, pull, fb, text)
		if err != nil || found {
			return err
		}
	}
	cl.Replying, cl.Text = id, text
	if err := claim.Save(ctx, *cl); err != nil {
		return err
	}
	var err error
	if thumb {
		err = fg.AddReaction(ctx, repo, forge.ReactionTarget{Subject: forge.PullSubject(pull), CommentID: fb.ID, Inline: true}, forge.ReactionThumbsUp)
	} else {
		err = fg.ReplyFeedback(ctx, repo, pull, fb, text)
	}
	// A comment deleted since is answered as far as anyone can.
	if err != nil && !errors.Is(err, forge.ErrNotFound) {
		return forgeErr(err)
	}
	return nil
}

// replied reports whether the assistant's answer text to fb is on the
// pull request already: in the inline thread, or as a conversation
// comment for a review or a command.
func replied(ctx context.Context, fg forge.Forge, repo forge.Repo, pull int, fb forge.Feedback, text string) (bool, error) {
	self, err := fg.Self(ctx)
	if err != nil {
		return false, err
	}
	if fb.Kind == forge.FeedbackInline {
		fbs, err := fg.ListPullFeedback(ctx, repo, pull)
		if err != nil {
			return false, err
		}
		root := fb.ID
		if fb.InReplyTo > 0 {
			root = fb.InReplyTo
		}
		return slices.ContainsFunc(fbs, func(x forge.Feedback) bool {
			return x.InReplyTo == root && strings.EqualFold(x.Author, self.Login) && strings.TrimSpace(x.Body) == strings.TrimSpace(text)
		}), nil
	}
	cs, err := fg.ListSubjectComments(ctx, repo, forge.PullSubject(pull))
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(cs, func(c forge.Comment) bool {
		return strings.EqualFold(c.Author.Login, self.Login) && strings.TrimSpace(c.Body) == strings.TrimSpace(text)
	}), nil
}

// feedbackByID is the pull request's review feedback by item id.
func feedbackByID(ctx context.Context, fg forge.Forge, repo forge.Repo, pull int) (map[string]forge.Feedback, error) {
	out := map[string]forge.Feedback{}
	if !fg.Capabilities().ReviewReplies {
		return out, nil
	}
	fbs, err := fg.ListPullFeedback(ctx, repo, pull)
	if err != nil {
		return nil, err
	}
	for _, fb := range fbs {
		out[fixplan.ItemID(string(fb.Kind), fb.ID)] = fb
	}
	return out, nil
}

func anyList(in []string) []any {
	out := make([]any, 0, len(in))
	for _, s := range in {
		out = append(out, s)
	}
	return out
}

// PushBlock is the catalog entry and implementation of the step type fix.push_and_reply.
func PushBlock() steps.Block {
	return steps.Block{Impl: &PushAndReply{}, Type: workflow.StepType{ID: PushStep, Kind: workflow.KindAction,
		Title: "Push and reply", Category: workflow.CategoryFix, Icon: "git-commit-horizontal", Needs: workflow.NeedsItem, Writes: true, Changes: true, Outcomes: []string{"pushed", "nothing", "moved"},
		Description: "Commits changes to the pull request's branch and answers each feedback item; a branch that moved meanwhile is left alone (outcome moved).",
		Inputs: []workflow.Input{
			{Name: "pull", Type: workflow.OnPull, Required: true, Description: "The pull request."},
			{Name: "branch", Type: workflow.TypeBranch, Required: true, Description: "The branch forge.open_pull claimed."},
			{Name: "changes", Type: "changes", Description: "The feedback step's changes."},
			{Name: "replies", Type: "fix_replies", Required: true, Description: "The feedback step's replies."},
			workflow.ProtectedPathsInput(),
			workflow.MaxChangedFilesInput(),
		},
		Outputs: []workflow.Output{
			{Name: "commit", Type: workflow.TypeString, Description: "The new commit, missing when nothing was committed."},
			{Name: "answered", Type: "list<string>", Description: "Every feedback item this step answered in the run so far."},
			{Name: "rounds", Type: workflow.TypeInteger, Description: "The rounds this step published in the run so far (outcome pushed or nothing)."},
		}}}
}
