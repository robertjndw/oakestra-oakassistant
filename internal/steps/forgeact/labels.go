package forgeact

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"

	"github.com/robertjndw/oakestra-oakassistant/internal/issuekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/safetext"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
)

// AddLabels is the action step type forge.add_labels.
type AddLabels struct{}

// NewAddLabels returns the forge.add_labels step type.
func NewAddLabels() *AddLabels { return &AddLabels{} }

var _ steps.ActionStep = (*AddLabels)(nil)

// labelsClaim is the labels Run is about to add. They count as its own
// write when it is tried again: by then the issue carries them, and
// without the claim the step would report that it added nothing.
type labelsClaim struct {
	Labels []string `json:"labels"`
}

// Run implements steps.ActionStep. Whatever the labels input holds is
// checked against the repository's label list now, whoever produced it: an
// unknown name is dropped and named in the preview, never created. Labels
// are only added, and one the item has already is left out.
func (*AddLabels) Run(ctx context.Context, env steps.Env, claim *steps.Claim) (steps.Result, error) {
	s, err := target(env)
	if err != nil {
		return steps.Result{}, err
	}
	want := steps.DistinctStrings(env.Inputs["labels"])
	fg, repo := env.Forge, env.Repository.Repo
	var notes []string
	var add []string
	var earlier labelsClaim
	tried, err := claim.Load(&earlier)
	if err != nil {
		return steps.Result{}, err
	}
	if tried && len(earlier.Labels) > 0 {
		add = earlier.Labels
	} else {
		known, err := fg.ListLabels(ctx, repo)
		if err != nil {
			return steps.Result{}, err
		}
		have := issuekit.LabelSet(known)
		current, err := labelsOf(ctx, env, s)
		if err != nil {
			return steps.Result{}, err
		}
		for _, l := range want {
			canon, ok := have[strings.ToLower(l)]
			switch {
			case !issuekit.ValidLabelName(l) || !ok:
				notes = append(notes, fmt.Sprintf("The repository has no label %s, so it was not added.", safetext.Code(safetext.OneLine(l))))
			case issuekit.HasLabel(current, canon) || slices.Contains(add, canon):
			default:
				add = append(add, canon)
			}
		}
	}
	pv := steps.Preview{Kind: "labels", Labels: add, Notes: notes}
	if len(add) == 0 {
		return steps.Result{Outputs: map[string]any{"added": []any{}}, Preview: &pv, Note: labelsNote("There was no label to add.", notes)}, nil
	}
	if env.Run.DryRun {
		return steps.Result{Outputs: map[string]any{"added": steps.AnyList(add)}, Preview: &pv, Note: labelsNote("Dry run: nothing was added.", notes)}, nil
	}
	if !tried {
		if err := claim.Save(ctx, labelsClaim{Labels: add}); err != nil {
			return steps.Result{}, err
		}
	}
	if err := fg.AddLabels(ctx, repo, s, add); err != nil {
		return steps.Result{}, err
	}
	pv.Posted = true
	return steps.Result{Outputs: map[string]any{"added": steps.AnyList(add)}, Preview: &pv, Note: labelsNote("Added the labels.", notes)}, nil
}

// labelsNote is the step's note with the dropped labels added, so the
// run's page shows them outside the preview.
func labelsNote(note string, dropped []string) string {
	return safetext.ClipText(strings.Join(append([]string{note}, dropped...), " "), 480)
}

// AddLabelsBlock is the catalog entry and implementation of the step type forge.add_labels.
func AddLabelsBlock() steps.Block {
	return steps.Block{Impl: NewAddLabels(), Type: workflow.StepType{ID: AddLabelsStep, Kind: workflow.KindAction,
		Title: "Add labels", Category: workflow.CategoryRepository, Icon: "tag", Needs: workflow.NeedsItem, Writes: true, Changes: true,
		Description: "Adds labels the repository has; unknown ones are dropped and named in the step's note. Never removes a label.",
		Inputs: []workflow.Input{
			workflow.OnInput(),
			{Name: "labels", Type: "list<string>", Required: true, MaxItems: workflow.MaxLabels, MaxLength: workflow.MaxLabelLength, Format: workflow.FormatLabel, Description: "The labels."},
		},
		Outputs: []workflow.Output{{Name: "added", Type: "list<string>", Description: "The labels it added."}}}}
}
