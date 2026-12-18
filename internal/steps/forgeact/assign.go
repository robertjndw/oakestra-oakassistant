package forgeact

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/safetext"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
)

// Assign is the action step type forge.assign.
type Assign struct{}

// NewAssign returns the forge.assign step type.
func NewAssign() *Assign { return &Assign{} }

var _ steps.ActionStep = (*Assign)(nil)

// assignClaim is the people Run is about to assign; see labelsClaim.
type assignClaim struct {
	Assignees []string `json:"assignees"`
}

// Run implements steps.ActionStep. Only assignable users are assigned, in
// the forge's spelling; anyone else is dropped and named. The assistant's
// own account (and its handle) is never assigned here, because assigning it
// is what asks for a fix: only an explicit assignment by a person does
// that. Nobody is ever unassigned, and with only_if_unassigned (the
// default) an item that has an assignee is left alone.
func (*Assign) Run(ctx context.Context, env steps.Env, claim *steps.Claim) (steps.Result, error) {
	s, err := target(env)
	if err != nil {
		return steps.Result{}, err
	}
	if s.Pull {
		return steps.Result{}, steps.Skip("Pull requests have no assignees here, so nobody was assigned.")
	}
	fg, repo := env.Forge, env.Repository.Repo
	var earlier assignClaim
	tried, err := claim.Load(&earlier)
	if err != nil {
		return steps.Result{}, err
	}
	is, err := fg.GetIssue(ctx, repo, s.Number)
	if err != nil {
		return steps.Result{}, err
	}
	var add, notes []string
	if tried && len(earlier.Assignees) > 0 {
		add = earlier.Assignees
	} else {
		users, err := fg.ListAssignableUsers(ctx, repo)
		if err != nil {
			return steps.Result{}, err
		}
		self, err := fg.Self(ctx)
		if err != nil {
			return steps.Result{}, err
		}
		bot := []string{self.Login, fg.Handle()}
		for _, l := range steps.DistinctStrings(env.Inputs["assignees"]) {
			canon := ""
			for _, u := range users {
				if strings.EqualFold(u.Login, l) {
					canon = u.Login
				}
			}
			switch {
			case slices.ContainsFunc(bot, func(b string) bool { return b != "" && strings.EqualFold(b, l) }):
				notes = append(notes, "The assistant's own account is never assigned by a workflow, so it was left out.")
			case canon == "":
				notes = append(notes, fmt.Sprintf("%s cannot be assigned in this repository, so was left out.", safetext.Code(safetext.OneLine(l))))
			case !slices.Contains(add, canon):
				add = append(add, canon)
			}
		}
		if len(add) > 0 && len(is.Assignees) > 0 && steps.BoolInput(env.Inputs, "only_if_unassigned", true) {
			notes = append(notes, "The issue is assigned already, so nobody else was assigned.")
			add = nil
		}
	}
	pv := steps.Preview{Kind: "assign", Assignees: add, Notes: notes}
	if len(add) == 0 {
		return steps.Result{Outputs: map[string]any{"assigned": []any{}}, Preview: &pv, Note: "Nobody was assigned."}, nil
	}
	if env.Run.DryRun {
		return steps.Result{Outputs: map[string]any{"assigned": steps.AnyList(add)}, Preview: &pv, Note: "Dry run: nobody was assigned."}, nil
	}
	if !tried {
		if err := claim.Save(ctx, assignClaim{Assignees: add}); err != nil {
			return steps.Result{}, err
		}
	}
	// The forge replaces the list, so the people already on the issue are
	// part of what is sent: nobody is taken off.
	all := slices.Clone(is.Assignees)
	for _, a := range add {
		if !slices.ContainsFunc(all, func(o string) bool { return strings.EqualFold(o, a) }) {
			all = append(all, a)
		}
	}
	if err := fg.SetAssignees(ctx, repo, forge.IssueSubject(s.Number), all); err != nil {
		return steps.Result{}, err
	}
	pv.Posted = true
	return steps.Result{Outputs: map[string]any{"assigned": steps.AnyList(add)}, Preview: &pv, Note: "Assigned the issue."}, nil
}

// AssignBlock is the catalog entry and implementation of the step type forge.assign.
func AssignBlock() steps.Block {
	return steps.Block{Impl: NewAssign(), Type: workflow.StepType{ID: AssignStep, Kind: workflow.KindAction,
		Title: "Assign", Category: workflow.CategoryRepository, Icon: "user-plus", Needs: workflow.NeedsItem, Writes: true, Changes: true,
		Description: "Assigns assignable users; anyone else is dropped and named in the preview. Never unassigns.",
		Inputs: []workflow.Input{
			workflow.OnInput(),
			{Name: "assignees", Type: "list<login>", Required: true, MaxItems: 10, Description: "Who to assign."},
			{Name: "only_if_unassigned", Type: workflow.TypeBoolean, Default: true, Description: "Leaves an item that has an assignee alone."},
		},
		Outputs: []workflow.Output{{Name: "assigned", Type: "list<login>", Description: "Who it assigned."}}}}
}
