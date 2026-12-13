package forgetest

import (
	"testing"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
)

// fakeEnv is the Fake as a Contract Env.
type fakeEnv struct {
	f    *Fake
	repo forge.Repo
}

func newFakeEnv(t *testing.T) Env {
	t.Helper()
	e := &fakeEnv{f: New("oak[bot]"), repo: forge.Repo{Owner: "acme", Name: "widgets"}}
	e.f.AddRepo(e.repo)
	return e
}

func (e *fakeEnv) Forge() forge.Forge { return e.f }
func (e *fakeEnv) Repo() forge.Repo   { return e.repo }

func (e *fakeEnv) AddIssue(author, title, body string) int {
	return e.f.AddIssue(e.repo, author, title, body).Number
}

func (e *fakeEnv) AddPull(author, title, headSHA string, d forge.Diff) int {
	p := e.f.AddPull(e.repo, forge.PullRequest{Title: title, Author: forge.User{Login: author}, HeadSHA: headSHA})
	e.f.SetDiff(e.repo, p.Number, d)
	return p.Number
}

func (e *fakeEnv) AddComment(s forge.Subject, author, body string) int64 {
	return e.f.AddComment(e.repo, s, author, body).ID
}

func (e *fakeEnv) PushHead(number int, headSHA string) { e.f.PushPull(e.repo, number, headSHA) }

func (e *fakeEnv) Advance(d time.Duration) { e.f.Advance(d) }

func (e *fakeEnv) FailNext(method string, fail Failure) {
	switch fail {
	case FailUnauthorized:
		e.f.FailNext(method, forge.ErrUnauthorized)
	case FailForbidden:
		e.f.FailNext(method, forge.ErrForbidden)
	case FailServerError:
		e.f.FailNext(method, forge.ErrUnavailable)
	case FailRateLimited:
		e.f.FailNext(method, &forge.RateLimitError{RetryAt: e.f.Now().Add(time.Minute)})
	}
}

func (e *fakeEnv) Reviews(number int) []ReviewRecord {
	var out []ReviewRecord
	for _, r := range e.f.Reviews(e.repo, number) {
		out = append(out, ReviewRecord{HeadSHA: r.HeadSHA})
	}
	return out
}

func TestFakeContract(t *testing.T) { Contract(t, newFakeEnv) }

func (e *fakeEnv) Grant(login string) { e.f.SetPermission(e.repo, login, forge.PermissionWrite) }

func (e *fakeEnv) React(commentID int64, login string, r forge.Reaction) {
	e.f.React(e.repo, commentID, login, r)
}

func (e *fakeEnv) AddReview(number int, author, state, body string) int64 {
	return e.f.AddFeedback(e.repo, number, forge.Feedback{Kind: forge.FeedbackReview, Author: author, State: state, Body: body}).ID
}

func (e *fakeEnv) AddInlineComment(number int, author, path string, line int, body string, inReplyTo int64) int64 {
	return e.f.AddFeedback(e.repo, number, forge.Feedback{Kind: forge.FeedbackInline, Author: author, Path: path, Line: line,
		Body: body, InReplyTo: inReplyTo}).ID
}

func (e *fakeEnv) FileAt(sha, path string) ([]byte, bool) {
	c, ok := e.f.Commit(e.repo, sha)
	if !ok {
		return nil, false
	}
	fc, ok := c.Files[path]
	return fc.Content, ok
}
