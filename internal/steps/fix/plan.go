package fix

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/featurekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/fixplan"
	"github.com/robertjndw/oakestra-oakassistant/internal/issuekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobs"
	"github.com/robertjndw/oakestra-oakassistant/internal/safetext"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// Plan is the agent step type fix.plan: the model reads the default branch
// with the read-only tools and writes a plan, or says why it cannot.
type Plan struct{}

var (
	_ steps.AgentStep = (*Plan)(nil)
	_ steps.Phased    = (*Plan)(nil)
	_ steps.Wording   = (*Plan)(nil)
)

// Phase implements steps.Phased.
func (*Plan) Phase() string { return featurekit.PhasePlan }

// StepsWording implements steps.Wording.
func (*Plan) StepsWording() (what, setting string) { return "plan", "fix issue" }

// ResultSchema implements steps.AgentStep.
func (*Plan) ResultSchema(steps.Env) (json.RawMessage, error) {
	return featurekit.FixIssueSchema(), nil
}

// Prepare implements steps.AgentStep. A change request within the run
// revises the plan the loop posted before. A note that starts a new run
// revises the plan an earlier run left (env.Previous), as long as that run
// did not end with its pull request merged or closed, and the earlier
// run's last status goes into the prompt, so the next plan does not repeat
// what was just turned down or found impossible.
func (*Plan) Prepare(ctx context.Context, env steps.Env) (jobs.Prepared, error) {
	if env.Item.Subject.Pull {
		return jobs.Prepared{}, steps.Skip(skipNotIssue)
	}
	ic, err := issuekit.ReadIssue(ctx, env.Forge, env.Repository.Repo, env.Item.Subject.Number, env.Run.DryRun)
	if errors.Is(err, issuekit.ErrClosed) {
		return jobs.Prepared{}, steps.Skip(issuekit.ClosedSentence)
	}
	if err != nil {
		return jobs.Prepared{}, err
	}
	in, err := baseInputs(env, featurekit.FixPlanPrompt)
	if err != nil {
		return jobs.Prepared{}, err
	}
	if change := textOf(env.Inputs["change_request"]); change != "" {
		in.Note, in.NoteAuthor = change, strIn(env.Inputs, "change_request_author")
		if p := planOf(env.Inputs["previous_plan"]); fixplan.Planned(p) {
			in.Previous = &featurekit.FixPrevious{Plan: *p}
		}
	} else if note := textOf(env.Inputs["note"]); note != "" {
		in.Note, in.NoteAuthor = note, strIn(env.Inputs, "note_author")
		prev, err := earlierPlan(ctx, env)
		if err != nil {
			return jobs.Prepared{}, err
		}
		in.Previous = prev
	}
	p, err := prepared(in, ic.Subject(), ic.Comments, ic.Refs(), jobapi.ToolSetReadOnly, jobs.CheckoutDefaultHead)
	// The kit words the plan for its reader: the brief of a later job when
	// the workflow builds it, a plan for people otherwise.
	p.Mode = "suggest"
	if a := strIn(env.Inputs, "after_plan"); a == workflow.AfterPlanAsk || a == workflow.AfterPlanBuild {
		p.Mode = "apply"
	}
	return p, err
}

// earlierPlan is the plan an earlier run of the workflow left on the
// issue, with how that run ended: the plan comment's last line, which is
// the status the run wrote. A run whose pull request was merged or closed
// is done, and a new request plans afresh.
func earlierPlan(ctx context.Context, env steps.Env) (*featurekit.FixPrevious, error) {
	if env.Previous == nil {
		return nil, nil
	}
	p := planOf(env.Previous.Outputs["plan"])
	if !fixplan.Planned(p) {
		return nil, nil
	}
	c, found, err := planComment(ctx, env.Forge, env.Repository.Repo, env.Item.Subject.Number)
	if err != nil {
		return nil, err
	}
	prev := &featurekit.FixPrevious{Plan: *p}
	if found {
		last := fixplan.LastLine(c.Body)
		if fixplan.Done(last) {
			return nil, nil
		}
		if fixplan.Final(last) {
			prev.Outcome = last
		}
	}
	return prev, nil
}

// Finalize implements steps.AgentStep.
func (*Plan) Finalize(_ context.Context, env steps.Env, res steps.AgentResult) (steps.Result, error) {
	r, err := issuekit.DecodeResult[featurekit.FixResult](res.Result, "the fix result")
	if err != nil {
		return steps.Result{}, steps.Fail("The model's plan could not be read.", err)
	}
	if r.Phase != featurekit.PhasePlan || r.Plan == nil {
		return steps.Result{}, steps.Fail("The model's result is not a plan.", nil)
	}
	if env.Item.Subject.Pull {
		return steps.Result{}, steps.Fail(skipNotIssue, nil)
	}
	cannot := strings.TrimSpace(r.Plan.CannotPlan)
	if cannot == "" && (strings.TrimSpace(r.Plan.Summary) == "" || len(r.Plan.Steps) == 0) {
		return steps.Result{}, steps.Fail("The plan has no summary or no steps and does not say why.", nil)
	}
	out := map[string]any{"plan": toMap(r.Plan), "summary": safetext.Line(r.Plan.Summary, featurekit.MaxPlanSummary)}
	if cannot != "" {
		out["reason"] = safetext.Line(cannot, featurekit.MaxFixReason)
		return steps.Result{Outputs: out, Outcome: "cannot_plan"}, nil
	}
	return steps.Result{Outputs: out, Outcome: "planned"}, nil
}

// PlanBlock is the catalog entry and implementation of the step type fix.plan.
func PlanBlock() steps.Block {
	return steps.Block{Impl: &Plan{}, Type: workflow.StepType{ID: PlanStep, Kind: workflow.KindAgent,
		Title: "Plan fix", Category: workflow.CategoryFix, Icon: "clipboard-list", Needs: workflow.NeedsItem, Kit: "fix_issue", Reads: true, Outcomes: []string{"planned", "cannot_plan"},
		Description: "Writes a short plan for fixing the run's issue, or says why it cannot.",
		Inputs: []workflow.Input{
			steps.PromptInput(featurekit.FixPlanPrompt),
			workflow.InstructionsInput("the plan"),
			{Name: "note", Type: workflow.TypeString, MaxLength: 8000, Fenced: true,
				Description: "What the person who asked wrote after the command; templated values are untrusted data, fenced in the prompt."},
			{Name: "change_request", Type: workflow.TypeString, MaxLength: 8000, Fenced: true,
				Description: "A change asked of the previous plan; templated values are untrusted data, fenced in the prompt."},
			{Name: "previous_plan", Type: "fix_plan", Description: "The plan to revise. Untrusted data: a model wrote it from the issue, so the prompt fences it."},
			{Name: "note_author", Type: workflow.TypeLogin, Description: "Who wrote the note."},
			{Name: "change_request_author", Type: workflow.TypeLogin, Description: "Who asked for the change."},
			workflow.AfterPlanInput("What follows the plan: with ask or build the prompt says the plan is the brief of the job that builds it, with stop that it is for people to read."),
			workflow.ProtectedPathsInput(),
			workflow.MaxChangedFilesInput(),
		},
		Outputs: []workflow.Output{
			{Name: "plan", Type: "fix_plan", Description: "The plan."},
			{Name: "summary", Type: workflow.TypeString, Description: "The plan's summary."},
			{Name: "reason", Type: workflow.TypeString, Description: "Why there is no plan, for outcome cannot_plan."},
		}}}
}
