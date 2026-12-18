package fix

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"

	"github.com/robertjndw/oakestra-oakassistant/internal/fixplan"
	"github.com/robertjndw/oakestra-oakassistant/internal/issuekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobs"
	"github.com/robertjndw/oakestra-oakassistant/internal/kit"
	"github.com/robertjndw/oakestra-oakassistant/internal/safetext"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
)

// Implement is the agent step type fix.implement: the model changes a copy
// of the default branch head as the plan says, with the edit tools (and
// the run tool where grantToolSet allows it). Nothing is committed here;
// forge.open_pull commits the vetted change set.
type Implement struct{}

// Values of fix.implement's commands input.
const (
	CommandsFeedback = "feedback"
	CommandsStop     = "stop"
	CommandsNone     = "none"
)

var (
	_ steps.AgentStep = (*Implement)(nil)
	_ steps.Phased    = (*Implement)(nil)
	_ steps.Wording   = (*Implement)(nil)
)

// Phase implements steps.Phased.
func (*Implement) Phase() string { return kit.PhaseImplement }

// StepsWording implements steps.Wording.
func (*Implement) StepsWording() (what, setting string) { return "change", "fix issue" }

// ResultSchema implements steps.AgentStep.
func (*Implement) ResultSchema(steps.Env) (json.RawMessage, error) {
	return kit.FixSchema(), nil
}

// Prepare implements steps.AgentStep. The checkout is pinned to the
// default branch head as it is now; the engine keeps that commit as the
// one the change set must be based on.
func (*Implement) Prepare(ctx context.Context, env steps.Env) (jobs.Prepared, error) {
	if env.Item.Subject.Pull {
		return jobs.Prepared{}, steps.Skip(skipNotIssue)
	}
	if !env.Forge.Capabilities().Commits {
		return jobs.Prepared{}, steps.Skip(skipNoCommits)
	}
	p := planOf(env.Inputs["plan"])
	if !fixplan.Planned(p) {
		return jobs.Prepared{}, steps.Skip(skipNoPlan)
	}
	ic, err := issuekit.ReadIssue(ctx, env.Forge, env.Repository.Repo, env.Item.Subject.Number, env.Run.DryRun)
	if errors.Is(err, issuekit.ErrClosed) {
		return jobs.Prepared{}, steps.Skip(issuekit.ClosedSentence)
	}
	if err != nil {
		return jobs.Prepared{}, err
	}
	in, err := baseInputs(env, kit.FixImplementPrompt)
	if err != nil {
		return jobs.Prepared{}, err
	}
	in.Plan = p
	// The job asks for the run tool; package jobs grants it only where the
	// repository has reproduction on, and the runner only when it can
	// confine commands.
	return prepared(in, ic.Subject(), ic.Comments, ic.Refs(), jobapi.ToolSetEditRun, jobs.CheckoutDefaultHead)
}

// Finalize implements steps.AgentStep. A blocked plan ends with outcome
// blocked and the sentence for the plan comment. Otherwise the change set
// is checked as a commit would be (paths, protected prefixes, file count,
// regular files), and a refused one fails the step with the sentence the
// plan comment shows; the title and body are rendered here, the tested
// line from the runner's report rather than the model's word.
func (s *Implement) Finalize(_ context.Context, env steps.Env, res steps.AgentResult) (steps.Result, error) {
	r, err := issuekit.DecodeResult[kit.FixResult](res.Result, "the fix result")
	if err != nil {
		return steps.Result{}, steps.Fail("The model's change could not be read.", err)
	}
	if r.Phase != kit.PhaseImplement || r.Change == nil {
		return steps.Result{}, steps.Fail("The model's result is not a change.", nil)
	}
	if b := strings.TrimSpace(r.Change.Blocked); b != "" {
		reason := fixplan.ReasonBlocked(b)
		return steps.Result{Outputs: map[string]any{"reason": reason}, Outcome: "blocked", Note: reason}, nil
	}
	maxFiles, protected := limits(env)
	_, shown, reason := fixplan.CheckChanges(res.Changes, res.Checkout, maxFiles, protected)
	if reason != "" {
		return steps.Result{}, steps.Fail(reason, nil)
	}
	issue := env.Item.Subject.Number
	caps := env.Forge.Capabilities()
	title := fixplan.PullTitle(r.Change.Title, issue)
	hint := fixplan.HintFeedback
	switch steps.StringInput(env.Inputs, "commands") {
	case CommandsStop:
		hint = fixplan.HintStop
	case CommandsNone:
		hint = fixplan.HintNone
	}
	body := safetext.CapComment(fixplan.PullBody(issue, *r.Change,
		fixplan.TestedLine(r.Change.Tests, res.Runner.RunTool, res.Runner.RunCalls, env.Repository), hint, caps), caps)
	pv := steps.Preview{Kind: "pull", Title: title, Body: body}
	for _, f := range shown {
		pv.Files = append(pv.Files, steps.PreviewFile{Path: f.Path, Deleted: f.Deleted})
	}
	return steps.Result{
		Outputs: map[string]any{"changes": steps.ChangesRef(res.JobID, res.Changes), "title": title, "body": body},
		Outcome: "done",
		Preview: &pv,
	}, nil
}

// ImplementBlock is the catalog entry and implementation of the step type fix.implement.
func ImplementBlock() steps.Block {
	return steps.Block{Impl: &Implement{}, Type: workflow.StepType{ID: ImplementStep, Kind: workflow.KindAgent,
		Title: "Implement fix", Category: workflow.CategoryFix, Icon: "code", Needs: workflow.NeedsItem, Kit: "fix", Reads: true, Outcomes: []string{"done", "blocked"},
		Description: "Changes the code on the default branch head as the plan says, with the edit tools.",
		Inputs: []workflow.Input{
			steps.PromptInput(kit.FixImplementPrompt),
			{Name: "plan", Type: "fix_plan", Required: true, Description: "The plan. Untrusted data: a model wrote it from the issue, so the prompt fences it."},
			workflow.InstructionsInput("the code"),
			workflow.ProtectedPathsInput(),
			workflow.MaxChangedFilesInput(),
			{Name: "commands", Type: workflow.TypeString, Literal: true, Default: CommandsFeedback, Enum: []string{CommandsFeedback, CommandsStop, CommandsNone},
				Description: "What the pull request description's last line says people can do: feedback, how to ask for changes and how to stop; stop, only how to stop; none, no such line. It is only wording: the workflow's steps decide what happens."},
		},
		Outputs: []workflow.Output{
			{Name: "changes", Type: "changes", Description: "The changed files."},
			{Name: "title", Type: workflow.TypeString, Rendered: true, Description: "A pull request title."},
			{Name: "body", Type: workflow.TypeString, Rendered: true, Description: "A pull request description, with what was tested as the runner reported it."},
			{Name: "reason", Type: workflow.TypeString, Description: "Why the plan could not be implemented, for outcome blocked."},
		}}}
}
