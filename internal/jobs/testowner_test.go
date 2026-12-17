package jobs

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"

	"github.com/robertjndw/oakestra-oakassistant/internal/featurekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
)

// testOwnerName is the owner the harness registers for the jobs it queues.
const testOwnerName = "test"

// botLogin is the fake forge's own account.
const botLogin = "oak-bot[bot]"

// testOwner prepares the harness's jobs the way a real owner would, from
// the forge, so the tests of the job machinery see realistic specs without
// depending on any owner's package: a pull request job pins its head and
// reads only, an issue job pins the default branch head and asks for the
// run tool (which grantToolSet then decides on). With prep set every job
// gets that instead, for jobs that edit. It never publishes: an accepted
// result moves the job to done.
type testOwner struct {
	repos  Repositories
	forges Forges
	// prep, when set, is every job's Prepared (its subject number filled
	// in).
	prep *Prepared
	// pullTools replaces the tool set a pull request job asks for.
	pullTools string
	// keep makes the owner a ChangeKeeper.
	keep bool

	mu    sync.Mutex
	ended []endNotice
}

func (o *testOwner) Prepare(ctx context.Context, j Job) (Prepared, error) {
	if o.prep != nil {
		p := *o.prep
		p.Subject.Number = j.Number
		if p.Subject.Kind == "" {
			p.Subject.Kind = jobapi.SubjectIssue
		}
		if p.Checkout == CheckoutUnknown {
			p.Checkout = checkoutOf(p.Subject)
		}
		return p, nil
	}
	repo, err := o.repos.GetRepository(ctx, j.RepositoryID)
	if err != nil {
		return Prepared{}, err
	}
	fg, err := o.forges.ForConnection(ctx, repo.ConnectionID)
	if err != nil {
		return Prepared{}, err
	}
	if j.Subject().Pull {
		p, err := fg.GetPull(ctx, repo.Repo, j.Number)
		if err != nil {
			return Prepared{}, err
		}
		if p.State != forge.StateOpen && !j.DryRun {
			return Prepared{}, &SkipError{Reason: "The pull request was closed before the job started."}
		}
		tools := jobapi.ToolSetReadOnly
		if o.pullTools != "" {
			tools = o.pullTools
		}
		subj := jobapi.Subject{Kind: jobapi.SubjectPull, Number: p.Number, Title: p.Title, Body: p.Body,
			Author: p.Author.Login, URL: p.URL, Draft: p.Draft, Fork: p.IsFork, Labels: p.Labels}
		return Prepared{Mode: j.Mode, Subject: subj, Inputs: json.RawMessage(`{}`), ToolSet: tools, Checkout: checkoutOf(subj),
			Refs: jobapi.Repo{HeadSHA: j.HeadSHA, HeadRef: p.HeadRef, BaseSHA: p.BaseSHA, BaseRef: p.BaseRef}}, nil
	}
	is, err := fg.GetIssue(ctx, repo.Repo, j.Number)
	if err != nil {
		return Prepared{}, err
	}
	b, err := fg.DefaultBranch(ctx, repo.Repo)
	if err != nil {
		return Prepared{}, err
	}
	cs, err := fg.ListSubjectComments(ctx, repo.Repo, forge.IssueSubject(j.Number))
	if err != nil {
		return Prepared{}, err
	}
	var comments []jobapi.Comment
	for _, c := range cs {
		if c.Author.Login != botLogin {
			comments = append(comments, jobapi.Comment{Author: c.Author.Login, Body: c.Body, CreatedAt: c.CreatedAt})
		}
	}
	subj := jobapi.Subject{Kind: jobapi.SubjectIssue, Number: is.Number, Title: is.Title, Body: is.Body, Author: is.Author.Login}
	return Prepared{Mode: j.Mode, Subject: subj, Comments: comments, Inputs: json.RawMessage(`{}`), ToolSet: jobapi.ToolSetRun,
		Checkout: CheckoutDefaultHead, Refs: jobapi.Repo{HeadSHA: b.SHA, HeadRef: b.Name}}, nil
}

func checkoutOf(s jobapi.Subject) CheckoutRef {
	switch {
	case s.Kind == jobapi.SubjectIssue:
		return CheckoutDefaultHead
	case s.Kind == jobapi.SubjectPull && !s.Fork:
		return CheckoutOwnHead
	case s.Kind == jobapi.SubjectPull:
		return CheckoutForkHead
	}
	return CheckoutUnknown
}

// ResultSchema is the kit's own for the realistic jobs, so results are
// checked as strictly as a real owner's; the editing stand-in takes any
// object.
func (o *testOwner) ResultSchema(j Job) (json.RawMessage, error) {
	if o.prep != nil {
		return json.RawMessage(`{"type":"object"}`), nil
	}
	k, ok := featurekit.Lookup(j.Feature)
	if !ok {
		return nil, fmt.Errorf("no kit %q", j.Feature)
	}
	return k.Schema(), nil
}

func (o *testOwner) JobEnded(_ context.Context, id string, to State) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.ended = append(o.ended, endNotice{id: id, to: to})
}

func (o *testOwner) KeepsChanges() bool { return o.keep }

func (o *testOwner) StepsWording(j Job) (what, setting string) {
	if j.Feature == featurekit.PRReviewID {
		return "review", "pull request reviews"
	}
	return "job", j.Feature
}

// testJob is a job the harness queues for the test owner.
type testJob struct {
	Repo    forge.Repository
	Feature string
	Subject forge.Subject
	HeadSHA string
	// Key is the last part of the dedupe key.
	Key    string
	Title  string
	Phase  string
	Author string
	// Manual requeues a failed or cancelled job under the same key, as a
	// comment command does.
	Manual bool
	DryRun bool
}

func (h *harness) queue(e testJob) (Job, bool, error) {
	key := fmt.Sprintf("%s|%s|%d|%s", e.Repo.ID, e.Feature, e.Subject.Number, e.Key)
	if e.DryRun {
		key += "|dry|" + store.NewID("")
	}
	return h.m.Enqueue(h.t.Context(), Enqueue{Owner: testOwnerName, Key: key, RepositoryID: e.Repo.ID, Feature: e.Feature,
		Phase: e.Phase, Subject: e.Subject, HeadSHA: e.HeadSHA, Title: e.Title, Mode: "apply",
		DryRun: e.DryRun, Author: e.Author, Requeue: e.Manual})
}

// pullJob is a review job on pr at its head.
func (h *harness) pullJob(repo forge.Repository, pr forge.PullRequest) testJob {
	return testJob{Repo: repo, Feature: featurekit.PRReviewID, Subject: forge.PullSubject(pr.Number), HeadSHA: pr.HeadSHA,
		Key: pr.HeadSHA, Title: pr.Title}
}

func (o *testOwner) notices() []endNotice {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]endNotice(nil), o.ended...)
}
