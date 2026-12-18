package forgetest

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
)

// The subtests behind fixing issues: branches, commits, pull requests the
// bot opens, reviewers, reactions with their authors and review feedback.

const contractBranch = "oakassistant/contract"

func needCaps(t *testing.T, f forge.Forge, commits, reactionUsers, reviewReplies bool) {
	t.Helper()
	c := f.Capabilities()
	switch {
	case commits && !c.Commits:
		t.Skip("the forge does not report Commits")
	case reactionUsers && !c.ReactionUsers:
		t.Skip("the forge does not report ReactionUsers")
	case reviewReplies && !c.ReviewReplies:
		t.Skip("the forge does not report ReviewReplies")
	}
}

func defaultBranch(t *testing.T, e Env) forge.Branch {
	t.Helper()
	def, err := e.Forge().DefaultBranch(t.Context(), e.Repo())
	if err != nil {
		t.Fatalf("DefaultBranch: %v", err)
	}
	return def
}

func branchHead(t *testing.T, e Env, name string) string {
	t.Helper()
	b, err := e.Forge().GetBranch(t.Context(), e.Repo(), name)
	if err != nil {
		t.Fatalf("GetBranch(%s): %v", name, err)
	}
	return b.SHA
}

func contractGetBranch(t *testing.T, e Env) {
	ctx, f, repo := t.Context(), e.Forge(), e.Repo()
	def := defaultBranch(t, e)
	b, err := f.GetBranch(ctx, repo, def.Name)
	if err != nil {
		t.Fatalf("GetBranch of the default branch: %v", err)
	}
	if b != def {
		t.Errorf("GetBranch = %+v, want %+v as DefaultBranch says", b, def)
	}
	if _, err := f.GetBranch(ctx, repo, "no-such-branch"); !errors.Is(err, forge.ErrNotFound) {
		t.Errorf("GetBranch of a missing branch = %v, want forge.ErrNotFound", err)
	}
}

func contractCommitFiles(t *testing.T, e Env) {
	ctx, f, repo := t.Context(), e.Forge(), e.Repo()
	needCaps(t, f, true, false, false)
	def := defaultBranch(t, e)

	first, err := f.CommitFiles(ctx, repo, forge.NewCommit{Branch: contractBranch, ParentSHA: def.SHA, Message: "Add two files",
		Files: []forge.FileChange{
			{Path: "notes/a.txt", Mode: forge.ModeFile, Content: []byte("one\n")},
			{Path: "bin/run.sh", Mode: forge.ModeExecutable, Content: []byte("#!/bin/sh\n")},
		}})
	if err != nil {
		t.Fatalf("CommitFiles creating the branch: %v", err)
	}
	if first == "" || first == def.SHA {
		t.Fatalf("CommitFiles = %q, want a new commit id", first)
	}
	if got := branchHead(t, e, contractBranch); got != first {
		t.Errorf("new branch at %q, want the commit %q", got, first)
	}
	if got, ok := e.FileAt(first, "notes/a.txt"); !ok || string(got) != "one\n" {
		t.Errorf("notes/a.txt in the commit = %q, %v", got, ok)
	}
	if got := branchHead(t, e, def.Name); got != def.SHA {
		t.Errorf("the default branch moved to %q", got)
	}

	// A second commit on top fast-forwards the branch; a deletion removes
	// the file.
	second, err := f.CommitFiles(ctx, repo, forge.NewCommit{Branch: contractBranch, ParentSHA: first, Message: "Change and delete",
		Files: []forge.FileChange{
			{Path: "notes/a.txt", Mode: forge.ModeFile, Content: []byte("two\n")},
			{Path: "bin/run.sh", Deleted: true},
		}})
	if err != nil {
		t.Fatalf("CommitFiles fast-forwarding: %v", err)
	}
	if got := branchHead(t, e, contractBranch); got != second {
		t.Errorf("branch at %q after the second commit, want %q", got, second)
	}
	if got, ok := e.FileAt(second, "notes/a.txt"); !ok || string(got) != "two\n" {
		t.Errorf("notes/a.txt after the change = %q, %v", got, ok)
	}
	if _, ok := e.FileAt(second, "bin/run.sh"); ok {
		t.Error("bin/run.sh is still in the commit that deleted it")
	}

	// A commit on a parent the branch has moved past never lands.
	_, err = f.CommitFiles(ctx, repo, forge.NewCommit{Branch: contractBranch, ParentSHA: first, Message: "Stale",
		Files: []forge.FileChange{{Path: "notes/a.txt", Mode: forge.ModeFile, Content: []byte("stale\n")}}})
	if !errors.Is(err, forge.ErrConflict) {
		t.Errorf("CommitFiles on a stale parent = %v, want forge.ErrConflict", err)
	}
	if got := branchHead(t, e, contractBranch); got != second {
		t.Errorf("a refused commit moved the branch to %q", got)
	}
}

func contractCommitRefusals(t *testing.T, e Env) {
	ctx, f, repo := t.Context(), e.Forge(), e.Repo()
	needCaps(t, f, true, false, false)
	def := defaultBranch(t, e)
	file := func(path string) []forge.FileChange {
		return []forge.FileChange{{Path: path, Mode: forge.ModeFile, Content: []byte("x")}}
	}
	const branch = "oakassistant/refused"
	tests := []struct {
		name string
		c    forge.NewCommit
	}{
		{"the default branch", forge.NewCommit{Branch: def.Name, ParentSHA: def.SHA, Message: "m", Files: file("a.txt")}},
		{"no files", forge.NewCommit{Branch: branch, ParentSHA: def.SHA, Message: "m"}},
		{"no message", forge.NewCommit{Branch: branch, ParentSHA: def.SHA, Files: file("a.txt")}},
		{"an absolute path", forge.NewCommit{Branch: branch, ParentSHA: def.SHA, Message: "m", Files: file("/etc/passwd")}},
		{"a parent directory", forge.NewCommit{Branch: branch, ParentSHA: def.SHA, Message: "m", Files: file("a/../../b")}},
		{"an empty segment", forge.NewCommit{Branch: branch, ParentSHA: def.SHA, Message: "m", Files: file("a//b")}},
		{"git's own files", forge.NewCommit{Branch: branch, ParentSHA: def.SHA, Message: "m", Files: file("sub/.GIT/config")}},
		{"a backslash", forge.NewCommit{Branch: branch, ParentSHA: def.SHA, Message: "m", Files: file(`a\b`)}},
		{"a NUL", forge.NewCommit{Branch: branch, ParentSHA: def.SHA, Message: "m", Files: file("a\x00b")}},
		{"a symlink mode", forge.NewCommit{Branch: branch, ParentSHA: def.SHA, Message: "m",
			Files: []forge.FileChange{{Path: "link", Mode: "120000", Content: []byte("/etc")}}}},
		{"a bad branch name", forge.NewCommit{Branch: "a..b", ParentSHA: def.SHA, Message: "m", Files: file("a.txt")}},
	}
	for _, tt := range tests {
		if _, err := f.CommitFiles(ctx, repo, tt.c); !errors.Is(err, forge.ErrInvalid) {
			t.Errorf("CommitFiles with %s = %v, want forge.ErrInvalid", tt.name, err)
		}
	}
	if got := branchHead(t, e, def.Name); got != def.SHA {
		t.Errorf("the default branch moved to %q", got)
	}
	if _, err := f.GetBranch(ctx, repo, branch); !errors.Is(err, forge.ErrNotFound) {
		t.Errorf("a refused commit created its branch: %v", err)
	}
}

func contractOpenPull(t *testing.T, e Env) {
	ctx, f, repo := t.Context(), e.Forge(), e.Repo()
	needCaps(t, f, true, false, false)
	def := defaultBranch(t, e)
	sha, err := f.CommitFiles(ctx, repo, forge.NewCommit{Branch: contractBranch, ParentSHA: def.SHA, Message: "Fix it",
		Files: []forge.FileChange{{Path: "fix.txt", Mode: forge.ModeFile, Content: []byte("fixed\n")}}})
	if err != nil {
		t.Fatal(err)
	}
	np := forge.NewPull{Title: "Fix the thing", Body: "Closes #1", Head: contractBranch, Base: def.Name, Draft: true}
	pr, err := f.OpenPull(ctx, repo, np)
	if err != nil {
		t.Fatalf("OpenPull: %v", err)
	}
	me, err := f.Self(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if pr.Number == 0 || pr.State != forge.StateOpen || pr.HeadRef != contractBranch || pr.BaseRef != def.Name || pr.HeadSHA != sha {
		t.Errorf("OpenPull = %+v, want an open pull request of %s at %s into %s", pr, contractBranch, sha, def.Name)
	}
	if !pr.Draft || pr.Title != np.Title || !strings.EqualFold(pr.Author.Login, me.Login) || pr.URL == "" {
		t.Errorf("OpenPull = draft %v title %q author %q url %q, want a draft by the bot", pr.Draft, pr.Title, pr.Author.Login, pr.URL)
	}
	again, err := f.OpenPull(ctx, repo, np)
	if err != nil {
		t.Fatalf("OpenPull again: %v", err)
	}
	if again.Number != pr.Number {
		t.Errorf("OpenPull again opened #%d, want #%d returned", again.Number, pr.Number)
	}
	open, _, err := f.ListOpenPulls(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	if got := numbers(open, pullNumber); !slices.Equal(got, []int{pr.Number}) {
		t.Errorf("open pull requests = %v, want only #%d", got, pr.Number)
	}

	// A commit on the branch is a push to the pull request.
	next, err := f.CommitFiles(ctx, repo, forge.NewCommit{Branch: contractBranch, ParentSHA: sha, Message: "Address review",
		Files: []forge.FileChange{{Path: "fix.txt", Mode: forge.ModeFile, Content: []byte("fixed better\n")}}})
	if err != nil {
		t.Fatal(err)
	}
	got, err := f.GetPull(ctx, repo, pr.Number)
	if err != nil {
		t.Fatal(err)
	}
	if got.HeadSHA != next {
		t.Errorf("pull request head after a commit = %q, want %q", got.HeadSHA, next)
	}

	if _, err := f.OpenPull(ctx, repo, forge.NewPull{Title: "x", Head: "no-such-branch", Base: def.Name}); err == nil {
		t.Error("OpenPull from a missing branch succeeded")
	}
}

func contractRequestReviewers(t *testing.T, e Env) {
	ctx, f, repo := t.Context(), e.Forge(), e.Repo()
	n := e.AddPull("erin", "a pull", "abc123", contractDiff)
	e.Grant("rita")
	e.Grant("erin")
	if err := f.RequestReviewers(ctx, repo, n, []string{"rita", "nobody-with-access", "erin"}); err != nil {
		t.Fatalf("RequestReviewers with logins the forge refuses: %v, want them skipped", err)
	}
	p, err := f.GetPull(ctx, repo, n)
	if err != nil {
		t.Fatal(err)
	}
	has := func(l string) bool {
		return slices.ContainsFunc(p.RequestedReviewers, func(x string) bool { return strings.EqualFold(x, l) })
	}
	if !has("rita") || has("nobody-with-access") || has("erin") {
		t.Errorf("requested reviewers = %q, want rita and neither the stranger nor the author", p.RequestedReviewers)
	}
	if err := f.RequestReviewers(ctx, repo, n, nil); err != nil {
		t.Errorf("RequestReviewers with no logins: %v", err)
	}
	if err := f.RequestReviewers(ctx, repo, 9999, []string{"rita"}); !errors.Is(err, forge.ErrNotFound) {
		t.Errorf("RequestReviewers on an unknown pull request = %v, want forge.ErrNotFound", err)
	}
}

func contractCommentReactions(t *testing.T, e Env) {
	ctx, f, repo := t.Context(), e.Forge(), e.Repo()
	needCaps(t, f, false, true, false)
	issue := e.AddIssue("dave", "an issue", "")
	id := e.AddComment(forge.IssueSubject(issue), "frank", "the plan")
	quiet := e.AddComment(forge.IssueSubject(issue), "frank", "nobody reacts")
	step(e)
	e.React(id, "alice", forge.ReactionThumbsUp)
	step(e)
	e.React(id, "bob", forge.ReactionEyes)
	got, err := f.ListCommentReactions(ctx, repo, id)
	if err != nil {
		t.Fatalf("ListCommentReactions: %v", err)
	}
	if len(got) != 2 || got[0].Login != "alice" || got[0].Reaction != forge.ReactionThumbsUp ||
		got[1].Login != "bob" || got[1].Reaction != forge.ReactionEyes {
		t.Errorf("reactions = %+v, want alice's +1 then bob's eyes", got)
	}
	for _, r := range got {
		if r.At.IsZero() {
			t.Errorf("reaction %+v has no time", r)
		}
	}
	none, err := f.ListCommentReactions(ctx, repo, quiet)
	if err != nil || len(none) != 0 {
		t.Errorf("reactions on a quiet comment = %v, %v, want none", none, err)
	}
	if _, err := f.ListCommentReactions(ctx, repo, 999999); !errors.Is(err, forge.ErrNotFound) {
		t.Errorf("ListCommentReactions of an unknown comment = %v, want forge.ErrNotFound", err)
	}
}

func contractPullFeedback(t *testing.T, e Env) {
	ctx, f, repo := t.Context(), e.Forge(), e.Repo()
	needCaps(t, f, false, false, true)
	n := e.AddPull("erin", "a pull", "abc123", contractDiff)
	other := e.AddPull("erin", "another pull", "def456", contractDiff)
	step(e)
	review := e.AddReview(n, "rita", forge.ReviewChangesRequested, "Please rename the file.")
	step(e)
	e.AddReview(n, "rita", forge.ReviewApproved, "")
	step(e)
	inline := e.AddInlineComment(n, "rita", "hello.txt", 1, "Typo here.", 0)
	step(e)
	reply := e.AddInlineComment(n, "erin", "hello.txt", 1, "Which one?", inline)
	e.AddInlineComment(other, "rita", "hello.txt", 2, "Elsewhere.", 0)

	got, err := f.ListPullFeedback(ctx, repo, n)
	if err != nil {
		t.Fatalf("ListPullFeedback: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("feedback = %+v, want the review with a body, the inline comment and its reply", got)
	}
	r, c, re := got[0], got[1], got[2]
	if r.ID != review || r.Kind != forge.FeedbackReview || r.Author != "rita" || r.State != forge.ReviewChangesRequested || r.Body != "Please rename the file." {
		t.Errorf("review = %+v", r)
	}
	if c.ID != inline || c.Kind != forge.FeedbackInline || c.Path != "hello.txt" || c.Line != 1 || c.InReplyTo != 0 || c.Body != "Typo here." {
		t.Errorf("inline comment = %+v", c)
	}
	if re.ID != reply || re.Kind != forge.FeedbackInline || re.Author != "erin" || re.InReplyTo != inline {
		t.Errorf("reply = %+v, want erin's answer in the thread of %d", re, inline)
	}
	if !slices.IsSortedFunc(got, func(a, b forge.Feedback) int { return a.CreatedAt.Compare(b.CreatedAt) }) {
		t.Errorf("feedback is not oldest first: %+v", got)
	}
	for _, fb := range got {
		if fb.CreatedAt.IsZero() || fb.URL == "" {
			t.Errorf("feedback %d lacks a time or URL: %+v", fb.ID, fb)
		}
	}
	if _, err := f.ListPullFeedback(ctx, repo, 9999); !errors.Is(err, forge.ErrNotFound) {
		t.Errorf("ListPullFeedback of an unknown pull request = %v, want forge.ErrNotFound", err)
	}
}

func contractReplyFeedback(t *testing.T, e Env) {
	ctx, f, repo := t.Context(), e.Forge(), e.Repo()
	needCaps(t, f, false, false, true)
	n := e.AddPull("erin", "a pull", "abc123", contractDiff)
	e.AddReview(n, "rita", forge.ReviewCommented, "Looks close.")
	inline := e.AddInlineComment(n, "rita", "hello.txt", 1, "Typo here.", 0)
	e.AddInlineComment(n, "erin", "hello.txt", 1, "Which one?", inline)
	me, err := f.Self(ctx)
	if err != nil {
		t.Fatal(err)
	}
	before, err := f.ListPullFeedback(ctx, repo, n)
	if err != nil || len(before) != 3 {
		t.Fatalf("feedback = %+v, %v", before, err)
	}

	// Answering the reply lands in the thread of its first comment.
	if err := f.ReplyFeedback(ctx, repo, n, before[2], "Fixed in the next commit."); err != nil {
		t.Fatalf("ReplyFeedback to a reply: %v", err)
	}
	if err := f.ReplyFeedback(ctx, repo, n, before[0], "Thanks, done."); err != nil {
		t.Fatalf("ReplyFeedback to a review: %v", err)
	}
	after, err := f.ListPullFeedback(ctx, repo, n)
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != 4 {
		t.Fatalf("feedback after the replies = %+v, want one more inline comment", after)
	}
	mine := after[3]
	if mine.Kind != forge.FeedbackInline || !strings.EqualFold(mine.Author, me.Login) || mine.InReplyTo != inline ||
		!strings.Contains(mine.Body, "Fixed in the next commit.") {
		t.Errorf("the bot's reply = %+v, want its inline answer in the thread of %d", mine, inline)
	}
	comments, err := f.ListSubjectComments(ctx, repo, forge.PullSubject(n))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(comments, func(c forge.Comment) bool {
		return strings.EqualFold(c.Author.Login, me.Login) && strings.Contains(c.Body, "Thanks, done.")
	}) {
		t.Errorf("conversation = %+v, want the bot's answer to the review", comments)
	}
}

func contractReactInline(t *testing.T, e Env) {
	ctx, f, repo := t.Context(), e.Forge(), e.Repo()
	needCaps(t, f, false, false, true)
	if !f.Capabilities().Reactions {
		t.Skip("the forge does not report Reactions")
	}
	n := e.AddPull("erin", "a pull", "abc123", contractDiff)
	inline := e.AddInlineComment(n, "rita", "hello.txt", 1, "Nit.", 0)
	target := forge.ReactionTarget{Subject: forge.PullSubject(n), CommentID: inline, Inline: true}
	if err := f.AddReaction(ctx, repo, target, forge.ReactionThumbsUp); err != nil {
		t.Fatalf("AddReaction on an inline comment: %v", err)
	}
	target.CommentID = 999999
	if err := f.AddReaction(ctx, repo, target, forge.ReactionThumbsUp); !errors.Is(err, forge.ErrNotFound) {
		t.Errorf("AddReaction on an unknown inline comment = %v, want forge.ErrNotFound", err)
	}
}
