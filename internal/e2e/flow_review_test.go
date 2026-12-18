package e2e

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/agent/agenttest"
	"github.com/robertjndw/oakestra-oakassistant/internal/engine"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobs"
	"github.com/robertjndw/oakestra-oakassistant/internal/kit"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps/review"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// reviewAnswer is the model's review in the end-to-end scenarios.
const reviewAnswer = `{"verdict":"request_changes","summary":"b() duplicates a().","findings":[
		{"path":"main.go","line":3,"severity":"major","title":"Duplicate","body":"b does what a does.","suggestion":"func b() { a() }"},
		{"path":"main.go","start_line":1,"line":2,"severity":"major","title":"Empty a","body":"a does nothing.","suggestion":"package main\nfunc a() { return }"},
		{"severity":"minor","title":"Changelog","body":"Add a changelog entry."},
		{"path":"README.md","line":1,"severity":"nit","title":"Docs","body":"Mention the new functions."}]}`

func reviewScript(answer string) func(base, _ string) []agenttest.Turn {
	return reviewsScript(answer, 1)
}

// reviewsScript scripts n reviews in a row: a diff read, then the answer.
func reviewsScript(answer string, n int) func(base, _ string) []agenttest.Turn {
	return func(base, _ string) []agenttest.Turn {
		var turns []agenttest.Turn
		for range n {
			turns = append(turns, agenttest.ToolTurn("git_diff", `{"base":"`+base+`","head":"HEAD"}`), agenttest.FinishTurn(answer))
		}
		return turns
	}
}

// A pull request reviewed end to end with the review template in apply mode,
// asserting on what reached the forge.
func TestWorkflowPullRequestReviewEndToEnd(t *testing.T) {
	f := newFlow(t, reviewScript(reviewAnswer), flowOpts{})
	f.save(reviewFlow(t, "review-request-changes", true))

	pr := f.pullOnFeature(forge.PullRequest{})
	f.poll()
	f.settle()
	r := f.wantRun(f.only(), engine.StateDone)

	reviews := f.fake.Reviews(repoA, pr.Number)
	if len(reviews) != 1 {
		t.Fatalf("reviews = %+v", reviews)
	}
	rv := reviews[0]
	if rv.HeadSHA != f.head || rv.Verdict != forge.VerdictRequestChanges {
		t.Errorf("review head %s verdict %s", rv.HeadSHA, rv.Verdict)
	}
	// Both majors are inline, ordered by line; the range carries a
	// suggestion block that replaces exactly lines 1-2.
	if len(rv.Comments) != 2 {
		t.Fatalf("inline comments = %+v", rv.Comments)
	}
	if c := rv.Comments[0]; c.Path != "main.go" || c.StartLine != 1 || c.Line != 2 ||
		!strings.Contains(c.Body, "```suggestion\npackage main\nfunc a() { return }\n```") {
		t.Errorf("range comment = %+v", c)
	}
	if c := rv.Comments[1]; c.Path != "main.go" || c.StartLine != 0 || c.Line != 3 ||
		!strings.Contains(c.Body, "```suggestion\nfunc b() { a() }\n```") {
		t.Errorf("line comment = %+v", c)
	}
	general, outside := strings.Index(rv.Body, "#### General"), strings.Index(rv.Body, "#### Outside the diff")
	if general < 0 || outside < general ||
		!strings.Contains(rv.Body[general:outside], "Add a changelog entry.") ||
		!strings.Contains(rv.Body[outside:], "`README.md:1`") || !strings.Contains(rv.Body[outside:], "Mention the new functions.") ||
		!strings.HasSuffix(rv.Body, "<!-- oakassistant:review:"+f.head+" -->") {
		t.Errorf("body = %s", rv.Body)
	}

	reqs := f.llm.Requests()
	if len(reqs) != 2 {
		t.Fatalf("LLM requests = %d", len(reqs))
	}
	if got := reqs[1].LastToolContent(); !strings.Contains(got, "+func b() {}") {
		t.Errorf("git_diff in the checkout did not show the change: %q", got)
	}
	for _, q := range reqs {
		if q.Model != "review-model" || q.Header.Get("Authorization") != "Bearer "+secretKey {
			t.Errorf("upstream request model %q auth %q", q.Model, q.Header.Get("Authorization"))
		}
	}
	if len(f.oakF.Services()) != 0 {
		t.Errorf("services left in Oakestra: %d", len(f.oakF.Services()))
	}
	list := f.jobs()
	if len(list) != 1 {
		t.Fatalf("jobs = %d", len(list))
	}
	j, err := f.m.Get(t.Context(), list[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if j.Kit != kit.ReviewID || j.Owner != engine.OwnerName || j.State != jobs.StateDone {
		t.Errorf("job kit %s owner %s state %s", j.Kit, j.Owner, j.State)
	}
	// The post step's row holds the preview.
	post := f.step(r, "post")
	if j.LLMRequests != 2 || len(j.Transcript) == 0 || len(post.Preview) == 0 || post.State != engine.StateDone || post.Outputs["posted"] != true {
		t.Errorf("usage %d, transcript %d bytes, preview %d bytes, post %+v", j.LLMRequests, len(j.Transcript), len(post.Preview), post)
	}
	f.noSecrets()
}

// The sentence of a job that ran out of steps names the review and the
// setting.
func TestWorkflowReviewOutOfStepsSaysWhichLimit(t *testing.T) {
	f := newFlow(t, func(string, string) []agenttest.Turn { return nil }, flowOpts{})
	f.save(reviewFlow(t, "review-request-changes", true))
	// A model that keeps reading and never finishes.
	f.llm.Respond = func(_ agenttest.Request, i int) agenttest.Turn {
		return agenttest.ToolTurn("read_file", fmt.Sprintf(`{"path":"main.go","start_line":%d}`, i+1))
	}
	if err := store.PutSetting(t.Context(), f.db, store.SettingJobMaxSteps, map[string]int{kit.ReviewID: 5}); err != nil {
		t.Fatal(err)
	}

	pr := f.pullOnFeature(forge.PullRequest{})
	f.poll()
	f.settle()

	list := f.jobs()
	if len(list) != 1 {
		t.Fatalf("jobs = %d", len(list))
	}
	j := list[0]
	want := "The review was not finished after 5 steps. Raise the steps for pull request reviews under Settings, then retry."
	if j.State != jobs.StateFailed || j.Error != want || j.ErrorKind != jobapi.ErrorSteps || j.Attempt != 1 {
		t.Errorf("state %s, attempt %d, kind %q, error %q", j.State, j.Attempt, j.ErrorKind, j.Error)
	}
	if j.Limits.MaxSteps != 5 || j.Steps() != 5 || len(f.llm.Requests()) != 5 {
		t.Errorf("limits %+v, steps %d, LLM requests %d", j.Limits, j.Steps(), len(f.llm.Requests()))
	}
	r := f.wantRun(f.only(), engine.StateFailed)
	if got := f.step(r, "review"); got.State != engine.StateFailed || got.Error != want {
		t.Errorf("review step %s: %q, want the job's sentence", got.State, got.Error)
	}
	if len(f.fake.Reviews(repoA, pr.Number)) != 0 {
		t.Error("a job out of steps published a review")
	}
	f.noSecrets()
}

const quickReview = `{"verdict":"request_changes","summary":"One thing.","findings":[
		{"path":"main.go","line":3,"severity":"major","title":"Duplicate","body":"b does what a does."}]}`

func (f *flow) wantReactions(want ...forge.Reaction) {
	f.t.Helper()
	var got []forge.Reaction
	for _, r := range f.fake.Reactions(repoA) {
		got = append(got, r.Reaction)
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		f.t.Errorf("reactions = %v, want %v", got, want)
	}
}

// A review request for the assistant's handle starts the review, gets a
// thumbs-up once it started, and the request is taken off after the review;
// a second request for the head that was reviewed gets no second review but
// is taken off as well.
func TestWorkflowReviewRequest(t *testing.T) {
	f := newFlow(t, reviewScript(quickReview), flowOpts{})
	f.fake.SetHandle("OakAssistant")
	f.save(reviewFlow(t, "review", false))

	pr := f.pullOnFeature(forge.PullRequest{RequestedReviewers: []string{"dave", "OakAssistant"}})
	f.poll()
	f.settle()
	r := f.wantRun(f.only(), engine.StateDone)
	if r.Automatic != true {
		t.Error("a review request's run is automatic: its event does not say who asked")
	}
	reviews := f.fake.Reviews(repoA, pr.Number)
	if len(reviews) != 1 || reviews[0].Verdict != forge.VerdictComment || !strings.Contains(reviews[0].Body, "does not block the merge") {
		t.Fatalf("the suggest template must post request_changes as a comment: %+v", reviews)
	}
	got, _ := f.fake.GetPull(t.Context(), repoA, pr.Number)
	if fmt.Sprint(got.RequestedReviewers) != "[dave]" {
		t.Errorf("requested reviewers = %v, want only dave", got.RequestedReviewers)
	}
	f.wantReactions(forge.ReactionThumbsUp)
	if rs := f.fake.Reactions(repoA); rs[0].Target.Subject != forge.PullSubject(pr.Number) || rs[0].Target.CommentID != 0 {
		t.Errorf("the thumbs-up goes on the pull request: %+v", rs[0].Target)
	}

	// Asked again for the same head.
	f.poll()
	f.fake.UpdatePull(repoA, pr.Number, func(p *forge.PullRequest) { p.RequestedReviewers = append(p.RequestedReviewers, "OakAssistant") })
	f.poll()
	f.settle()
	f.wantRun(f.only(), engine.StateDone)
	got, _ = f.fake.GetPull(t.Context(), repoA, pr.Number)
	if fmt.Sprint(got.RequestedReviewers) != "[dave]" || len(f.fake.Reviews(repoA, pr.Number)) != 1 {
		t.Errorf("requested reviewers = %v, reviews = %d: the request for a reviewed head is taken off and starts nothing",
			got.RequestedReviewers, len(f.fake.Reviews(repoA, pr.Number)))
	}
	f.wantReactions(forge.ReactionThumbsUp)
	if len(f.llm.Requests()) != 2 {
		t.Errorf("LLM requests = %d, want the one review's two", len(f.llm.Requests()))
	}
}

// "/oak review" by someone with write access reviews the pull request, a
// draft too, and the comment gets an eyes reaction; the same command on
// the head again starts nothing.
func TestWorkflowReviewCommand(t *testing.T) {
	f := newFlow(t, reviewScript(quickReview), flowOpts{})
	f.save(reviewFlow(t, "review-request-changes", false))
	pr := f.pullOnFeature(forge.PullRequest{Draft: true})
	f.poll()
	if len(f.runs()) != 0 {
		t.Fatal("a draft was reviewed although nobody asked")
	}
	c := f.fake.AddComment(repoA, forge.PullSubject(pr.Number), "writer", "please\n/oak review\nthanks")
	f.poll()
	f.settle()
	r := f.wantRun(f.only(), engine.StateDone)
	if r.Automatic {
		t.Error("a command's run is manual")
	}
	reviews := f.fake.Reviews(repoA, pr.Number)
	if len(reviews) != 1 || reviews[0].Verdict != forge.VerdictRequestChanges {
		t.Fatalf("reviews = %+v", reviews)
	}
	f.wantReactions(forge.ReactionEyes)
	if rs := f.fake.Reactions(repoA); rs[0].Target.CommentID != c.ID {
		t.Errorf("the eyes go on the command: %+v", rs[0].Target)
	}

	// The same head is not reviewed twice.
	f.fake.AddComment(repoA, forge.PullSubject(pr.Number), "writer", "/oak review")
	f.poll()
	f.settle()
	f.wantRun(f.only(), engine.StateDone)
	if len(f.fake.Reviews(repoA, pr.Number)) != 1 || len(f.llm.Requests()) != 2 || len(f.jobs()) != 1 {
		t.Errorf("reviews %d, LLM requests %d, jobs %d: a second command for a reviewed head must start nothing",
			len(f.fake.Reviews(repoA, pr.Number)), len(f.llm.Requests()), len(f.jobs()))
	}
	f.wantReactions(forge.ReactionEyes, forge.ReactionEyes)
}

// A new head commit replaces the review that is still running with a
// review of the new head; only that one is posted.
func TestWorkflowNewHeadReplacesRunningReview(t *testing.T) {
	f := newFlow(t, reviewsScript(quickReview, 2), flowOpts{})
	f.save(reviewFlow(t, "review-request-changes", true))
	pr := f.pullOnFeature(forge.PullRequest{})
	f.poll()
	first := f.only()
	f.wantRun(first, engine.StateRunning)

	head2 := f.newCommit("package main\nfunc a() {}\nfunc b() {}\nfunc c() {}\n")
	f.fake.PushPull(repoA, pr.Number, head2)
	f.poll()
	f.settle()

	runs := f.runs()
	if len(runs) != 2 {
		t.Fatalf("runs = %d, want the replaced one and its replacement", len(runs))
	}
	var done, cancelled int
	for _, r := range runs {
		switch r.State {
		case engine.StateDone:
			done++
		case engine.StateCancelled:
			cancelled++
		}
	}
	if done != 1 || cancelled != 1 || f.wantRun(first, engine.StateCancelled).ID != first.ID {
		t.Errorf("runs = %+v, want one done and the first cancelled", runs)
	}
	reviews := f.fake.Reviews(repoA, pr.Number)
	if len(reviews) != 1 || reviews[0].HeadSHA != head2 {
		t.Errorf("reviews = %+v, want one, of %s", reviews, head2)
	}
	if len(f.oakF.Services()) != 0 {
		t.Errorf("services left in Oakestra: %d", len(f.oakF.Services()))
	}
	// A later head is reviewed with the review of the earlier one in the
	// prompt.
	head3 := f.newCommit("package main\nfunc a() {}\nfunc b() {}\nfunc c() {}\nfunc d() {}\n")
	f.fake.PushPull(repoA, pr.Number, head3)
	f.poll()
	f.settle()
	if n := len(f.fake.Reviews(repoA, pr.Number)); n != 2 {
		t.Fatalf("reviews = %d, want one per head", n)
	}
	reqs := f.llm.Requests()
	last := reqs[len(reqs)-2].Decoded()
	if prompt := last[len(last)-1].Content; !strings.Contains(prompt, "One thing.") || !strings.Contains(prompt, head2[:7]) {
		t.Errorf("the review of the earlier head is not in the prompt:\n%s", prompt)
	}
}

// A pull request from a fork is reviewed with the fork's code treated as
// untrusted and no way to run it.
func TestWorkflowForkPullRequest(t *testing.T) {
	f := newFlow(t, reviewScript(quickReview), flowOpts{})
	f.save(reviewFlow(t, "review-request-changes", true))
	pr := f.pullOnFeature(forge.PullRequest{IsFork: true})
	f.poll()
	f.settle()
	f.wantRun(f.only(), engine.StateDone)
	if len(f.fake.Reviews(repoA, pr.Number)) != 1 {
		t.Fatalf("reviews = %+v", f.fake.Reviews(repoA, pr.Number))
	}
	reqs := f.llm.Requests()
	msgs := reqs[0].Decoded()
	if prompt := msgs[len(msgs)-1].Content; !strings.Contains(prompt, "head comes from a fork") {
		t.Errorf("the prompt does not say the head is a fork's:\n%s", prompt)
	}
	for _, name := range reqs[0].ToolNames() {
		if name == "run" {
			t.Error("the run tool was offered on a fork pull request")
		}
	}
}

// A dry run reads everything and writes nothing, reactions and the handle's
// review request included, and keeps what it would have posted.
func TestWorkflowReviewDryRun(t *testing.T) {
	f := newFlow(t, reviewsScript(reviewAnswer, 2), flowOpts{})
	f.fake.SetHandle("OakAssistant")
	w := f.save(reviewFlow(t, "review-request-changes", true))
	pr := f.pullOnFeature(forge.PullRequest{})
	f.poll()
	f.settle()
	f.fake.UpdatePull(repoA, pr.Number, func(p *forge.PullRequest) { p.RequestedReviewers = []string{"OakAssistant"} })
	posted := len(f.fake.Reviews(repoA, pr.Number))
	reactions, removals := len(f.fake.Reactions(repoA)), f.fake.Calls("RemoveReviewRequest")

	run, err := f.eng.Start(t.Context(), engine.StartRequest{WorkflowID: w.ID, RepositoryID: f.repo.ID, Subject: forge.PullSubject(pr.Number),
		DryRun: true, By: "admin"})
	if err != nil {
		t.Fatal(err)
	}
	f.settle()
	f.wantRun(run, engine.StateDone)
	if got := len(f.fake.Reviews(repoA, pr.Number)); got != posted || f.fake.Calls("PostReview") != posted {
		t.Errorf("a dry run posted: reviews %d, PostReview calls %d", got, f.fake.Calls("PostReview"))
	}
	if len(f.fake.Reactions(repoA)) != reactions || f.fake.Calls("RemoveReviewRequest") != removals {
		t.Error("a dry run wrote a reaction or took a review request off")
	}
	step := f.step(run, "post")
	if step.State != engine.StateDone || step.Outputs["posted"] != false || len(step.Preview) == 0 ||
		!strings.Contains(string(step.Preview), `"posted":false`) {
		t.Errorf("post step of the dry run: %+v", step)
	}
	if !strings.Contains(string(step.Preview), "Outside the diff") || !strings.Contains(string(step.Preview), "suggestion") {
		t.Errorf("the dry run's preview lacks the review: %s", step.Preview)
	}
}

// crashAfterPost is review.post that dies once the review is on the forge
// and before the engine records the step: the server crashed between the
// two writes.
type crashAfterPost struct {
	*review.Post
	crashed atomic.Bool
}

type crashed struct{}

func (c *crashAfterPost) Run(ctx context.Context, env steps.Env, claim *steps.Claim) (steps.Result, error) {
	res, err := c.Post.Run(ctx, env, claim)
	if err == nil && c.crashed.CompareAndSwap(false, true) {
		panic(crashed{})
	}
	return res, err
}

// A crash between posting the review and recording it posts nothing a
// second time, and the step that is tried again reports the review as its
// own.
func TestWorkflowCrashBetweenPostAndRecord(t *testing.T) {
	crash := &crashAfterPost{}
	f := newFlow(t, reviewScript(reviewAnswer), flowOpts{post: func(real *review.Post) steps.ActionStep {
		crash.Post = real
		return crash
	}})
	f.fake.SetHandle("OakAssistant")
	f.save(reviewFlow(t, "review-request-changes", true))
	pr := f.pullOnFeature(forge.PullRequest{RequestedReviewers: []string{"OakAssistant"}})
	f.poll()

	died := false
	for range 400 {
		func() {
			defer func() {
				if r := recover(); r != nil {
					if _, ok := r.(crashed); !ok {
						panic(r)
					}
					died = true
				}
			}()
			if err := f.m.Tick(t.Context()); err != nil {
				t.Fatal(err)
			}
			if err := f.eng.Tick(t.Context()); err != nil {
				t.Fatal(err)
			}
		}()
		if died {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !died {
		t.Fatal("the step never ran")
	}
	if n := len(f.fake.Reviews(repoA, pr.Number)); n != 1 {
		t.Fatalf("reviews = %d at the crash, want the one posted", n)
	}
	r := f.only()
	if post := f.step(r, "post"); post.State != engine.StateRunning {
		t.Fatalf("post step is %s after the crash, want it still running", post.State)
	}

	f.settle()
	r = f.wantRun(r, engine.StateDone)
	if n := len(f.fake.Reviews(repoA, pr.Number)); n != 1 {
		t.Errorf("reviews = %d, a crash must not post a second one", n)
	}
	post := f.step(r, "post")
	if post.Outputs["posted"] != true || !strings.Contains(string(post.Preview), "had been posted already") ||
		!strings.Contains(string(post.Preview), `"posted":true`) {
		t.Errorf("the step tried again must report its own review: %+v", post)
	}
	got, _ := f.fake.GetPull(t.Context(), repoA, pr.Number)
	if len(got.RequestedReviewers) != 0 {
		t.Errorf("requested reviewers = %v, the handle's request is taken off after the review", got.RequestedReviewers)
	}
	if len(f.jobs()) != 1 {
		t.Errorf("jobs = %d, the retry must not review again", len(f.jobs()))
	}
}

// Which events start a review run of a pull request: with the review template
// as shipped (only when asked), with the automatic events its comment shows
// added, and with the draft condition deleted too.
func TestWorkflowPullTriggers(t *testing.T) {
	const (
		asked = iota
		auto
		autoDrafts
	)
	tests := []struct {
		name string
		pull forge.PullRequest
		kind forge.EventKind
		mode int
		want bool
	}{
		// Nobody asked: nothing happens without the automatic events.
		{"opened", forge.PullRequest{}, forge.EventPullOpened, asked, false},
		{"new head", forge.PullRequest{}, forge.EventPullHeadChanged, asked, false},
		{"reopened", forge.PullRequest{}, forge.EventPullReopened, asked, false},
		{"ready for review", forge.PullRequest{}, forge.EventPullReadyForReview, asked, false},
		{"auto: opened", forge.PullRequest{}, forge.EventPullOpened, auto, true},
		{"auto: new head", forge.PullRequest{}, forge.EventPullHeadChanged, auto, true},
		{"auto: reopened", forge.PullRequest{}, forge.EventPullReopened, auto, true},
		{"auto: ready for review", forge.PullRequest{}, forge.EventPullReadyForReview, auto, true},
		{"auto: draft skipped", forge.PullRequest{Draft: true}, forge.EventPullOpened, auto, false},
		{"auto: draft with option", forge.PullRequest{Draft: true}, forge.EventPullOpened, autoDrafts, true},
		{"auto: bot's own pull skipped", forge.PullRequest{Author: forge.User{Login: "oak-bot[bot]"}}, forge.EventPullOpened, auto, false},
		{"auto: bot's own pull skipped, any case", forge.PullRequest{Author: forge.User{Login: "Oak-Bot[bot]"}}, forge.EventPullOpened, auto, false},
		{"auto: closed is ignored", forge.PullRequest{}, forge.EventPullClosed, auto, false},
		{"auto: a closed pull is not reviewed", forge.PullRequest{State: forge.StateClosed}, forge.EventPullHeadChanged, auto, false},
		// A review request is someone asking: no option needed, drafts too.
		{"requested", forge.PullRequest{}, forge.EventPullReviewRequested, asked, true},
		{"requested on a draft", forge.PullRequest{Draft: true}, forge.EventPullReviewRequested, asked, true},
		{"requested with auto", forge.PullRequest{}, forge.EventPullReviewRequested, auto, true},
		{"requested on the bot's own pull", forge.PullRequest{Author: forge.User{Login: "oak-bot[bot]"}}, forge.EventPullReviewRequested, asked, false},
		{"requested on a closed pull", forge.PullRequest{State: forge.StateClosed}, forge.EventPullReviewRequested, asked, false},
	}
	flows := map[int]*flow{}
	for _, m := range []int{asked, auto, autoDrafts} {
		f := newFlow(t, reviewScript(quickReview), flowOpts{})
		f.save(reviewFlowOf(t, "review", m != asked, m == autoDrafts))
		flows[m] = f
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := flows[tt.mode]
			before := len(f.runs())
			p := tt.pull
			if p.Author.Login == "" {
				p.Author = forge.User{Login: "alice"}
			}
			pr := f.fake.AddPull(repoA, p)
			if p.State == forge.StateClosed {
				pr = f.fake.UpdatePull(repoA, pr.Number, func(x *forge.PullRequest) { x.State = forge.StateClosed })
			}
			ev := forge.Event{Kind: tt.kind, Repo: repoA, Subject: forge.PullSubject(pr.Number), Pull: &pr, At: f.fake.Now()}
			if err := f.eng.Sink().Handle(t.Context(), f.repo, ev); err != nil {
				t.Fatal(err)
			}
			runs := f.runs()
			if started := len(runs) - before; (started == 1) != tt.want || started > 1 {
				t.Fatalf("started %d runs, want a run %v", started, tt.want)
			}
			if !tt.want {
				return
			}
			for _, r := range runs {
				if r.Subject.Number != pr.Number {
					continue
				}
				if !strings.HasSuffix(r.DedupeKey, "|head:"+pr.HeadSHA) {
					t.Errorf("run %s is keyed %s, not by the head %s", r.ID, r.DedupeKey, pr.HeadSHA)
				}
				if !r.Automatic {
					t.Error("an event's run is automatic")
				}
			}
		})
	}
}

// Only a review request may run a failed review of the head again; any
// other event for the head finds the run and starts nothing.
func TestWorkflowOnlyARequestRerunsAFailedReview(t *testing.T) {
	f := newFlow(t, reviewScript(quickReview), flowOpts{})
	f.save(reviewFlow(t, "review", true))
	pr := f.fake.AddPull(repoA, forge.PullRequest{Author: forge.User{Login: "alice"}})
	handle := func(kind forge.EventKind) {
		t.Helper()
		ev := forge.Event{Kind: kind, Repo: repoA, Subject: forge.PullSubject(pr.Number), Pull: &pr, At: f.fake.Now()}
		if err := f.eng.Sink().Handle(t.Context(), f.repo, ev); err != nil {
			t.Fatal(err)
		}
	}
	handle(forge.EventPullOpened)
	first := f.only()
	if _, err := f.eng.Cancel(t.Context(), first.ID, "admin"); err != nil {
		t.Fatal(err)
	}
	handle(forge.EventPullHeadChanged)
	handle(forge.EventPullReopened)
	if len(f.runs()) != 1 {
		t.Fatalf("runs = %d, an event that is no request must not rerun the head", len(f.runs()))
	}
	handle(forge.EventPullReviewRequested)
	runs := f.runs()
	if len(runs) != 2 || runs[0].State != engine.StateRunning || runs[0].ID == first.ID {
		t.Errorf("runs = %+v, a review request reruns a cancelled review of the head", runs)
	}
}

// Who may ask for a review by comment, on what, and which comments are not
// commands.
func TestWorkflowReviewCommand_Who(t *testing.T) {
	tests := []struct {
		name    string
		author  string
		body    string
		onIssue bool
		want    bool
	}{
		{"writer", "writer", "/oak review", false, true},
		{"writer, draft too", "writer", "please\n/oak review\nthanks", false, true},
		{"reader ignored", "reader", "/oak review", false, false},
		{"stranger ignored", "mallory", "/oak review", false, false},
		{"bot ignored", "oak-bot[bot]", "/oak review", false, false},
		{"other command", "writer", "/oak triage", false, false},
		{"on an issue", "writer", "/oak review", true, false},
		{"quoted in code", "writer", "```\n/oak review\n```", false, false},
		{"mention of the handle", "writer", "@OakAssistant review", false, true},
		{"mention of the handle by a reader", "reader", "@OakAssistant review", false, false},
	}
	f := newFlow(t, reviewScript(quickReview), flowOpts{})
	f.fake.SetHandle("OakAssistant")
	f.save(reviewFlow(t, "review", false))
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			before, reactions := len(f.runs()), len(f.fake.Reactions(repoA))
			pr := f.pullOnFeature(forge.PullRequest{Draft: true})
			subject := forge.PullSubject(pr.Number)
			if tt.onIssue {
				subject = forge.Subject{Number: f.fake.AddIssue(repoA, "alice", "bug", "").Number}
			}
			c := f.fake.AddComment(repoA, subject, tt.author, tt.body)
			ev := forge.Event{Kind: forge.EventCommentCreated, Repo: repoA, Subject: subject, Comment: &c, At: f.fake.Now()}
			if err := f.eng.Sink().Handle(t.Context(), f.repo, ev); err != nil {
				t.Fatal(err)
			}
			started := len(f.runs()) - before
			if (started == 1) != tt.want || started > 1 {
				t.Fatalf("started %d runs, want a run %v", started, tt.want)
			}
			rs := f.fake.Reactions(repoA)[reactions:]
			if tt.want && (len(rs) != 1 || rs[0].Reaction != forge.ReactionEyes || rs[0].Target.CommentID != c.ID) {
				t.Errorf("reactions = %+v, want eyes on the command", rs)
			}
			if !tt.want && len(rs) != 0 {
				t.Errorf("reactions = %+v, a command that is not obeyed gets none", rs)
			}
		})
	}
}

// The review layouts were checked when the options were stored; they are
// checked when the workflow is saved.
func TestWorkflowSaveRefusesABadReviewLayout(t *testing.T) {
	f := newFlow(t, reviewScript(quickReview), flowOpts{})
	d := reviewFlow(t, "review-request-changes", false)
	d.Steps[1].With["comment_template"] = "{{nope}} {{title}}"
	d.Steps[1].With["summary_template"] = "Fix: {{findings}}"
	_, err := f.eng.Save(t.Context(), engine.SaveRequest{Definition: d, By: "admin"})
	ps, ok := errors.AsType[workflow.Problems](err)
	if !ok || len(ps) != 2 || ps[0].Path != "steps[1].with.comment_template" || ps[1].Path != "steps[1].with.summary_template" ||
		!strings.Contains(ps[0].Message, "{{nope}}") || !strings.Contains(ps[1].Message, "{{findings}} on a line of its own") {
		t.Fatalf("save: %v", err)
	}
	d.Steps[1].With["comment_template"] = "{{title}}\n\n{{body}}"
	d.Steps[1].With["summary_template"] = "{{summary}}\n\n{{findings}}"
	f.save(d)
}

// The bounds the review options had are the catalog's: a workflow outside
// them is refused when saved.
func TestWorkflowSaveRefusesReviewInputsOutOfBounds(t *testing.T) {
	f := newFlow(t, reviewScript(quickReview), flowOpts{})
	tests := []struct {
		name  string
		step  int
		input string
		value any
	}{
		{"severity", 1, "inline_min_severity", "blocker"},
		{"too many inline comments", 1, "max_inline_comments", int64(26)},
		{"negative inline comments", 1, "max_inline_comments", int64(-1)},
		{"instructions too long", 0, "instructions", strings.Repeat("a", 4001)},
		{"comment template too long", 1, "comment_template", strings.Repeat("a", 2001)},
		{"summary template too long", 1, "summary_template", strings.Repeat("a", 4001)},
		{"unknown input", 1, "template", "x"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := reviewFlow(t, "review-request-changes", false)
			d.Steps[tt.step].With[tt.input] = tt.value
			if _, err := f.eng.Save(t.Context(), engine.SaveRequest{Definition: d, By: "admin"}); err == nil {
				t.Error("saved a workflow whose review input is out of bounds")
			}
		})
	}
	// The limits themselves are fine.
	d := reviewFlow(t, "review-request-changes", false)
	d.Steps[0].With["instructions"] = strings.Repeat("a", 4000)
	d.Steps[1].With["max_inline_comments"] = int64(25)
	d.Steps[1].With["inline_min_severity"] = "critical"
	f.save(d)
}
