package enrich

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"

	"github.com/robertjndw/oakestra-oakassistant/internal/enrichplan"
	"github.com/robertjndw/oakestra-oakassistant/internal/featurekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/issuekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobs"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
)

// StepType is the id of the step type in the catalog.
const StepType = "enrich"

// Enrich is the agent step type enrich: it restates a bug report, lists
// what is missing, suspects files and commits and, when the repository
// allows reproduction, tries to reproduce the bug in the sandbox. It shares
// its rendering with the bug_enrichment feature (package enrichplan).
type Enrich struct{}

// New returns the enrich step type.
func New() *Enrich { return &Enrich{} }

var (
	_ steps.AgentStep = (*Enrich)(nil)
	_ steps.Wording   = (*Enrich)(nil)
)

// StepsWording implements steps.Wording.
func (*Enrich) StepsWording() (what, setting string) { return "bug enrichment", "bug enrichment" }

// ResultSchema implements steps.AgentStep.
func (*Enrich) ResultSchema(steps.Env) (json.RawMessage, error) {
	return featurekit.BugEnrichmentSchema(), nil
}

// Prepare implements steps.AgentStep. Reproduction is asked for only when
// the repository enabled it; the checkout is the default branch head, so
// nothing from a fork is ever run, and the runner falls back to a static
// analysis when its privilege separation is not active.
func (*Enrich) Prepare(ctx context.Context, env steps.Env) (jobs.Prepared, error) {
	if env.Item.Subject.Pull {
		return jobs.Prepared{}, steps.Skip("Bug enrichment runs on issues only.")
	}
	ic, err := issuekit.ReadIssue(ctx, env.Forge, env.Repository.Repo, env.Item.Subject.Number, env.Run.DryRun)
	if errors.Is(err, issuekit.ErrClosed) {
		return jobs.Prepared{}, steps.Skip("%s", issuekit.ClosedSentence)
	}
	if err != nil {
		return jobs.Prepared{}, err
	}
	task, err := featurekit.CustomTask(env.Inputs["prompt"], featurekit.EnrichPrompt)
	if err != nil {
		return jobs.Prepared{}, steps.Fail("The step's prompt could not be read.", err)
	}
	inputs, err := json.Marshal(featurekit.EnrichInputs{ReproductionRequested: env.Repository.Reproduce, Prompt: task})
	if err != nil {
		return jobs.Prepared{}, err
	}
	toolSet := jobapi.ToolSetReadOnly
	if env.Repository.Reproduce {
		toolSet = jobapi.ToolSetRun
	}
	return jobs.Prepared{Subject: ic.Subject(), Comments: ic.Comments, Refs: ic.Refs(), Inputs: inputs, ToolSet: toolSet,
		Checkout: jobs.CheckoutDefaultHead, Needs: featurekit.TaskNeeds(task)}, nil
}

// Finalize implements steps.AgentStep. Whether commands ran is the
// runner's word, not the model's: a reproduction verdict from a job that
// had no run tool, or made no run call, is dropped and the preview says so.
func (*Enrich) Finalize(_ context.Context, env steps.Env, res steps.AgentResult) (steps.Result, error) {
	r, err := issuekit.DecodeResult[featurekit.EnrichResult](res.Result, "the enrichment result")
	if err != nil {
		return steps.Result{}, steps.Fail("The model's bug notes could not be read.", err)
	}
	if env.Item.Subject.Pull {
		return steps.Result{}, steps.Fail("Bug enrichment runs on issues only.", nil)
	}
	an := enrichplan.Analyse(r, enrichplan.Run{RunTool: res.Runner.RunTool, RunCalls: res.Runner.RunCalls,
		Reproduce: env.Repository.Reproduce}, env.Forge.Capabilities())
	verdict := "none"
	if an.Repro != nil {
		verdict = an.Repro.Verdict
	}
	out := map[string]any{"result": r, "comment": an.Body, "verdict": verdict, "severity": r.Severity}
	if an.Repro != nil {
		opts := enrichplan.Options{ReproducedLabel: stringPtr(env.Inputs, "reproduced_label"),
			CannotReproduceLabel: stringPtr(env.Inputs, "cannot_reproduce_label")}
		if l := enrichplan.VerdictLabelName(opts, an.Repro.Verdict); l != "" {
			out["verdict_label"] = l
		}
	}
	pv := steps.Preview{Kind: "comment", Body: an.Body, Notes: an.Notes}
	return steps.Result{Outputs: out, Preview: &pv}, nil
}

func stringPtr(in map[string]any, name string) *string {
	s, ok := in[name].(string)
	if !ok {
		return nil
	}
	return &s
}

// Block is the catalog entry and implementation of the step type enrich.
func Block() steps.Block {
	return steps.Block{Impl: New(), Type: workflow.StepType{ID: StepType, Kind: workflow.KindAgent,
		Title: "Enrich bug report", Category: workflow.CategoryIssues, Icon: "bug", Needs: workflow.NeedsItem, Kit: "bug_enrichment", Reads: true,
		Description: "Restates a bug report, lists missing information, suspects files and commits and, with reproduction on, tries to reproduce it.",
		Inputs: []workflow.Input{
			steps.PromptInput(featurekit.EnrichPrompt),
			{Name: "reproduced_label", Type: workflow.TypeString, Literal: true, Default: "reproduced", MaxLength: workflow.MaxLabelLength, Format: workflow.FormatLabel,
				Description: "The verdict_label after a reproduced verdict; empty for none."},
			{Name: "cannot_reproduce_label", Type: workflow.TypeString, Literal: true, Default: "cannot-reproduce", MaxLength: workflow.MaxLabelLength, Format: workflow.FormatLabel,
				Description: "The verdict_label after a not reproduced verdict; empty for none."},
		},
		Outputs: []workflow.Output{
			{Name: "result", Type: "enrichment", Description: "The vetted enrichment."},
			{Name: "comment", Type: workflow.TypeString, Rendered: true, Description: "The rendered enrichment comment."},
			{Name: "verdict", Type: workflow.TypeString, Enum: []string{"reproduced", "not_reproduced", "inconclusive", "none"},
				Description: "The reproduction verdict, none when nothing ran."},
			{Name: "verdict_label", Type: workflow.TypeString, Description: "The label the verdict earns, missing when none."},
			{Name: "severity", Type: workflow.TypeString, Enum: []string{"low", "medium", "high", "critical", "unknown"}, Description: "The estimated severity."},
		}}}
}
