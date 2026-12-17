package createissue

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/fixplan"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/safetext"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// Step is the id of the step type.
const Step = "forge.create_issue"

// MaxTitle bounds an issue's title.
const MaxTitle = 256

// MaxLabels bounds the labels input.
const MaxLabels = 20

// CreateIssue is the action step type forge.create_issue.
type CreateIssue struct{}

var _ steps.ActionStep = CreateIssue{}

// issueClaim is saved before the issue is opened: the marker finds the
// issue again, so a retry after a crash returns it instead of opening a
// second one, and a stopped run opens none.
type issueClaim struct {
	Marker string `json:"marker"`
}

// Run implements steps.ActionStep.
func (CreateIssue) Run(ctx context.Context, env steps.Env, claim *steps.Claim) (steps.Result, error) {
	repo, fg := env.Target, env.TargetForge
	if repo.ID == "" || fg == nil {
		return steps.Result{}, steps.Fail("The step has no repository to open the issue in; name one under repository.", nil)
	}
	ref, _ := env.Inputs["repository"].(string)
	if ref == "" {
		ref = env.RepositoryRef
	}
	title, _ := env.Inputs["title"].(string)
	body, _ := env.Inputs["body"].(string)
	if p := env.Provenance["title"]; p != steps.ProvRendered && p != steps.ProvAuthored {
		title = safetext.SafeText(title)
	}
	if p := env.Provenance["body"]; p != steps.ProvRendered && p != steps.ProvAuthored {
		body = safetext.SafeText(body)
	}
	// Whatever the provenance, issue text never carries an HTML comment:
	// the marker line is the one hidden line, and it is the server's.
	title = safetext.NoMarkers(strings.TrimSpace(safetext.ClipText(safetext.OneLine(title), MaxTitle)))
	body = safetext.CapComment(safetext.NoMarkers(body), fg.Capabilities())
	if title == "" {
		return steps.Result{}, steps.Fail("The issue has no title.", nil)
	}
	labels, notes, err := fixplan.RepoLabels(ctx, fg, repo.Repo, stringList(env.Inputs["labels"]))
	if err != nil {
		return steps.Result{}, err
	}
	marker := steps.CreatedMarker(env.Run.ID, env.Step.Path, env.Step.Iteration)
	pv := steps.Preview{Kind: "issue", Title: title, Body: body, Labels: labels, Notes: notes}
	if env.Run.DryRun {
		pv.Notes = append(pv.Notes, "Dry run: the issue was not opened.")
		return steps.Result{Preview: &pv, Note: "Dry run: the issue is only shown, nothing was opened."}, nil
	}
	var cl issueClaim
	if _, err := claim.Load(&cl); err != nil {
		return steps.Result{}, err
	}
	if cl.Marker != marker {
		if err := claim.Save(ctx, issueClaim{Marker: marker}); err != nil {
			return steps.Result{}, err
		}
	}
	is, err := fg.CreateIssue(ctx, repo.Repo, forge.NewIssue{Title: title, Body: body, Labels: labels, Marker: marker})
	switch {
	case errors.Is(err, forge.ErrForbidden):
		return steps.Result{}, steps.Fail(fmt.Sprintf("The forge refused to open an issue in %s: it has no issues, or the connection may not open them.", ref), err)
	case errors.Is(err, forge.ErrInvalid):
		return steps.Result{}, steps.Fail("The forge refused the issue's title or text.", err)
	case err != nil:
		return steps.Result{}, err
	}
	pv.Posted, pv.URL = true, is.URL
	me, _ := fg.Self(ctx)
	note := fmt.Sprintf("Opened the issue #%d.", is.Number)
	if len(notes) > 0 {
		note += " " + strings.Join(notes, " ")
	}
	return steps.Result{
		Outputs: map[string]any{
			"issue": map[string]any{
				"kind": "issue", "number": int64(is.Number), "title": is.Title, "body": is.Body, "url": is.URL,
				"state": string(is.State), "author": is.Author.Login,
				"by_assistant": me.Login != "" && strings.EqualFold(is.Author.Login, me.Login),
				"labels":       anyList(is.Labels), "assignees": anyList(is.Assignees), "repository": ref,
			},
			"number": int64(is.Number),
			"url":    is.URL,
		},
		Preview: &pv,
		Note:    clip(note, 480),
	}, nil
}

func stringList(v any) []string {
	l, _ := v.([]any)
	out := make([]string, 0, len(l))
	for _, x := range l {
		if s, ok := x.(string); ok && strings.TrimSpace(s) != "" {
			out = append(out, s)
		}
	}
	return out
}

func anyList(in []string) []any {
	out := make([]any, 0, len(in))
	for _, s := range in {
		out = append(out, s)
	}
	return out
}

func clip(s string, n int) string { return safetext.ClipText(s, n) }

// Block is the catalog entry and implementation of forge.create_issue.
func Block() steps.Block {
	return steps.Block{Impl: CreateIssue{}, Type: workflow.StepType{ID: Step, Kind: workflow.KindAction,
		Title: "Open an issue", Category: workflow.CategoryRepository, Icon: "circle-plus", Needs: workflow.NeedsRepository, Writes: true, Changes: true,
		Description: "Opens an issue. Mentions in the text never notify anyone, labels the repository does not have are left out, " +
			"and a retry after a crash finds the issue it opened instead of opening another. An issue a run opened never starts " +
			"that run's workflow again.",
		Inputs: []workflow.Input{
			{Name: "repository", Type: workflow.TypeRepository, Literal: true,
				Description: "Where to open it, as connection:owner/name; the run's repository when left out."},
			{Name: "title", Type: workflow.TypeString, Required: true, MaxLength: MaxTitle, Description: "The title."},
			{Name: "body", Type: workflow.TypeString, MaxLength: workflow.MaxCommentLength, Description: "The description."},
			{Name: "labels", Type: "list<string>", Format: workflow.FormatLabel, MaxItems: MaxLabels,
				Description: "Labels to set; only those the repository has."},
		},
		Outputs: []workflow.Output{
			{Name: "issue", Type: workflow.OnIssue, Description: "The issue."},
			{Name: "number", Type: workflow.TypeInteger, Description: "Its number."},
			{Name: "url", Type: workflow.TypeString, Description: "Link to it."},
		}}}
}
