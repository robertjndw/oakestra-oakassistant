package triage

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
	"github.com/robertjndw/oakestra-oakassistant/internal/triageplan"
)

// CheckOutcome implements steps.OutcomeChecker. It only reads the forge: the
// issue, its label changes, the label list and the comments, and compares them
// with what the steps that took the triage's outputs wrote (Done.Writes). One
// check covers the labels, assignee, issue type and duplicates of the one
// triage, however many steps wrote them, and its answer has the shape the
// issue_triage feature stored.
func (*Triage) CheckOutcome(ctx context.Context, env steps.Env, done steps.Done) (json.RawMessage, error) {
	res, err := decodeResult(done.Outputs["result"])
	if err != nil {
		return nil, err
	}
	if env.Item.Subject.Pull {
		return nil, fmt.Errorf("triage: outcome of a pull request: %w", forge.ErrNotFound)
	}
	w := triageplan.Written{NoComment: true}
	published := done.FinishedAt
	for _, wr := range done.Writes {
		if wr.FinishedAt.After(published) {
			published = wr.FinishedAt
		}
		if wr.Preview == nil {
			continue
		}
		switch wr.Uses {
		case "forge.comment":
			w.NoComment = false
		case "forge.add_labels":
			w.Labels = append(w.Labels, wr.Preview.Labels...)
		case "forge.assign":
			w.Assignees = append(w.Assignees, wr.Preview.Assignees...)
		case "forge.set_issue_type":
			if wr.Preview.IssueType != "" {
				w.IssueType = wr.Preview.IssueType
			}
		}
	}
	w.Labels = slices.Compact(w.Labels)
	fg, repo, n := env.Forge, env.Repository, env.Item.Subject.Number
	is, err := fg.GetIssue(ctx, repo.Repo, n)
	if err != nil {
		return nil, err
	}
	events, err := fg.IssueLabelEvents(ctx, repo.Repo, n)
	if err != nil {
		return nil, err
	}
	labels, err := fg.ListLabels(ctx, repo.Repo)
	if err != nil {
		return nil, err
	}
	self, err := fg.Self(ctx)
	if err != nil {
		return nil, err
	}
	comments, err := fg.ListSubjectComments(ctx, repo.Repo, forge.IssueSubject(n))
	if err != nil {
		return nil, err
	}
	mode := "suggest"
	if applying(env.Inputs) {
		mode = "apply"
	}
	o := triageplan.OutcomeOf(res, w, is, events, labels, comments, self.Login,
		triageplan.Check{Mode: mode, PublishedAt: published, Options: options(env.Inputs)})
	return json.Marshal(o)
}

// SummarizeOutcomes implements steps.OutcomeChecker.
func (*Triage) SummarizeOutcomes(outcomes []json.RawMessage) (json.RawMessage, error) {
	return triageplan.SummarizeOutcomes(outcomes)
}
