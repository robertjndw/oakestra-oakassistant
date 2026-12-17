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
)

// Implement is the agent step type fix.implement: the model changes a copy
// of the default branch head as the plan says, with the edit tools (and
// the run tool where grantToolSet allows it). Nothing is committed here;
// forge.open_pull commits the vetted change set.
type Implement struct{ Trigger string }

var (
	_ steps.AgentStep = (*Implement)(nil)
	_ steps.Phased    = (*Implement)(nil)
	_ steps.Wording   = (*Implement)(nil)
)

// Phase implements steps.Phased.
func (*Implement) Phase() string { return featurekit.PhaseImplement }

// StepsWording implements steps.Wording.
func (*Implement) StepsWording() (what, setting string) { return "change", "fix issue" }

// ResultSchema implements steps.AgentStep.
func (*Implement) ResultSchema(steps.Env) (json.RawMessage, error) {
	return featurekit.FixIssueSchema(), nil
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
	in := baseInputs(env)
	in.Plan = p
	// The job asks for the run tool; package jobs grants it only where the
	// repository has reproduction on, and the runner only when it can
	// confine commands.
	prep, err := prepared(in, ic.Subject(), ic.Comments, ic.Refs(), jobapi.ToolSetEditRun, jobs.CheckoutDefaultHead)
	// Only a workflow that builds runs this step.
	prep.Mode = "apply"
	return prep, err
}

// Finalize implements steps.AgentStep. A blocked plan ends with outcome
// blocked and the sentence for the plan comment. Otherwise the change set
// is checked as a commit would be (paths, protected prefixes, file count,
// regular files), and a refused one fails the step with the sentence the
// plan comment shows; the title and body are rendered here, the tested
// line from the runner's report rather than the model's word.
func (s *Implement) Finalize(_ context.Context, env steps.Env, res steps.AgentResult) (steps.Result, error) {
	r, err := issuekit.DecodeResult[featurekit.FixResult](res.Result, "the fix result")
	if err != nil {
		return steps.Result{}, steps.Fail("The model's change could not be read.", err)
	}
	if r.Phase != featurekit.PhaseImplement || r.Change == nil {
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
	body := safetext.CapComment(fixplan.PullBody(s.Trigger, issue, *r.Change,
		fixplan.TestedLine(r.Change.Tests, res.Runner.RunTool, res.Runner.RunCalls, env.Repository), caps), caps)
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
