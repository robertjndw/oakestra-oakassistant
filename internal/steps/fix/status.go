package fix

import (
	"context"
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"

	"github.com/robertjndw/oakestra-oakassistant/internal/fixplan"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/safetext"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
)

// PostStatus is the action step type fix.post_status: it replaces the last
// line of the plan comment with where the run stands, in today's words.
type PostStatus struct{ Trigger string }

var _ steps.ActionStep = (*PostStatus)(nil)

type statusClaim struct {
	Line string `json:"line"`
}

// blockedPrefix starts the reason of a plan the model could not implement,
// which the status quotes whole; other reasons are a job's or a step's error
// and are cut to their first sentence.
const blockedPrefix = "The plan could not be implemented as written: "

// line is the status line for the step's inputs; planned says whether the
// comment shows a plan now.
func (s *PostStatus) line(env steps.Env, planned bool) (string, error) {
	pull := 0
	if m, ok := env.Inputs["pull"].(map[string]any); ok {
		pull = intIn(m, "number", 0)
	}
	by := strIn(env.Inputs, "by")
	reason := strings.TrimSpace(strIn(env.Inputs, "reason"))
	why := fixplan.EndReason(reason)
	if strings.HasPrefix(reason, blockedPrefix) {
		why = safetext.SafeText(safetext.OneLine(reason))
	}
	switch status := strIn(env.Inputs, "status"); status {
	case "approved":
		return fixplan.StatusApproved(by), nil
	case "opened":
		return fixplan.StatusOpened(pull), nil
	case "merged":
		return fixplan.StatusMerged(pull), nil
	case "closed":
		return fixplan.StatusClosed(s.Trigger, pull), nil
	case "stopped":
		return fixplan.StatusStopped(s.Trigger, by, pull), nil
	case "expired":
		return fixplan.StatusExpired(s.Trigger, intIn(env.Inputs, "days", 14)), nil
	case "no_plan":
		return fixplan.StatusNoPlan(s.Trigger, why, planned), nil
	case "no_pull":
		return fixplan.StatusFailed(s.Trigger, why), nil
	default:
		return "", steps.Fail("The status to write is not one fix_issue knows.", nil)
	}
}

// Run implements steps.ActionStep. The plan comment is the run's record
// on the forge: the status only edits the line under the plan. Once the
// step that posts the plan ran (posted), a comment that is gone was
// deleted by someone, and no status posts it again. A line that only says
// where a live run stands never replaces one that ended a run.
func (s *PostStatus) Run(ctx context.Context, env steps.Env, claim *steps.Claim) (steps.Result, error) {
	if env.Item.Subject.Pull {
		return steps.Result{}, steps.Skip(skipNotIssue)
	}
	return setStatus(ctx, env, claim, strIn(env.Inputs, "posted") != "", func(planned bool) (string, error) { return s.line(env, planned) })
}

// setStatus writes the line render gives into the plan comment of the
// run's issue.
func setStatus(ctx context.Context, env steps.Env, claim *steps.Claim, posted bool, render func(planned bool) (string, error)) (steps.Result, error) {
	fg, repo, issue := env.Forge, env.Repository.Repo, env.Item.Subject.Number
	c, found, err := planComment(ctx, fg, repo, issue)
	if err != nil {
		return steps.Result{}, err
	}
	var body string
	planned := false
	if found {
		_, planned = fixplan.WithStatus(c.Body, "")
	}
	line, err := render(planned)
	if err != nil {
		return steps.Result{}, err
	}
	switch {
	case !found && posted:
		return steps.Result{Note: "The plan comment was deleted, so the status was not posted again."}, nil
	case !found:
		body = fixplan.StatusComment(nil, line)
	default:
		current := fixplan.LastLine(c.Body)
		if !fixplan.Final(line) && fixplan.Final(current) {
			return steps.Result{Note: "The plan comment says the run ended already; the status was left as it is."}, nil
		}
		if b, ok := fixplan.WithStatus(c.Body, line); ok {
			body = b
		} else {
			body = fixplan.StatusComment(nil, line)
		}
	}
	body = safetext.CapComment(body, fg.Capabilities())
	pv := steps.Preview{Kind: "plan", Body: body}
	if found && strings.TrimSpace(forge.WithMarker(fixplan.Marker, body)) == strings.TrimSpace(c.Body) {
		pv.AlreadyPosted, pv.URL = true, c.URL
		return steps.Result{Preview: &pv}, nil
	}
	if env.Run.DryRun {
		return steps.Result{Preview: &pv, Note: "Dry run: rendered the status, nothing was posted."}, nil
	}
	if err := claim.Save(ctx, statusClaim{Line: line}); err != nil {
		return steps.Result{}, err
	}
	out, err := fg.UpsertComment(ctx, repo, forge.IssueSubject(issue), fixplan.Marker, body)
	if err != nil {
		return steps.Result{}, err
	}
	pv.Posted, pv.URL = true, out.URL
	return steps.Result{Preview: &pv}, nil
}

// PostStatusBlock is the catalog entry and implementation of the step type fix.post_status. trigger starts comment commands in what it writes (forge.DefaultTrigger when empty).
func PostStatusBlock(trigger string) steps.Block {
	return steps.Block{Impl: &PostStatus{Trigger: trigger}, Type: workflow.StepType{ID: PostStatusStep, Kind: workflow.KindAction,
		Title: "Post status", Category: workflow.CategoryFix, Icon: "list-checks", Needs: workflow.NeedsItem, Writes: true,
		Description: "Replaces the last line of the plan comment with where the run stands.",
		Inputs: []workflow.Input{
			{Name: "status", Type: workflow.TypeString, Literal: true, Required: true,
				Enum:        []string{"approved", "opened", "merged", "closed", "stopped", "expired", "no_plan", "no_pull"},
				Description: "Which status line to write."},
			{Name: "by", Type: workflow.TypeLogin, Description: "Who approved or stopped."},
			{Name: "pull", Type: workflow.OnPull, Description: "The run's pull request, when it has one."},
			{Name: "reason", Type: workflow.TypeString, MaxLength: 1000, Description: "A plain sentence saying why, for no_plan and no_pull."},
			{Name: "days", Type: workflow.TypeInteger, Literal: true, Min: workflow.Bound(1), Max: workflow.Bound(90), Default: int64(14), Description: "How long the plan waited, for expired."},
			{Name: "posted", Type: workflow.TypeString, Description: "The state of the step that posts the plan comment (steps.<id>.state). Once it ran, a status only edits that comment and never posts it again, so a comment somebody deleted stays deleted."},
		},
		Outputs: []workflow.Output{}}}
}
