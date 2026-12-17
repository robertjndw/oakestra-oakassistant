package fix

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"

	"github.com/robertjndw/oakestra-oakassistant/internal/featurekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/fixplan"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/issuekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobs"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
)

// Feedback is the agent step type fix.feedback: the model answers the
// review feedback of a round on the assistant's own pull request, editing
// the head of its branch where asked.
//
// A round takes the items its request counted (a pull.feedback event's
// feedback list, or the "/oak fix <change>" comment of a command), and
// every item an earlier round of the run took but nobody answered: a round
// whose job failed, or whose commit found the branch moved, leaves its
// items for the next one. Items that came after the round started are not
// in any request yet, so they wait for the event that counts them.
type Feedback struct{}

var (
	_ steps.AgentStep = (*Feedback)(nil)
	_ steps.Phased    = (*Feedback)(nil)
	_ steps.Wording   = (*Feedback)(nil)
)

// Phase implements steps.Phased.
func (*Feedback) Phase() string { return featurekit.PhaseFeedback }

// StepsWording implements steps.Wording.
func (*Feedback) StepsWording() (what, setting string) { return "answer to the review", "fix issue" }

// ResultSchema implements steps.AgentStep.
func (*Feedback) ResultSchema(steps.Env) (json.RawMessage, error) {
	return featurekit.FixIssueSchema(), nil
}

// round is what a round may answer: the ids its requests counted, and the
// command items among them.
type round struct {
	ids      map[string]bool
	commands []fixplan.Item
}

// requestItems adds what one request (an event record) counted.
func (r *round) add(req any) {
	ev, ok := req.(map[string]any)
	if !ok {
		return
	}
	if list, ok := ev["feedback"].([]any); ok {
		for _, e := range list {
			m, _ := e.(map[string]any)
			kind, _ := m["kind"].(string)
			if n := intIn(m, "id", 0); kind != "" && n > 0 {
				r.ids[fixplan.ItemID(kind, int64(n))] = true
			}
		}
	}
	cmd, _ := ev["command"].(map[string]any)
	c, _ := ev["comment"].(map[string]any)
	if cmd["name"] != fixplan.CommandFix || c == nil {
		return
	}
	note, _ := cmd["note"].(string)
	id := intIn(c, "id", 0)
	if strings.TrimSpace(note) == "" || id <= 0 {
		return
	}
	author, _ := c["author"].(string)
	it := fixplan.CommandItem(forge.Comment{ID: int64(id), Author: forge.User{Login: author}}, note)
	if !r.ids[it.ID] {
		r.ids[it.ID] = true
		r.commands = append(r.commands, it)
	}
}

// roundOf collects the round of env: its own request first, then the
// requests of the earlier rows of the step.
func roundOf(env steps.Env) *round {
	r := &round{ids: map[string]bool{}}
	r.add(env.Inputs["request"])
	for _, e := range env.Earlier {
		r.add(e.Inputs["request"])
	}
	return r
}

// Prepare implements steps.AgentStep. The run only ever writes to its own
// branch in its own repository: a pull request that is closed, comes from
// a fork or from another branch than the one forge.open_pull claimed is
// not the assistant's to edit. The checkout is the branch head as it is
// now, which the engine keeps as the commit the change must be based on.
func (*Feedback) Prepare(ctx context.Context, env steps.Env) (jobs.Prepared, error) {
	n, branch, err := ownPull(env)
	if err != nil {
		return jobs.Prepared{}, err
	}
	fg, repo := env.Forge, env.Repository.Repo
	if !fg.Capabilities().Commits {
		return jobs.Prepared{}, steps.Skip(skipNoCommits)
	}
	pull, err := fg.GetPull(ctx, repo, n)
	if err != nil {
		return jobs.Prepared{}, err
	}
	if pull.State != forge.StateOpen {
		return jobs.Prepared{}, steps.Skip(skipPullGone)
	}
	if pull.IsFork || branch == "" || pull.HeadRef != branch {
		return jobs.Prepared{}, steps.Skip(skipNoRun)
	}
	items, err := pending(ctx, env, n)
	if err != nil {
		return jobs.Prepared{}, err
	}
	if len(items) == 0 {
		return jobs.Prepared{}, steps.Skip(skipNoItems)
	}
	in, err := baseInputs(env, featurekit.FixFeedbackPrompt)
	if err != nil {
		return jobs.Prepared{}, err
	}
	if p := planOf(env.Inputs["plan"]); fixplan.Planned(p) {
		in.Plan = p
	}
	if !env.Item.Subject.Pull {
		is, err := fg.GetIssue(ctx, repo, env.Item.Subject.Number)
		switch {
		case err == nil:
			in.Issue = &featurekit.FixIssueRef{Number: is.Number, Title: is.Title, Body: is.Body}
		case !errors.Is(err, forge.ErrNotFound):
			return jobs.Prepared{}, err
		}
	}
	in.Feedback = fixplan.FeedbackInputs(items)
	subject := jobapi.Subject{Kind: jobapi.SubjectPull, Number: pull.Number, Title: pull.Title, Body: pull.Body,
		Author: pull.Author.Login, URL: pull.URL, Draft: pull.Draft, Labels: pull.Labels}
	// The head as it is now, not the head the event saw: the commit goes on
	// top of the current one anyway, and a job on a stale head could only
	// end in a conflict.
	refs := jobapi.Repo{HeadSHA: pull.HeadSHA, HeadRef: pull.HeadRef, BaseSHA: pull.BaseSHA, BaseRef: pull.BaseRef}
	p, err := prepared(in, subject, nil, refs, jobapi.ToolSetEditRun, jobs.CheckoutOwnHead)
	// Only a workflow that builds runs this step.
	p.Mode = "apply"
	return p, err
}

// pending lists the round's items that wait for an answer.
func pending(ctx context.Context, env steps.Env, pull int) ([]fixplan.Item, error) {
	r := roundOf(env)
	who, err := fixplan.NewApprovers(ctx, env.Forge, env.Repository.Repo, nil)
	if err != nil {
		return nil, err
	}
	answered := map[string]bool{}
	for _, id := range stringList(env.Inputs["answered"]) {
		answered[id] = true
	}
	// A thread the assistant replied in is answered, whatever the run's
	// outputs could still tell.
	if env.Forge.Capabilities().ReviewReplies {
		fbs, err := env.Forge.ListPullFeedback(ctx, env.Repository.Repo, pull)
		if err != nil {
			return nil, err
		}
		for _, fb := range fbs {
			if fb.InReplyTo > 0 && who.IsSelf(fb.Author) {
				answered[fixplan.ItemID(string(forge.FeedbackInline), fb.InReplyTo)] = true
			}
		}
	}
	return fixplan.Pending(ctx, env.Forge, env.Repository.Repo, pull, who,
		func(id string) bool { return answered[id] }, func(id string) bool { return r.ids[id] }, r.commands...)
}

// Finalize implements steps.AgentStep. Replies to anything but the
// round's items are dropped: an id the model made up, or one of an item
// that came later, is never answered from this round.
func (*Feedback) Finalize(_ context.Context, env steps.Env, res steps.AgentResult) (steps.Result, error) {
	r, err := issuekit.DecodeResult[featurekit.FixResult](res.Result, "the fix result")
	if err != nil {
		return steps.Result{}, steps.Fail("The model's answers could not be read.", err)
	}
	if r.Phase != featurekit.PhaseFeedback || r.Replies == nil {
		return steps.Result{}, steps.Fail("The model's result is not an answer to the review.", nil)
	}
	in := roundOf(env)
	replies := []any{}
	seen := map[string]bool{}
	for _, rp := range r.Replies {
		if !in.ids[rp.ID] || seen[rp.ID] {
			continue
		}
		seen[rp.ID] = true
		replies = append(replies, toMap(rp))
	}
	out := map[string]any{"replies": replies}
	if res.Changes != nil && len(res.Changes.Files) > 0 {
		out["changes"] = steps.ChangesRef(res.JobID, res.Changes)
	}
	return steps.Result{Outputs: out}, nil
}

// FeedbackBlock is the catalog entry and implementation of the step type fix.feedback.
func FeedbackBlock() steps.Block {
	return steps.Block{Impl: &Feedback{}, Type: workflow.StepType{ID: FeedbackStep, Kind: workflow.KindAgent,
		Title: "Answer review feedback", Category: workflow.CategoryFix, Icon: "messages-square", Needs: workflow.NeedsItem, Kit: "fix_issue", Reads: true,
		Description: "Answers the unanswered review feedback on the assistant's pull request, changing code on its branch where asked.",
		Inputs: []workflow.Input{
			steps.PromptInput(featurekit.FixFeedbackPrompt),
			{Name: "pull", Type: workflow.OnPull, Required: true, Description: "The pull request. Untrusted data in the prompt, like the feedback it fetches."},
			{Name: "plan", Type: "fix_plan", Description: "The plan it was built from. Untrusted data: a model wrote it from the issue, so the prompt fences it."},
			{Name: "request", Type: "event", Description: "What started the round: a pull.feedback event (the items it counted) or a command that asked for a change, answered with the rest. Untrusted data: its text is fenced in the prompt."},
			{Name: "answered", Type: "list<string>", MaxItems: 1000, MaxLength: 40, Description: "Feedback items answered already: fix.push_and_reply's answered."},
			workflow.InstructionsInput("the code"),
			workflow.ProtectedPathsInput(),
			workflow.MaxChangedFilesInput(),
		},
		Outputs: []workflow.Output{
			{Name: "changes", Type: "changes", Description: "The changed files, missing when nothing changed."},
			{Name: "replies", Type: "fix_replies", Description: "One answer per feedback item."},
		}}}
}
