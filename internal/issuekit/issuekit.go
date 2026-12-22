package issuekit

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
	"github.com/robertjndw/oakestra-oakassistant/internal/kit"
)

// IssueContext is what Prepare of an issue job reads from the forge: the
// issue, its conversation without the bot's own comments (the model should
// judge the report, not earlier bot output) and the default branch head the
// checkout is pinned to.
type IssueContext struct {
	Issue    forge.Issue
	Comments []jobapi.Comment
	Branch   forge.Branch
}

// ErrClosed is what ReadIssue answers for a closed issue; callers turn it
// into the skip of their own kind.
var ErrClosed = errors.New("the issue was closed before the job started")

// ClosedSentence is the plain sentence both callers show for ErrClosed.
const ClosedSentence = "The issue was closed before the job started."

// ReadIssue gathers the IssueContext of issue number. A closed issue is
// ErrClosed unless dryRun, because a person asked for that dry run.
func ReadIssue(ctx context.Context, fg forge.Forge, repo forge.Repo, number int, dryRun bool) (IssueContext, error) {
	is, err := fg.GetIssue(ctx, repo, number)
	if err != nil {
		return IssueContext{}, err
	}
	if !dryRun && is.State != forge.StateOpen {
		return IssueContext{}, ErrClosed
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

// ValidLabelName reports whether l can name a forge label: not blank, at
// most kit.MaxLabelLen bytes and free of control characters.
func ValidLabelName(l string) bool {
	return strings.TrimSpace(l) != "" && len(l) <= kit.MaxLabelLen &&
		!strings.ContainsFunc(l, func(r rune) bool { return r < 0x20 || r == 0x7f })
}

// HasBotComment reports whether the bot already left a comment carrying
// marker on s.
func HasBotComment(ctx context.Context, fg forge.Forge, repo forge.Repo, s forge.Subject, marker string) (bool, error) {
	self, err := fg.Self(ctx)
	if err != nil {
		return false, err
	}
	cs, err := fg.ListSubjectComments(ctx, repo, s)
	if err != nil {
		return false, err
	}
	for _, c := range cs {
		if strings.EqualFold(c.Author.Login, self.Login) && forge.HasMarker(c.Body, marker) {
			return true, nil
		}
	}
	return false, nil
}

// DecodeResult decodes a job result strictly. The result schema forbids
// extra fields, so one here means the result did not come through the
// validated path. what names the result in errors ("the review result").
func DecodeResult[T any](raw json.RawMessage, what string) (T, error) {
	var r T
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&r); err != nil {
		return r, fmt.Errorf("%s cannot be read: %w", what, err)
	}
	if dec.More() {
		return r, fmt.Errorf("%s has data after the JSON object", what)
	}
	return r, nil
}

// DecodeValue is DecodeResult for a step input or output that is already
// decoded, as maps or as a typed value.
func DecodeValue[T any](v any, what string) (T, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		var zero T
		return zero, err
	}
	return DecodeResult[T](raw, what)
}
