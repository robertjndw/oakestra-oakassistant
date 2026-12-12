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
	// Write tokens (CloneCredentials with readOnly false) need it.
	g.Permissions["contents"] = "write"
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
