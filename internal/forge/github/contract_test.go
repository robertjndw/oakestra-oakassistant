package github

import (
	"testing"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge/forgetest"
)

// contractEnv is a real client against the GitHub fake as a
// forgetest.Contract Env.
type contractEnv struct {
	*env
	full string
	now  time.Time
}

func newContractEnv(t *testing.T) forgetest.Env {
	t.Helper()
	g := fakeWithRepo()
	g.SetBranch(repo.FullName(), "main", "1111111111111111111111111111111111111111", true)
	return &contractEnv{env: newEnv(t, g), full: repo.FullName(), now: base}
}

func (e *contractEnv) Forge() forge.Forge { return e.c }
func (e *contractEnv) Repo() forge.Repo   { return repo }

func (e *contractEnv) AddIssue(author, title, body string) int {
	return e.g.AddIssue(e.full, forgetest.GHIssue{Title: title, Body: body, User: author})
}

func (e *contractEnv) AddPull(author, title, headSHA string, d forge.Diff) int {
	n := e.g.AddPull(e.full, forgetest.GHPull{Title: title, User: author, HeadSHA: headSHA, BaseSHA: "base1"})
	var files []forgetest.GHFile
	for _, f := range d.Files {
		files = append(files, forgetest.GHFile{Filename: f.Path, Status: string(f.Status),
			Additions: f.Additions, Deletions: f.Deletions, Patch: f.Patch})
	}
	e.g.SetFiles(e.full, n, files...)
	return n
}

func (e *contractEnv) AddComment(s forge.Subject, author, body string) int64 {
	return e.g.AddComment(e.full, s.Number, author, body)
}

func (e *contractEnv) PushHead(number int, headSHA string) {
	e.g.UpdatePull(e.full, number, func(p *forgetest.GHPull) { p.HeadSHA = headSHA })
}

// Advance moves the fake's clock; the client keeps its own, which only
// has to stay inside the token lifetime.
func (e *contractEnv) Advance(d time.Duration) {
	e.now = e.now.Add(d)
	e.g.SetNow(e.now)
}

func (e *contractEnv) FailNext(_ string, fail forgetest.Failure) {
	switch fail {
	case forgetest.FailUnauthorized:
		e.g.FailNext(401)
	case forgetest.FailForbidden:
		e.g.FailNext(403)
	case forgetest.FailServerError:
		e.g.FailNext(500)
	case forgetest.FailRateLimited:
		e.g.RateLimitNext(false, time.Minute)
	}
}

func (e *contractEnv) Reviews(number int) []forgetest.ReviewRecord {
	var out []forgetest.ReviewRecord
	for _, r := range e.g.Reviews(e.full, number) {
		out = append(out, forgetest.ReviewRecord{HeadSHA: r.CommitID, Approved: r.Event == "APPROVE"})
	}
	return out
}

func TestContract(t *testing.T) { forgetest.Contract(t, newContractEnv) }

func (e *contractEnv) Grant(login string) { e.g.SetCollaborator(e.full, login, "write") }

func (e *contractEnv) React(commentID int64, login string, r forge.Reaction) {
	e.g.ReactAs(e.full, commentID, login, string(r))
}

func (e *contractEnv) AddReview(number int, author, state, body string) int64 {
	event := map[string]string{forge.ReviewCommented: "COMMENT", forge.ReviewChangesRequested: "REQUEST_CHANGES",
		forge.ReviewApproved: "APPROVE"}[state]
	return e.g.AddReviewAs(e.full, number, author, event, body)
}

func (e *contractEnv) AddInlineComment(number int, author, path string, line int, body string, inReplyTo int64) int64 {
	return e.g.AddReviewComment(e.full, number, forgetest.GHPullComment{User: author, Path: path, Line: line, Body: body,
		DiffHunk: "@@ -0,0 +1,2 @@", InReplyTo: inReplyTo})
}

func (e *contractEnv) FileAt(sha, path string) ([]byte, bool) {
	c, ok := e.g.GitCommit(e.full, sha)
	if !ok {
		return nil, false
	}
	content, ok := c.Files[path]
	return []byte(content), ok
}
