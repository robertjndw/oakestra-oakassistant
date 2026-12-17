package forgeact

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/safetext"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
)

// SetIssueType is the action step type forge.set_issue_type.
type SetIssueType struct{}

// NewSetIssueType returns the forge.set_issue_type step type.
func NewSetIssueType() *SetIssueType { return &SetIssueType{} }

var _ steps.ActionStep = (*SetIssueType)(nil)

// typeClaim is the type Run is about to set; see labelsClaim.
type typeClaim struct {
	IssueType string `json:"issue_type"`
}

// Run implements steps.ActionStep. The name must be one of the repository's
// issue types (set in the forge's spelling); an issue that has a type keeps
// it with only_if_unset (the default). A forge that refuses the type is a
// note, not a failure: the issue is triaged either way.
func (*SetIssueType) Run(ctx context.Context, env steps.Env, claim *steps.Claim) (steps.Result, error) {
	s, err := target(env)
	if err != nil {
		return steps.Result{}, err
	}
	if s.Pull {
		return steps.Result{}, steps.Skip("Pull requests have no issue type, so none was set.")
	}
	fg, repo := env.Forge, env.Repository.Repo
	var earlier typeClaim
	tried, err := claim.Load(&earlier)
	if err != nil {
		return steps.Result{}, err
	}
	name := earlier.IssueType
	var notes []string
	if !tried || name == "" {
		want, _ := env.Inputs["issue_type"].(string)
		want = strings.TrimSpace(want)
		types, err := fg.ListIssueTypes(ctx, repo)
		if err != nil {
			return steps.Result{}, err
		}
		name = ""
		for _, t := range types {
			if strings.EqualFold(strings.TrimSpace(t.Name), want) {
				name = t.Name
			}
		}
		if name == "" {
			notes = append(notes, fmt.Sprintf("The repository has no issue type %s, so none was set.", safetext.Code(safetext.OneLine(want))))
		} else if boolInput(env.Inputs, "only_if_unset", true) {
			is, err := fg.GetIssue(ctx, repo, s.Number)
			if err != nil {
				return steps.Result{}, err
			}
			if is.Type != "" {
				notes = append(notes, fmt.Sprintf("The issue has the type %s already, so it was kept.", safetext.Code(safetext.OneLine(is.Type))))
				name = ""
			}
		}
	}
	pv := steps.Preview{Kind: "issue_type", IssueType: name, Notes: notes}
	if name == "" {
		return steps.Result{Outputs: map[string]any{"refused": false}, Preview: &pv, Note: "No issue type was set."}, nil
	}
	if env.Run.DryRun {
		return steps.Result{Outputs: map[string]any{"refused": false}, Preview: &pv, Note: "Dry run: no issue type was set."}, nil
	}
	if !tried {
		if err := claim.Save(ctx, typeClaim{IssueType: name}); err != nil {
			return steps.Result{}, err
		}
	}
	err = fg.SetIssueType(ctx, repo, s.Number, name)
	switch {
	case errors.Is(err, forge.ErrInvalid) || errors.Is(err, forge.ErrForbidden):
		pv.Notes = append(pv.Notes, fmt.Sprintf("The forge did not accept the issue type %q, so it was not set.", name))
		pv.IssueType = ""
		return steps.Result{Outputs: map[string]any{"refused": true}, Preview: &pv, Note: "The forge did not accept the issue type."}, nil
	case err != nil:
		return steps.Result{}, err
	}
	pv.Posted = true
	return steps.Result{Outputs: map[string]any{"refused": false}, Preview: &pv, Note: "Set the issue type."}, nil
}

// SetIssueTypeBlock is the catalog entry and implementation of the step type forge.set_issue_type.
func SetIssueTypeBlock() steps.Block {
	return steps.Block{Impl: NewSetIssueType(), Type: workflow.StepType{ID: SetIssueTypeStep, Kind: workflow.KindAction,
		Title: "Set issue type", Category: workflow.CategoryRepository, Icon: "shapes", Needs: workflow.NeedsItem, Writes: true,
		Description: "Gives an issue one of the forge's issue types.",
		Inputs: []workflow.Input{
			workflow.OnInput(),
			{Name: "issue_type", Type: workflow.TypeString, Required: true, MaxLength: workflow.MaxLabelLength, Description: "The type's name."},
			{Name: "only_if_unset", Type: workflow.TypeBoolean, Default: true, Description: "Leaves an issue that has a type alone."},
		},
		Outputs: []workflow.Output{
			{Name: "refused", Type: workflow.TypeBoolean, Description: "True when the forge did not accept the type (the App lacks the permission, or the repository has no such type for it); false when it was set, kept, or not tried. Missing when the step was skipped. A triage comment that says whether the type was set takes this to pick its variant."},
		}}}
}
