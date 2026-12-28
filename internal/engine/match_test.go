package engine

import (
	"context"
	"errors"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

func TestMatchesItemAuthor(t *testing.T) {
	m := workflow.Match{Event: workflow.EventCommentCreated, By: workflow.ByItemAuthor}
	opener := func(login string, err error) func(context.Context) (string, error) {
		return func(context.Context) (string, error) { return login, err }
	}
	down := errors.New("down")
	for name, c := range map[string]struct {
		author string
		opener func(context.Context) (string, error)
		want   bool
		err    error
	}{
		"the opener, without write access": {"Alice", opener("alice", nil), true, nil},
		"someone else":                     {"maint", opener("alice", nil), false, nil},
		"nobody can say":                   {"alice", nil, false, nil},
		"no author on either side":         {"", opener("", nil), false, nil},
		"the forge is down":                {"alice", opener("", down), false, down},
	} {
		in := &incoming{names: []string{workflow.EventCommentCreated}, repoID: "r", subject: forge.IssueSubject(1), author: c.author, itemAuthor: c.opener}
		got, err := matches(t.Context(), m, in, &place{"r", forge.IssueSubject(1)}, nil)
		if got != c.want || !errors.Is(err, c.err) {
			t.Errorf("%s: %v, %v", name, got, err)
		}
	}
}

// TestWaitForTheReporter ends a wait only with the comment of whoever opened
// the issue, not with the maintainer's question.
func TestWaitForTheReporter(t *testing.T) {
	h := newHarness(t)
	d, err := workflow.DecodeYAML([]byte(`name: Reporter
triggers: [{repository: {repositories: [], events: [{event: issue.opened}]}}]
steps:
  - {id: answer, wait: {for: {commented: [{event: comment.created, by: item_author}]}, timeout: 7d}}
`))
	if err != nil {
		t.Fatal(err)
	}
	h.save(d)
	is := h.issue("alice", "Crash", "It crashes.")
	h.handle(forge.Event{Kind: forge.EventIssueOpened, Subject: forge.IssueSubject(is.Number), Issue: &is})
	h.settle()
	id := h.only().ID
	h.handle(h.command(forge.IssueSubject(is.Number), "maint", "Which version do you use?"))
	h.settle()
	h.wantRun(id, StateWaiting, "")
	h.handle(h.command(forge.IssueSubject(is.Number), "alice", "Version 2."))
	h.settle()
	h.wantRun(id, StateDone, "done")
}
