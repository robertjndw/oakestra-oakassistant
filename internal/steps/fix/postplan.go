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
type PostPlan struct{}

var _ steps.ActionStep = (*PostPlan)(nil)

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
	next := fixplan.Next(steps.StringInput(env.Inputs, "next"))
	if next != fixplan.NextAskApproval && next != fixplan.NextBuild {
		next = fixplan.NextPlanOnly
	}
	// Where the forge cannot take a commit, nothing may follow the plan,
	// and the plan says so instead of asking for an approval.
	if next != fixplan.NextPlanOnly && !caps.Commits {
		next = fixplan.NextPlanOnly
	}
	body := fixplan.NoPlanComment(p.CannotPlan)
	if strings.TrimSpace(p.CannotPlan) == "" {
		body = fixplan.PlanComment(*p, fixplan.Footer(next, caps))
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

// PostPlanBlock is the catalog entry and implementation of the step type fix.post_plan.
func PostPlanBlock() steps.Block {
	return steps.Block{Impl: &PostPlan{}, Type: workflow.StepType{ID: PostPlanStep, Kind: workflow.KindAction,
		Title: "Post plan", Category: workflow.CategoryFix, Icon: "clipboard-check", Needs: workflow.NeedsItem, Writes: true,
		Description: "Posts the plan comment, the one comment the assistant keeps on the issue, and edits it in place later; for outcome cannot_plan it says why.",
		Inputs: []workflow.Input{
			{Name: "plan", Type: "fix_plan", Required: true, Description: "The plan step's plan."},
			{Name: "next", Type: workflow.TypeString, Literal: true, Default: string(fixplan.NextPlanOnly),
				Enum:        []string{string(fixplan.NextPlanOnly), string(fixplan.NextAskApproval), string(fixplan.NextBuild)},
				Description: "What the comment's last line says follows the plan: plan_only, it is only a plan for people to build; ask_approval, how to approve it; build, that the assistant builds it now. It is only wording: the workflow's steps decide what happens."},
		},
		Outputs: []workflow.Output{
			{Name: "comment", Type: "comment", Description: "The plan comment."},
			{Name: "url", Type: workflow.TypeString, Description: "Link to it."},
		}}}
}
