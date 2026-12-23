package forgeact

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// labelsOf reads the labels an item has now.
func labelsOf(ctx context.Context, env steps.Env, s forge.Subject) ([]string, error) {
	if s.Pull {
		p, err := env.Forge.GetPull(ctx, env.Repository.Repo, s.Number)
		return p.Labels, err
	}
	is, err := env.Forge.GetIssue(ctx, env.Repository.Repo, s.Number)
	return is.Labels, err
}

// assigneesOf reads who is assigned to an item now.
func assigneesOf(ctx context.Context, env steps.Env, s forge.Subject) ([]string, error) {
	if s.Pull {
		p, err := env.Forge.GetPull(ctx, env.Repository.Repo, s.Number)
		return p.Assignees, err
	}
	is, err := env.Forge.GetIssue(ctx, env.Repository.Repo, s.Number)
	return is.Assignees, err
}

// itemSelf is who counts as the assistant: its account and its handle.
func itemSelf(fg forge.Forge, me forge.User) []string { return []string{me.Login, fg.Handle()} }

func isSelf(self []string, login string) bool {
	return login != "" && slices.ContainsFunc(self, func(s string) bool { return strings.EqualFold(s, login) })
}

// issueData is an issue as the catalog type issue, as the engine builds the
// run's own item.
func issueData(is forge.Issue, ref string, self []string) map[string]any {
	return map[string]any{
		"kind": workflow.OnIssue, "number": int64(is.Number), "title": is.Title, "body": is.Body, "url": is.URL,
		"state": string(is.State), "author": is.Author.Login, "by_assistant": isSelf(self, is.Author.Login),
		"labels": steps.AnyList(is.Labels), "assignees": steps.AnyList(is.Assignees), "repository": ref,
	}
}

// pullData is a pull request as the catalog type pull.
func pullData(p forge.PullRequest, ref string, self []string) map[string]any {
	return map[string]any{
		"kind": workflow.OnPull, "number": int64(p.Number), "title": p.Title, "body": p.Body, "url": p.URL,
		"state": string(p.State), "author": p.Author.Login, "by_assistant": isSelf(self, p.Author.Login),
		"labels": steps.AnyList(p.Labels), "assignees": steps.AnyList(p.Assignees), "repository": ref,
		"draft": p.Draft, "merged": p.Merged, "fork": p.IsFork, "head_sha": p.HeadSHA, "head_ref": p.HeadRef, "base_ref": p.BaseRef,
	}
}

// GetItem is the action step type forge.get_item: it reads an issue or
// pull request as it is now. The run's own item is never refreshed, so that
// a run replays the same way.
type GetItem struct{}

var _ steps.ActionStep = GetItem{}

// Run implements steps.ActionStep.
func (GetItem) Run(ctx context.Context, env steps.Env, _ *steps.Claim) (steps.Result, error) {
	s, err := target(env)
	if err != nil {
		return steps.Result{}, err
	}
	fg, repo := env.Forge, env.Repository.Repo
	me, err := fg.Self(ctx)
	if err != nil {
		return steps.Result{}, err
	}
	var data map[string]any
	word := "issue"
	if s.Pull {
		word = "pull request"
		var p forge.PullRequest
		if p, err = fg.GetPull(ctx, repo, s.Number); err == nil {
			data = pullData(p, env.RepositoryRef, itemSelf(fg, me))
		}
	} else {
		var is forge.Issue
		if is, err = fg.GetIssue(ctx, repo, s.Number); err == nil {
			data = issueData(is, env.RepositoryRef, itemSelf(fg, me))
		}
	}
	if errors.Is(err, forge.ErrNotFound) {
		return steps.Result{}, steps.Skip("The %s #%d no longer exists.", word, s.Number)
	}
	if err != nil {
		return steps.Result{}, err
	}
	return steps.Result{Outputs: map[string]any{"item": data},
		Note: fmt.Sprintf("Read the %s #%d; it is %s.", word, s.Number, data["state"])}, nil
}

// GetItemBlock is the catalog entry and implementation of forge.get_item.
func GetItemBlock() steps.Block {
	return steps.Block{Impl: GetItem{}, Type: workflow.StepType{ID: GetItemStep, Kind: workflow.KindAction,
		Title: "Read item again", Category: workflow.CategoryRepository, Icon: "refresh-cw", Needs: workflow.NeedsItem, Reads: true,
		Description: "Reads the issue or pull request as it is now. The run's own item is only read at the start, so use this after a delay " +
			"or a wait to check whether it is still open or who is assigned. It writes nothing. If the item was deleted, this step and those that need it are skipped.",
		Inputs: []workflow.Input{
			{Name: "on", Type: "item", Description: "The issue or pull request to read; the run's item when left out."},
		},
		Outputs: []workflow.Output{
			{Name: "item", Type: "item", Description: "The issue or pull request as it is when the step runs."},
		}}}
}
