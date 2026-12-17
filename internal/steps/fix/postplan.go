package fix

import (
	"context"
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/fixplan"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/safetext"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// PostPlan is the action step type fix.post_plan: it upserts the plan
// comment, the one comment the assistant keeps on the issue, and has the
// watcher look for a thumbs-up on its current text.
type PostPlan struct{ Trigger string }

var _ steps.ActionStep = (*PostPlan)(nil)

// Values of fix.post_plan's next input.
const (
	NextStop  = "stop"
	NextAsk   = "ask"
	NextBuild = "build"
)

type postClaim struct {
	Posting bool `json:"posting"`
}

// Run implements steps.ActionStep. The upsert is repeatable (the marker
// finds the same comment), so the claim is the write guard only.
func (s *PostPlan) Run(ctx context.Context, env steps.Env, claim *steps.Claim) (steps.Result, error) {
	if env.Item.Subject.Pull {
		return steps.Result{}, steps.Skip(skipNotIssue)
	}
	p := planOf(env.Inputs["plan"])
	if p == nil {
		return steps.Result{}, steps.Fail("The plan to post could not be read.", nil)
	}
	caps := env.Forge.Capabilities()
	next := fixplan.NextSuggest
	switch strIn(env.Inputs, "next") {
	case NextAsk:
		next = fixplan.NextApprove
	case NextBuild:
		next = fixplan.NextBuild
	}
	// Where the forge cannot take a commit, nothing may follow the plan,
	// and the plan says so instead of asking for an approval.
	if next != fixplan.NextSuggest && !caps.Commits {
		next = fixplan.NextSuggest
	}
	body := fixplan.NoPlanComment(s.Trigger, p.CannotPlan)
	if strings.TrimSpace(p.CannotPlan) == "" {
		body = fixplan.PlanComment(*p, fixplan.Footer(s.Trigger, next, caps))
	}
	body = safetext.CapComment(body, caps)
	pv := steps.Preview{Kind: "plan", Body: body}
	if env.Run.DryRun {
		return steps.Result{Preview: &pv, Note: "Dry run: rendered the plan comment, nothing was posted."}, nil
	}
	if err := claim.Save(ctx, postClaim{Posting: true}); err != nil {
		return steps.Result{}, err
	}
	c, err := env.Forge.UpsertComment(ctx, env.Repository.Repo, forge.IssueSubject(env.Item.Subject.Number), fixplan.Marker, body)
	if err != nil {
		return steps.Result{}, err
	}
	pv.Posted, pv.URL = true, c.URL
	// The forge's time of the edit, not this server's: reactions carry the
	// forge's clock, and one from before this text approves nothing.
	since := c.UpdatedAt
	if since.IsZero() {
		since = c.CreatedAt
	}
	if since.IsZero() && env.Now != nil {
		since = env.Now()
	}
	return steps.Result{
		Outputs: map[string]any{"comment": map[string]any{"id": c.ID, "url": c.URL, "body": c.Body, "author": c.Author.Login}, "url": c.URL},
		Preview: &pv,
		Watch:   &steps.Watch{CommentID: c.ID, Since: since},
		Note:    "Posted the plan.",
	}, nil
}

// PostPlanBlock is the catalog entry and implementation of the step type fix.post_plan. trigger starts comment commands in what it writes (forge.DefaultTrigger when empty).
func PostPlanBlock(trigger string) steps.Block {
	return steps.Block{Impl: &PostPlan{Trigger: trigger}, Type: workflow.StepType{ID: PostPlanStep, Kind: workflow.KindAction,
		Title: "Post plan", Category: workflow.CategoryFix, Icon: "clipboard-check", Needs: workflow.NeedsItem, Writes: true,
		Description: "Upserts the plan comment, the one comment the assistant keeps on the issue; for outcome cannot_plan it says why.",
		Inputs: []workflow.Input{
			{Name: "plan", Type: "fix_plan", Required: true, Description: "The plan step's plan."},
			{Name: "next", Type: workflow.TypeString, Literal: true, Default: NextStop, Enum: []string{NextStop, NextAsk, NextBuild},
				Description: "What the comment's last line says follows the plan: stop, it is only a suggestion; ask, how to approve it; build, that the assistant builds it now. It is only wording: the workflow's steps decide what happens."},
		},
		Outputs: []workflow.Output{
			{Name: "comment", Type: "comment", Description: "The plan comment."},
			{Name: "url", Type: workflow.TypeString, Description: "Link to it."},
		}}}
}
