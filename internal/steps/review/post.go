package review

import (
	"context"
	"errors"
	"slices"

	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/reviewfmt"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
)

// Post is the action step type review.post.
type Post struct{}

// NewPost returns the review.post step type.
func NewPost() *Post { return &Post{} }

var (
	_ steps.ActionStep      = (*Post)(nil)
	_ steps.TriggerObserver = (*Post)(nil)
)

// postClaim is what Run saves before it writes: the head commit it is about
// to review. The code host recognises its own earlier review by the bot's login
// and the head (forge.PostedReview.AlreadyPosted), which cannot tell a
// review this step wrote before a crash from one an earlier run wrote; the
// claim can, so a retried step reports what it did.
type postClaim struct {
	HeadSHA string `json:"head_sha"`
}

// Run implements steps.ActionStep. One review per head commit, never an
// approval: request_changes only when the input allows it and the forge
// supports it, otherwise the verdict is posted as a comment and says so.
func (*Post) Run(ctx context.Context, env steps.Env, claim *steps.Claim) (steps.Result, error) {
	if !env.Item.Subject.Pull {
		return steps.Result{}, steps.Fail("A review can only be posted on a pull request.", nil)
	}
	v, err := decodeValue(env.Inputs["review"])
	if err != nil {
		return steps.Result{}, steps.Fail("The review to post could not be read.", err)
	}
	if err := checkVerdict(v.Verdict); err != nil {
		return steps.Result{}, steps.Fail("The review has a verdict that is neither comment nor request_changes.", err)
	}
	if v.HeadSHA == "" {
		return steps.Result{}, steps.Fail("The review does not say which commit it is about.", errors.New("the review has no head commit"))
	}
	maxInline := steps.IntInput(env.Inputs, "max_inline_comments", reviewfmt.DefaultMaxInlineComments)
	plan, err := reviewfmt.Build(ctx, env.Forge, env.Repository.Repo, env.Item.Subject.Number, reviewfmt.Input{
		Result:  kitResult(v),
		HeadSHA: v.HeadSHA,
		Layout: reviewfmt.Layout{
			InlineMinSeverity: steps.StringInput(env.Inputs, "inline_min_severity"),
			MaxInlineComments: &maxInline,
			CommentTemplate:   steps.StringInput(env.Inputs, "comment_template"),
			SummaryTemplate:   steps.StringInput(env.Inputs, "summary_template"),
		},
		RequestChanges: steps.BoolInput(env.Inputs, "request_changes", false),
	})
	if err != nil {
		return steps.Result{}, err
	}
	if env.Run.DryRun {
		return result(plan.Dry(), "Dry run: rendered the preview, nothing was posted."), nil
	}

	var earlier postClaim
	tried, err := claim.Load(&earlier)
	if err != nil {
		return steps.Result{}, err
	}
	tried = tried && earlier.HeadSHA == v.HeadSHA
	if !tried {
		// Before the write, so a crash after it is told apart from a review
		// somebody else's run left. ErrStopped (a newer head replaced the
		// run, or a person cancelled it) means nothing may be posted.
		if err := claim.Save(ctx, postClaim{HeadSHA: v.HeadSHA}); err != nil {
			return steps.Result{}, err
		}
	}
	posted, err := env.Forge.PostReview(ctx, env.Repository.Repo, env.Item.Subject.Number, plan.Review)
	if err != nil {
		return steps.Result{}, err
	}
	pv := plan.After(posted)
	note := "Posted the review."
	switch {
	case posted.AlreadyPosted && tried:
		// The review is this step's own, written before the step was tried
		// again.
		pv.AlreadyPosted, pv.Posted = false, true
		pv.Notes = append(pv.Notes, "The review had been posted already before the step was tried again.")
	case posted.AlreadyPosted:
		note = "The code host already had a review of this head commit; nothing new was posted."
	}
	// The review is out either way, so a failure to take the handle's
	// request off is only a note.
	if reviewfmt.ClearHandleRequest(ctx, env.Forge, env.Repository.Repo, env.Item.Subject.Number, nil) {
		pv.Notes = append(pv.Notes, reviewfmt.HandleNote(env.Forge.Handle()))
	}
	return result(pv, note), nil
}

func result(p reviewfmt.Preview, note string) steps.Result {
	out := map[string]any{"posted": p.Posted}
	if p.URL != "" {
		out["url"] = p.URL
	}
	return steps.Result{Outputs: out, Note: note, Preview: &steps.Preview{
		Kind: "review", Verdict: p.Verdict, Body: p.Body, Comments: previewComments(p.Comments), Notes: p.Notes,
		Posted: p.Posted, AlreadyPosted: p.AlreadyPosted, URL: p.URL}}
}

func previewComments(cs []forge.ReviewComment) []steps.PreviewComment {
	if len(cs) == 0 {
		return nil
	}
	out := make([]steps.PreviewComment, 0, len(cs))
	for _, c := range cs {
		out = append(out, steps.PreviewComment{Path: c.Path, StartLine: c.StartLine, Line: c.Line, Body: c.Body})
	}
	return out
}

// TriggerSettled implements steps.TriggerObserver. A review request for a
// head whose run is over gets no second review (one per head commit), and
// the post step, which takes the handle's request off, will not run again;
// without this the forge would show the request as open for good. While the
// run is still on its way, Run does it.
func (*Post) TriggerSettled(ctx context.Context, t steps.Trigger) {
	if t.Verdict != steps.VerdictExists || t.Event.Kind != forge.EventPullReviewRequested {
		return
	}
	if !slices.Contains([]string{"done", "failed", "cancelled"}, t.RunState) {
		return
	}
	reviewfmt.ClearHandleRequest(ctx, t.Forge, t.Repository.Repo, t.Event.Subject.Number, t.Event.Pull)
}

var _ steps.InputChecker = (*Post)(nil)

// CheckInputs implements steps.InputChecker: the layouts may only use the
// placeholders of the review, keep {{suggestion}} and {{findings}} on lines of
// their own and carry no marker.
func (*Post) CheckInputs(with map[string]any) []steps.InputProblem {
	var out []steps.InputProblem
	for _, c := range []struct {
		name    string
		allowed []string
		max     int
	}{
		{"comment_template", reviewfmt.CommentPlaceholders, reviewfmt.MaxCommentTemplate},
		{"summary_template", reviewfmt.SummaryPlaceholders, reviewfmt.MaxSummaryTemplate},
	} {
		s, ok := with[c.name].(string)
		if !ok {
			continue
		}
		if err := reviewfmt.ValidateTemplate(c.name, s, c.allowed, c.max); err != nil {
			out = append(out, steps.InputProblem{Input: c.name, Message: err.Error() + "."})
		}
	}
	return out
}

// PostBlock is the catalog entry and implementation of the step type review.post.
func PostBlock() steps.Block {
	return steps.Block{Impl: NewPost(), Type: workflow.StepType{ID: PostStep, Kind: workflow.KindAction,
		Title: "Post review", Category: workflow.CategoryReview, Icon: "message-square-text", Needs: workflow.NeedsItem, Writes: true,
		Description: "Posts a review on the run's pull request: one per head commit, never an approval.",
		Inputs: []workflow.Input{
			{Name: "review", Type: "review", Required: true, Description: "The review step's result."},
			{Name: "request_changes", Type: workflow.TypeBoolean, Default: false,
				Description: "Lets the review request changes when the model says so; off, it always comments."},
			{Name: "inline_min_severity", Type: workflow.TypeString, Default: "minor", Enum: []string{"critical", "major", "minor", "nit"},
				Description: "The least severe finding still placed on a line; less severe ones go to a collapsed section."},
			{Name: "max_inline_comments", Type: workflow.TypeInteger, Default: int64(15), Min: workflow.Bound(0), Max: workflow.Bound(25),
				Description: "The most findings placed on lines, the most severe kept."},
			{Name: "comment_template", Type: workflow.TypeString, Verbatim: true, Default: "", MaxLength: 2000,
				Description: "Layout of one finding with the review's own {{name}} placeholders; empty for the built-in one."},
			{Name: "summary_template", Type: workflow.TypeString, Verbatim: true, Default: "", MaxLength: 4000,
				Description: "Layout of the review body with the review's own {{name}} placeholders; empty for the built-in one."},
		},
		Outputs: []workflow.Output{
			{Name: "url", Type: workflow.TypeString, Description: "Link to the review."},
			{Name: "posted", Type: workflow.TypeBoolean, Description: "False when the head had a review already."},
		}}}
}
