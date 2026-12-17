package triage

import (
	"context"
	"errors"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/safetext"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
	"github.com/robertjndw/oakestra-oakassistant/internal/triageplan"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// PostStep is the id of the step type triage.post in the catalog.
const PostStep = "triage.post"

// DraftType is the catalog type of the triage's draft output, which only
// triage.post takes.
const DraftType = "triage_draft"

// Values of triage.post's when input.
const (
	WhenAlways = "always"
	WhenNeeded = "when_needed"
)

// Post is the action step type triage.post: the one triage comment of an
// issue (marker oakassistant:issue_triage), posted the first time and edited
// in place after that.
type Post struct{}

// NewPost returns the triage.post step type.
func NewPost() *Post { return &Post{} }

var _ steps.ActionStep = (*Post)(nil)

// postClaim is what Run saves before it writes. The upsert is repeatable
// (the marker finds the same comment), so the claim is the write guard:
// ErrStopped from Save means the run was cancelled or replaced and nothing
// may be posted.
type postClaim struct {
	Marker string `json:"marker"`
}

// Run implements steps.ActionStep. The comment is worded from the draft and
// the issue as it is now, read just before the write, so it only says a
// label, the assignee, the issue type or the needs_info_label is set when the
// issue shows it: whichever writing steps came before, whatever the forge
// refused and whatever a person changed in between.
func (*Post) Run(ctx context.Context, env steps.Env, claim *steps.Claim) (steps.Result, error) {
	if env.Item.Subject.Pull {
		return steps.Result{}, steps.Skip("A triage comment goes on an issue, and this run is about a pull request.")
	}
	d, err := triageplan.DecodeDraft(env.Inputs["draft"])
	if err != nil {
		return steps.Result{}, steps.Fail("The triage to post could not be read.", err)
	}
	fg, repo, n := env.Forge, env.Repository.Repo, env.Item.Subject.Number
	is, err := fg.GetIssue(ctx, repo, n)
	if errors.Is(err, forge.ErrNotFound) {
		return steps.Result{}, steps.Skip("The issue could not be found any more, so no triage comment was posted.")
	}
	if err != nil {
		return steps.Result{}, err
	}
	if when, _ := env.Inputs["when"].(string); when == WhenNeeded {
		if why := d.Unneeded(is); why != "" {
			return steps.Result{}, steps.Skip("%s", why)
		}
	}
	body := safetext.CapComment(triageplan.Render(d, is), fg.Capabilities())
	pv := steps.Preview{Kind: "comment", Body: body}
	if env.Run.DryRun {
		pv.Notes = []string{"Dry run: the comment is only shown, nothing was posted. The steps before it wrote nothing either, " +
			"so it shows the issue as it is now."}
		return steps.Result{Preview: &pv, Note: "Dry run: rendered the triage comment, nothing was posted."}, nil
	}
	var earlier postClaim
	tried, err := claim.Load(&earlier)
	if err != nil {
		return steps.Result{}, err
	}
	if !tried {
		if err := claim.Save(ctx, postClaim{Marker: triageplan.Marker}); err != nil {
			return steps.Result{}, err
		}
	}
	c, err := fg.UpsertComment(ctx, repo, forge.IssueSubject(n), triageplan.Marker, body)
	if err != nil {
		return steps.Result{}, err
	}
	pv.Posted, pv.URL = true, c.URL
	return steps.Result{
		Outputs: map[string]any{
			"comment": map[string]any{"id": c.ID, "url": c.URL, "body": c.Body, "author": c.Author.Login},
			"url":     c.URL,
		},
		Preview: &pv,
		Note:    "Posted the triage comment.",
	}, nil
}

// PostBlock is the catalog entry and implementation of the step type triage.post.
func PostBlock() steps.Block {
	return steps.Block{Impl: NewPost(), Type: workflow.StepType{ID: PostStep, Kind: workflow.KindAction,
		Title: "Post triage comment", Category: workflow.CategoryIssues, Icon: "message-square", Needs: workflow.NeedsItem, Writes: true,
		Description: "Posts or updates the issue's triage comment. It says a label, the assignee or the issue type is set only when the issue shows it, so put it after the steps that set them.",
		Inputs: []workflow.Input{
			{Name: "draft", Type: DraftType, Required: true, Description: "The triage step's draft."},
			{Name: "when", Type: workflow.TypeString, Literal: true, Default: WhenAlways, Enum: []string{WhenAlways, WhenNeeded},
				Description: "always posts the comment; when_needed only when it says something the issue does not show (possible duplicates, missing information, labels not on the issue) or the issue shows nothing of the triage."},
		},
		Outputs: []workflow.Output{
			{Name: "comment", Type: "comment", Description: "The comment."},
			{Name: "url", Type: workflow.TypeString, Description: "Link to it."},
		}}}
}
