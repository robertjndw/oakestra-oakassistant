package features

import (
	"context"
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
)

// Shared by the issue features (issue_triage, bug_enrichment).

// IssueContext is what Prepare of an issue feature reads from the forge:
// the issue, its conversation without the bot's own comments (the model
// should judge the report, not earlier bot output) and the default branch
// head the checkout is pinned to.
type IssueContext struct {
	Issue    forge.Issue
	Comments []jobapi.Comment
	Branch   forge.Branch
}

// ReadIssue gathers the IssueContext of issue number. A closed issue is a
// SkipError unless dryRun, because a person asked for that dry run.
func ReadIssue(ctx context.Context, fg forge.Forge, repo forge.Repo, number int, dryRun bool) (IssueContext, error) {
	is, err := fg.GetIssue(ctx, repo, number)
	if err != nil {
		return IssueContext{}, err
	}
	if !dryRun && is.State != forge.StateOpen {
		return IssueContext{}, Skip("The issue was closed before the job started.")
	}
	self, err := fg.Self(ctx)
	if err != nil {
		return IssueContext{}, err
	}
	cs, err := fg.ListSubjectComments(ctx, repo, forge.IssueSubject(number))
	if err != nil {
		return IssueContext{}, err
	}
	out := IssueContext{Issue: is, Comments: []jobapi.Comment{}}
	for _, c := range cs {
		if strings.EqualFold(c.Author.Login, self.Login) {
			continue
		}
		out.Comments = append(out.Comments, jobapi.Comment{Author: c.Author.Login, Body: c.Body, CreatedAt: c.CreatedAt})
	}
	if out.Branch, err = fg.DefaultBranch(ctx, repo); err != nil {
		return IssueContext{}, err
	}
	return out, nil
}

// Subject is the spec subject of the issue.
func (c IssueContext) Subject() jobapi.Subject {
	is := c.Issue
	return jobapi.Subject{Kind: jobapi.SubjectIssue, Number: is.Number, Title: is.Title, Body: is.Body,
		Author: is.Author.Login, URL: is.URL, Labels: is.Labels}
}

// Refs pin the checkout to the default branch head as it is now, so the
// job looks at one commit even if the branch moves while it runs.
func (c IssueContext) Refs() jobapi.Repo {
	return jobapi.Repo{HeadSHA: c.Branch.SHA, HeadRef: c.Branch.Name, DefaultRef: c.Branch.Name, DefaultSHA: c.Branch.SHA}
}

// IssueEligible reports whether an issue event may start an automatic job:
// an open issue (never a pull request) that the bot did not open itself.
func IssueEligible(ctx context.Context, fg forge.Forge, ev forge.Event) (bool, error) {
	is := ev.Issue
	if is == nil || ev.Subject.Pull || is.State != forge.StateOpen {
		return false, nil
	}
	self, err := fg.Self(ctx)
	if err != nil {
		return false, err
	}
	return !strings.EqualFold(self.Login, is.Author.Login), nil
}

// IssueCommand returns the command comment of ev when it is name, on an
// issue, from someone allowed to run commands; it adds the "eyes"
// reaction so the author sees it was picked up. The issue is returned
// fresh from the forge; a closed issue yields false.
func IssueCommand(ctx context.Context, fg forge.Forge, repo forge.Repo, ev forge.Event, trigger, name string) (forge.Issue, bool, error) {
	c := ev.Comment
	if ev.Kind != forge.EventCommentCreated || c == nil || ev.Subject.Pull {
		return forge.Issue{}, false, nil
	}
	cmd, ok := forge.ParseCommandFor(c.Body, trigger, fg.Handle())
	if !ok || cmd.Name != name {
		return forge.Issue{}, false, nil
	}
	allowed, err := forge.CanCommand(ctx, fg, repo, *c)
	if err != nil || !allowed {
		return forge.Issue{}, false, err
	}
	is, err := fg.GetIssue(ctx, repo, ev.Subject.Number)
	if err != nil || is.State != forge.StateOpen {
		return forge.Issue{}, false, err
	}
	if fg.Capabilities().Reactions {
		// Only a courtesy; the job is queued whether or not it lands.
		_ = fg.AddReaction(ctx, repo, forge.ReactionTarget{Subject: ev.Subject, CommentID: c.ID}, forge.ReactionEyes)
	}
	return is, true, nil
}

// IssueTrigger is the trigger of a job on is.
func IssueTrigger(is forge.Issue, key string, manual bool) Trigger {
	return Trigger{Subject: forge.IssueSubject(is.Number), Key: key, Title: is.Title, URL: is.URL, Manual: manual}
}

// LabelSet maps lower-cased label names to the repository's spelling.
// Forges compare label names case-insensitively.
func LabelSet(labels []forge.Label) map[string]string {
	out := make(map[string]string, len(labels))
	for _, l := range labels {
		out[strings.ToLower(strings.TrimSpace(l.Name))] = l.Name
	}
	return out
}

// HasLabel reports whether names contains label, ignoring case.
func HasLabel(names []string, label string) bool {
	for _, n := range names {
		if strings.EqualFold(strings.TrimSpace(n), strings.TrimSpace(label)) {
			return true
		}
	}
	return false
}
