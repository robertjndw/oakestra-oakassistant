package fix

import (
	"context"

	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"

	"github.com/robertjndw/oakestra-oakassistant/internal/fixplan"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/safetext"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
)

// HandOver is the action step type fix.hand_over: once the published
// rounds reached max_rounds it says on the pull request that people take
// over and notes it on the plan comment; below that it writes nothing.
// Both writes are upserts, so a second call changes nothing.
type HandOver struct{}

var _ steps.ActionStep = (*HandOver)(nil)

type handOverClaim struct {
	Comment bool `json:"comment,omitempty"`
}

// Run implements steps.ActionStep.
func (*HandOver) Run(ctx context.Context, env steps.Env, claim *steps.Claim) (steps.Result, error) {
	rounds, limit := steps.WholeIntInput(env.Inputs, "rounds", 0), steps.WholeIntInput(env.Inputs, "max_rounds", 5)
	if rounds < limit {
		return steps.Result{Outputs: map[string]any{"handed": false}}, nil
	}
	n, branch, err := ownPull(env)
	if err != nil {
		return steps.Result{}, err
	}
	if b := steps.StringInput(env.Inputs, "branch"); b != "" {
		branch = b
	}
	fg, repo := env.Forge, env.Repository.Repo
	body := safetext.CapComment(fixplan.HandOverComment(rounds, branch), fg.Capabilities())
	pv := steps.Preview{Kind: "comment", Body: body}
	if env.Run.DryRun {
		return steps.Result{Outputs: map[string]any{"handed": true}, Preview: &pv, Note: "Dry run: the hand-over is only shown."}, nil
	}
	var cl handOverClaim
	if _, err := claim.Load(&cl); err != nil {
		return steps.Result{}, err
	}
	if !cl.Comment {
		if err := claim.Save(ctx, handOverClaim{Comment: true}); err != nil {
			return steps.Result{}, err
		}
	}
	c, err := fg.UpsertComment(ctx, repo, forge.PullSubject(n), fixplan.Marker, body)
	if err != nil {
		return steps.Result{}, err
	}
	pv.Posted, pv.URL = true, c.URL
	if !env.Item.Subject.Pull {
		if _, err := setStatus(ctx, env, claim, true, func(bool) (string, error) { return fixplan.StatusHandedOver(n, rounds), nil }); err != nil {
			return steps.Result{}, err
		}
	}
	return steps.Result{Outputs: map[string]any{"handed": true}, Preview: &pv, Note: "Handed the pull request over to people."}, nil
}

// HandOverBlock is the catalog entry and implementation of the step type fix.hand_over.
func HandOverBlock() steps.Block {
	return steps.Block{Impl: &HandOver{}, Type: workflow.StepType{ID: HandOverStep, Kind: workflow.KindAction,
		Title: "Hand over", Category: workflow.CategoryFix, Icon: "hand", Needs: workflow.NeedsItem, Writes: true,
		Description: "Once rounds reached max_rounds, says once on the pull request that people take over from here and notes it on the plan. Before that it writes nothing.",
		Inputs: []workflow.Input{
			{Name: "pull", Type: workflow.OnPull, Required: true, Description: "The pull request."},
			{Name: "branch", Type: workflow.TypeBranch, Required: true, Description: "Its branch, named in the comment."},
			{Name: "rounds", Type: workflow.TypeInteger, Min: workflow.Bound(0), Max: workflow.Bound(100), Default: int64(0), Description: "The rounds of feedback published: fix.push_and_reply's rounds."},
			{Name: "max_rounds", Type: workflow.TypeInteger, Literal: true, Min: workflow.Bound(0), Max: workflow.Bound(20), Default: int64(5), Description: "The rounds the assistant answers before it hands over."},
		},
		Outputs: []workflow.Output{{Name: "handed", Type: workflow.TypeBoolean, Description: "Whether the pull request is handed over now."}}}}
}
