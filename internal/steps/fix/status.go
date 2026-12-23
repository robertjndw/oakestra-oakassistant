package fix

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"

	"github.com/robertjndw/oakestra-oakassistant/internal/fixplan"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/safetext"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
)

// PostStatus is the action step type fix.post_status: it replaces the last
// line of the plan comment with where the run stands.
type PostStatus struct{}

var _ steps.ActionStep = (*PostStatus)(nil)

type statusClaim struct {
	Line string `json:"line"`
}

// blockedPrefix starts the reason of a plan the model could not implement,
// which the status quotes whole; other reasons are a job's or a step's error
// and are cut to their first sentence.
const blockedPrefix = "The plan could not be implemented as written: "

// Values of fix.post_status's status input.
const (
	StatusBuilding  = "building"
	StatusApproved  = "approved"
	StatusOpened    = "opened"
	StatusPullEnded = "pull_ended"
	StatusRunEnded  = "run_ended"
)

// quietOutcomes end a run without a status: the issue was closed, the plan
// comment was deleted while the run waited on it, or the run was replaced
// or its workflow deleted. The comment keeps the line it has.
var quietOutcomes = []string{"issue_closed", "comment_deleted", "replaced", "deleted"}

// quiet is a status that has nothing to say, with the note saying why: the
// comment keeps its line.
type quiet string

func (q quiet) Error() string { return string(q) }

// line is the status line for the step's inputs; planned says whether the
// comment shows a plan now.
func (s *PostStatus) line(ctx context.Context, env steps.Env, planned bool) (string, error) {
	pull := 0
	if m, ok := env.Inputs["pull"].(map[string]any); ok {
		pull = steps.WholeIntInput(m, "number", 0)
	}
	switch status := steps.StringInput(env.Inputs, "status"); status {
	case StatusBuilding:
		return fixplan.StatusBuilding(), nil
	case StatusApproved:
		return fixplan.StatusApproved(steps.StringInput(env.Inputs, "by")), nil
	case StatusOpened:
		return fixplan.StatusOpened(pull), nil
	case StatusPullEnded:
		return s.pullEnded(ctx, env, pull)
	case StatusRunEnded:
		return s.runEnded(env, pull, planned)
	default:
		return "", steps.Fail("The status to write must be building, approved, opened, pull_ended or run_ended.", nil)
	}
}

// pullEnded reads how the pull request ended from the pull request itself,
// so the line is right whichever event or wait noticed it. A pull request
// that is gone counts as closed.
func (s *PostStatus) pullEnded(ctx context.Context, env steps.Env, pull int) (string, error) {
	if pull <= 0 {
		return "", steps.Fail("The pull request whose end to write is missing.", nil)
	}
	pr, err := env.Forge.GetPull(ctx, env.Repository.Repo, pull)
	switch {
	case errors.Is(err, forge.ErrNotFound):
		return fixplan.StatusClosed(pull), nil
	case err != nil:
		return "", err
	case pr.Merged:
		return fixplan.StatusMerged(pull), nil
	case pr.State == forge.StateOpen:
		return "", quiet("The pull request is still open, so the status was left as it is.")
	}
	return fixplan.StatusClosed(pull), nil
}

// runEnded works out the line of a run that ended from how it ended (run
// in finally) and what exists: whether it has a pull request, and the step
// type, never the id, of the step it ended at. A run that ended at the plan
// or its comment has no plan; one that ended after that, short of a pull
// request, has no pull request; a wait that failed or was cancelled leaves
// the comment's line, as do a done run and one with a pull request, whose
// own statuses said how it went.
func (s *PostStatus) runEnded(env steps.Env, pull int, planned bool) (string, error) {
	run, ok := env.Data["run"].(map[string]any)
	if !ok {
		return "", steps.Fail("The run_ended status only works in finally, once the run has ended.", nil)
	}
	state, outcome, uses := steps.StringInput(run, "state"), steps.StringInput(run, "outcome"), steps.StringInput(run, "uses")
	if outcome == "stopped" {
		by := ""
		if ev, ok := run["event"].(map[string]any); ok {
			by = steps.StringInput(ev, "author")
		}
		return fixplan.StatusStopped(by, pull), nil
	}
	reason := strings.TrimSpace(steps.StringInput(run, "reason"))
	why := fixplan.EndReason(reason)
	if strings.HasPrefix(reason, blockedPrefix) {
		why = safetext.SafeText(safetext.OneLine(reason))
	}
	switch {
	case state == "done" || pull > 0 || slices.Contains(quietOutcomes, outcome):
		return "", quiet("The run ended without anything for the plan comment to add.")
	case outcome == "timeout":
		return fixplan.StatusExpired(steps.WholeIntInput(env.Inputs, "days", 14)), nil
	case uses == PlanStep || uses == PostPlanStep:
		return fixplan.StatusNoPlan(why, planned), nil
	case uses == "" && (outcome == "failed" || outcome == "cancelled"):
		return "", quiet("The run ended while it waited, so the plan comment keeps its line.")
	}
	return fixplan.StatusFailed(why), nil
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
	return setStatus(ctx, env, claim, steps.StringInput(env.Inputs, "posted") != "", func(planned bool) (string, error) { return s.line(ctx, env, planned) })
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
	if q, ok := errors.AsType[quiet](err); ok {
		return steps.Result{Note: string(q)}, nil
	}
	if err != nil {
		return steps.Result{}, err
	}
	switch {
	case !found && posted && env.Run.DryRun:
		return steps.Result{Preview: &steps.Preview{Kind: "plan", Body: line},
			Note: "Dry run: the plan comment was not posted, so only its status line is shown."}, nil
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

// PostStatusBlock is the catalog entry and implementation of the step type fix.post_status.
func PostStatusBlock() steps.Block {
	return steps.Block{Impl: &PostStatus{}, Type: workflow.StepType{ID: PostStatusStep, Kind: workflow.KindAction,
		Title: "Post status", Category: workflow.CategoryFix, Icon: "list-checks", Needs: workflow.NeedsItem, Writes: true,
		Description: "Replaces the last line of the plan comment with where the run stands.",
		Inputs: []workflow.Input{
			{Name: "status", Type: workflow.TypeString, Literal: true, Required: true,
				Enum: []string{StatusBuilding, StatusApproved, StatusOpened, StatusPullEnded, StatusRunEnded},
				Description: "Which status line to write: building (no approval was needed), approved and opened while the run goes on; pull_ended once the pull request " +
					"was merged or closed, read from the pull request; run_ended in finally, worked out from how the run ended " +
					"(stopped, no plan, no pull request, expired, or nothing to add)."},
			{Name: "by", Type: workflow.TypeLogin, Description: "Who approved, for approved."},
			{Name: "pull", Type: workflow.OnPull, Description: "The run's pull request, when it has one."},
			{Name: "days", Type: workflow.TypeInteger, Literal: true, Min: workflow.Bound(1), Max: workflow.Bound(90), Default: int64(14), Description: "How long the plan waited for an approval, for an expired run."},
			{Name: "posted", Type: workflow.TypeString, Description: "The state of the step that posts the plan comment (steps.<id>.state). Once it ran, a status only edits that comment and never posts it again, so a comment somebody deleted stays deleted."},
		},
		Outputs: []workflow.Output{}}}
}
