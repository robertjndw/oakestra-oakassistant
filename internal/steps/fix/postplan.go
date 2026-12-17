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
	switch strIn(env.Inputs, "after_plan") {
	case workflow.AfterPlanAsk:
		next = fixplan.NextApprove
	case workflow.AfterPlanBuild:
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
