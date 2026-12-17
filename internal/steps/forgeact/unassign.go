package forgeact

import (
	"context"
	"errors"
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
)

// UnassignAssistant is the action step type forge.unassign_assistant: it
// takes the assistant's own account and its handle off an issue's
// assignees and passes everyone else back, since SetAssignees replaces the
// list.
type UnassignAssistant struct{}

// NewUnassignAssistant returns the forge.unassign_assistant step type.
func NewUnassignAssistant() *UnassignAssistant { return &UnassignAssistant{} }

var _ steps.ActionStep = (*UnassignAssistant)(nil)

// Run implements steps.ActionStep. Setting the same list twice changes
// nothing, so it needs no claim beyond the write guard.
func (*UnassignAssistant) Run(ctx context.Context, env steps.Env, claim *steps.Claim) (steps.Result, error) {
	s, err := target(env)
	if err != nil {
		return steps.Result{}, err
	}
	if s.Pull {
		return steps.Result{}, steps.Skip("Pull requests have no assignees the assistant keeps.")
	}
	fg, repo := env.Forge, env.Repository.Repo
	is, err := fg.GetIssue(ctx, repo, s.Number)
	if errors.Is(err, forge.ErrNotFound) {
		return steps.Result{}, steps.Skip("The issue is gone.")
	}
	if err != nil {
		return steps.Result{}, err
	}
	self, err := fg.Self(ctx)
	if err != nil {
		return steps.Result{}, err
	}
	keep := make([]string, 0, len(is.Assignees))
	var removed []string
	for _, a := range is.Assignees {
		if strings.EqualFold(a, self.Login) || (fg.Handle() != "" && strings.EqualFold(a, fg.Handle())) {
			removed = append(removed, a)
			continue
		}
		keep = append(keep, a)
	}
	if len(removed) == 0 {
		return steps.Result{Note: "The assistant was not assigned."}, nil
	}
	pv := steps.Preview{Kind: "assignees", Body: "Unassigned " + strings.Join(removed, ", ") + ".", Assignees: keep}
	if env.Run.DryRun {
		return steps.Result{Preview: &pv, Note: "Dry run: nobody was unassigned."}, nil
	}
	if err := claim.Save(ctx, map[string]any{"unassign": removed}); err != nil {
		return steps.Result{}, err
	}
	if err := fg.SetAssignees(ctx, repo, s, keep); err != nil {
		return steps.Result{}, err
	}
	pv.Posted = true
	return steps.Result{Preview: &pv, Note: "Took the assistant off the assignees."}, nil
}

// UnassignBlock is the catalog entry and implementation of the step type forge.unassign_assistant.
func UnassignBlock() steps.Block {
	return steps.Block{Impl: NewUnassignAssistant(), Type: workflow.StepType{ID: UnassignStep, Kind: workflow.KindAction,
		Title: "Unassign assistant", Category: workflow.CategoryRepository, Icon: "user-minus", Needs: workflow.NeedsItem, Writes: true,
		Description: "Takes the assistant's own account and handle off the assignees, nobody else.",
		Inputs:      []workflow.Input{workflow.OnInput()}, Outputs: []workflow.Output{}}}
}
