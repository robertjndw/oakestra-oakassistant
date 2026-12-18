package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobs"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// docsFlow opens a pull request in oak/docs from an issue of oak/app and
// watches it for feedback until it closes.
const docsFlow = `
name: Docs
triggers:
  - repository:
      repositories: [fake:oak/app]
      events:
        - command: fix
          on: issue
steps:
  - id: code
    uses: agent.run
    with:
      repository: fake:oak/docs
      tools: edit
      prompt: Fix the docs.
  - id: pr
    uses: forge.open_pull
    with:
      repository: fake:oak/docs
      changes: "{{ steps.code.changes }}"
      title: Docs
  - id: watch
    repeat:
      max: 5
      until:
        field: steps.review.outcome
        is: closed
      steps:
        - id: review
          wait:
            for:
              feedback:
                - event: pull.feedback
                  of: pr
              closed:
                - event: pull.closed
                  of: pr
            timeout: 30d
`

// startDocs starts docsFlow and returns the run, the docs pull request and
// the pull request of oak/app with the same number.
func (h *harness) startDocs() (r Run, docs forge.Repository, docsPull, appPull forge.PullRequest) {
	h.t.Helper()
	docs = h.addDocs()
	for range 3 {
		h.forge.AddIssue(repoDocs, "maint", "Old", "")
	}
	is := h.issue("maint", "Docs are wrong", "")
	for appPull.Number < 4 {
		appPull = h.forge.AddPull(repoA, forge.PullRequest{Title: "Other", Author: forge.User{Login: "maint"}, HeadRef: "other"})
	}
	h.results["agent.run"] = func(int) string { return `{"changes":true,"outputs":{"output":{}}}` }
	h.save(yamlDef(h.t, docsFlow))
	h.handle(h.command(forge.IssueSubject(is.Number), "maint", "/oak fix"))
	h.settle()
	r = h.only()
	h.wantRun(r.ID, StateWaiting, "")
	var err error
	docsPull, err = h.forge.GetPull(h.t.Context(), repoDocs, 4)
	if err != nil {
		h.t.Fatalf("no pull request 4 in docs: %v", err)
	}
	if appPull.Number != docsPull.Number {
		h.t.Fatalf("numbers %d and %d should collide", appPull.Number, docsPull.Number)
	}
	return r, docs, docsPull, appPull
}

// A pull request a step opened in another repository is watched there, and the
// run's own repository's pull request with the same number is a different
// item.
func TestCrossRepositoryPullIsItsOwnItem(t *testing.T) {
	h := newHarness(t)
	r, docs, docsPull, appPull := h.startDocs()

	appPull = h.forge.UpdatePull(repoA, appPull.Number, func(p *forge.PullRequest) { p.State = forge.StateClosed })
	h.handle(pullEvent(forge.EventPullClosed, appPull))
	h.settle()
	h.wantRun(r.ID, StateWaiting, "")

	h.forge.AddFeedback(repoA, appPull.Number, forge.Feedback{Kind: forge.FeedbackInline, Author: "maint", Body: "Not this one.", Path: "a", Line: 1})
	h.polled()
	h.settle()
	if rows := h.stepRows(r.ID, "review"); len(rows) != 1 {
		t.Fatalf("feedback on oak/app reached the run: %s", h.describe(r.ID))
	}

	h.forge.AddFeedback(repoDocs, docsPull.Number, forge.Feedback{Kind: forge.FeedbackInline, Author: "maint", Body: "Fix the link.", Path: "a", Line: 1})
	h.polledIn(docs)
	h.settle()
	rows := h.stepRows(r.ID, "review")
	if len(rows) != 2 || !slices.ContainsFunc(rows, func(r RunStep) bool { return r.Outcome == "feedback" }) {
		t.Fatalf("feedback on oak/docs did not reach the run: %s", h.describe(r.ID))
	}

	docsPull = h.forge.UpdatePull(repoDocs, docsPull.Number, func(p *forge.PullRequest) { p.State = forge.StateClosed })
	h.handleIn(docs, pullEvent(forge.EventPullClosed, docsPull))
	h.settle()
	h.wantRun(r.ID, StateDone, "")
}

// A dry run's step gets a read-only forge for the repository it acts on as
// well as for the run's own.
func TestDryRunTargetForgeIsReadOnly(t *testing.T) {
	h := newHarness(t)
	docs := h.addDocs()
	is := h.issue("maint", "Docs are wrong", "")
	h.results["agent.run"] = func(int) string { return `{"changes":true,"outputs":{"output":{}}}` }
	wf := h.save(yamlDef(t, docsFlow))
	var got []steps.Env
	h.behave["forge.open_pull"] = func(ctx context.Context, env steps.Env, _ *steps.Claim) (steps.Result, error) {
		got = append(got, env)
		_, err := env.TargetForge.OpenPull(ctx, env.Target.Repo, forge.NewPull{Title: "Docs"})
		if !errors.Is(err, forge.ErrForbidden) {
			t.Errorf("OpenPull through the target forge of a dry run: %v, want refused", err)
		}
		if _, err := env.Forge.UpsertComment(ctx, env.Repository.Repo, env.Item.Subject, "m", "x"); !errors.Is(err, forge.ErrForbidden) {
			t.Errorf("UpsertComment through the run's forge of a dry run: %v, want refused", err)
		}
		return steps.Result{Preview: &steps.Preview{Kind: "pull"}}, nil
	}
	h.do(func(e *Engine) error {
		_, err := e.Start(t.Context(), StartRequest{WorkflowID: wf.ID, RepositoryID: h.repo.ID, Subject: forge.IssueSubject(is.Number),
			DryRun: true, By: "admin"})
		return err
	})
	h.settle()
	if len(got) != 1 {
		t.Fatalf("open_pull ran %d times: %s", len(got), h.describe(h.only().ID))
	}
	if got[0].Target.ID != docs.ID || got[0].Repository.ID != h.repo.ID {
		t.Errorf("target %s and repository %s, want %s and %s", got[0].Target.ID, got[0].Repository.ID, docs.ID, h.repo.ID)
	}
	if pulls, _, _ := h.forge.ListOpenPulls(t.Context(), repoDocs); len(pulls) != 0 {
		t.Errorf("the dry run opened %d pull requests in oak/docs", len(pulls))
	}
}

// A command kept between the wait's read of kept commands and its commit is
// taken by the wait, not left beside it.
func TestEarlyCommandKeptWhileTheWaitOpens(t *testing.T) {
	h := newHarness(t)
	h.save(template(t, "fix-with-approval"))
	is := h.issue("alice", "Crash", "It crashes.")
	h.handle(h.command(forge.IssueSubject(is.Number), "maint", "/oak fix"))
	var once sync.Once
	h.hook = func(point string) {
		if point != "db:open-wait" {
			return
		}
		once.Do(func() {
			ev := h.command(forge.IssueSubject(is.Number), "maint", "/oak fix smaller")
			ev.Repo, ev.At = repoA, h.clock.Now()
			if err := h.e.Sink().Handle(t.Context(), h.repo, ev); err != nil {
				t.Errorf("deliver: %v", err)
			}
		})
	}
	h.rebuild()
	h.settle()
	r := h.only()
	h.wantRun(r.ID, StateWaiting, "")
	var kept int
	if err := h.db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM run_events WHERE use = 'early' AND used_at IS NULL`).Scan(&kept); err != nil {
		t.Fatal(err)
	}
	if kept != 0 {
		t.Errorf("%d kept commands sit beside the open wait: %s", kept, h.describe(r.ID))
	}
	if n := h.doneRows(r.ID, "plan"); n != 2 {
		t.Errorf("%d plans, want 2 (the kept command revised the first): %s", n, h.describe(r.ID))
	}
}

// A retry never makes a second live run of the same workflow on the same item,
// and a deleted workflow's runs are not retried.
func TestRetryRefusals(t *testing.T) {
	t.Run("another live run", func(t *testing.T) {
		h := newHarness(t)
		is, old := h.startFix("fix-with-approval")
		h.handle(h.command(forge.IssueSubject(is.Number), "maint", "/oak stop"))
		h.settle()
		h.wantRun(old.ID, StateCancelled, "stopped")
		h.handle(h.command(forge.IssueSubject(is.Number), "maint", "/oak fix"))
		h.settle()
		if n := len(h.runs()); n != 2 {
			t.Fatalf("%d runs, want 2", n)
		}
		_, err := h.e.Retry(t.Context(), old.ID)
		if !isStateError(err) || !strings.Contains(err.Error(), "already") {
			t.Fatalf("retry beside a live run: %v, want a refusal", err)
		}
		h.wantRun(old.ID, StateCancelled, "stopped")
	})
	t.Run("deleted workflow", func(t *testing.T) {
		h := newHarness(t)
		_, r := h.startFix("fix-with-approval")
		h.do(func(e *Engine) error { return e.Delete(t.Context(), r.WorkflowID, "admin") })
		h.settle()
		h.wantRun(r.ID, StateCancelled, "")
		_, err := h.e.Retry(t.Context(), r.ID)
		if !isStateError(err) || !strings.Contains(err.Error(), "deleted") {
			t.Fatalf("retry of a deleted workflow's run: %v, want a refusal", err)
		}
	})
}

// engineJob is the one engine job of a step row, by any of its keys.
func (h *harness) jobsOfStep(runID, stepID string) []jobs.Job {
	h.t.Helper()
	list, err := h.m.List(h.t.Context(), jobs.Filter{})
	if err != nil {
		h.t.Fatal(err)
	}
	var rows []string
	for _, s := range h.stepRows(runID, stepID) {
		rows = append(rows, s.ID)
	}
	var out []jobs.Job
	for _, j := range list {
		for _, r := range rows {
			if strings.HasPrefix(j.DedupeKey, "engine|"+r+"|") {
				out = append(out, j)
			}
		}
	}
	return out
}

// askFlow runs one agent step and has no finally, so a cancelled run can
// be retried at once.
const askFlow = `
name: Ask
triggers:
  - repository:
      repositories: [fake:oak/app]
      events:
        - command: ask
          on: issue
steps:
  - id: answer
    uses: agent.run
    with:
      prompt: Answer it.
`

// startAgentJob starts askFlow and launches its job without finishing it.
func (h *harness) startAgentJob() (Run, jobs.Job) {
	h.t.Helper()
	h.save(yamlDef(h.t, askFlow))
	is := h.issue("alice", "Question", "Why?")
	h.handle(h.command(forge.IssueSubject(is.Number), "maint", "/oak ask"))
	h.tickEngine(2)
	r := h.only()
	for range 3 {
		if err := h.m.Tick(h.t.Context()); err != nil {
			h.t.Fatal(err)
		}
	}
	js := h.jobsOfStep(r.ID, "answer")
	if len(js) != 1 {
		h.t.Fatalf("%d agent jobs", len(js))
	}
	j, err := h.m.Get(h.t.Context(), js[0].ID)
	if err != nil {
		h.t.Fatal(err)
	}
	if j.State != jobs.StateRunning {
		h.t.Fatalf("agent job is %s, want running", j.State)
	}
	return r, j
}

// Jobs and change sets are cleaned up by their key, whatever the row they
// belonged to holds now.
func TestJobCleanupIndependentOfTheRow(t *testing.T) {
	t.Run("retry before the release", func(t *testing.T) {
		h := newHarness(t)
		_, r := h.startFix("fix-with-approval")
		h.behave["forge.open_pull"] = failAction
		post := h.wantStep(r.ID, "post", StateDone, "")
		id, _ := post.Outputs["comment"].(map[string]any)["id"].(int64)
		h.forge.React(repoA, id, "maint", forge.ReactionThumbsUp)
		h.polled()
		// Step by hand and stop in the tick that fails the run: the next
		// tick's sweep would release the change set before the retry.
		for i := 0; ; i++ {
			if i == 50 {
				t.Fatalf("the run did not fail: %s", h.describe(r.ID))
			}
			h.tickEngine(1)
			if got := h.run(r.ID); got.State == StateFailed && got.FinallyState != finallyPending {
				break
			}
			h.finishJobs()
			if err := h.m.Tick(t.Context()); err != nil {
				t.Fatal(err)
			}
		}
		old := h.wantStep(r.ID, "code", StateDone, "done").JobID
		if cs, _ := h.m.Changes(t.Context(), old); cs == nil {
			t.Fatal("the code job kept no change set")
		}
		delete(h.behave, "forge.open_pull")
		if _, err := h.e.Retry(t.Context(), r.ID); err != nil {
			t.Fatal(err)
		}
		h.settle()
		h.wantRun(r.ID, StateWaiting, "")
		if cs, _ := h.m.Changes(t.Context(), old); cs != nil {
			t.Error("the first code job's change set was never released")
		}
	})
	t.Run("retry before the cancel reached the job", func(t *testing.T) {
		h := newHarness(t)
		r, j := h.startAgentJob()
		// The server stops after the cancel committed and before the job
		// was told.
		h.hook = func(point string) {
			if point == "job:cancel" {
				panic(crash{point})
			}
		}
		h.rebuild()
		func() {
			defer func() {
				if v := recover(); v != nil {
					if _, ok := v.(crash); !ok {
						panic(v)
					}
				}
			}()
			_, _ = h.e.Cancel(t.Context(), r.ID, "admin")
		}()
		h.hook = nil
		h.rebuild()
		h.wantRun(r.ID, StateCancelled, "")
		if _, err := h.e.Retry(t.Context(), r.ID); err != nil {
			t.Fatal(err)
		}
		h.settle()
		got, _ := h.m.Get(t.Context(), j.ID)
		if got.State != jobs.StateCancelled {
			t.Errorf("the cancelled step's job is %s, want cancelled", got.State)
		}
	})
	t.Run("cancel after a crash before the job id", func(t *testing.T) {
		h := newHarness(t)
		h.save(template(t, "fix-with-approval"))
		is := h.issue("alice", "Crash", "It crashes.")
		h.handle(h.command(forge.IssueSubject(is.Number), "maint", "/oak fix"))
		var once sync.Once
		h.hook = func(point string) {
			if point == "db:job-id" {
				once.Do(func() { panic(crash{point}) })
			}
		}
		h.rebuild()
		func() {
			defer func() {
				if v := recover(); v != nil {
					if _, ok := v.(crash); !ok {
						panic(v)
					}
				}
			}()
			_ = h.e.Tick(t.Context())
			_ = h.e.Tick(t.Context())
		}()
		h.hook = nil
		h.rebuild()
		r := h.only()
		js := h.jobsOfStep(r.ID, "plan")
		if len(js) != 1 {
			t.Fatalf("%d plan jobs", len(js))
		}
		for range 3 {
			if err := h.m.Tick(t.Context()); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := h.e.Cancel(t.Context(), r.ID, "admin"); err != nil {
			t.Fatal(err)
		}
		h.settle()
		got, _ := h.m.Get(t.Context(), js[0].ID)
		if got.State != jobs.StateCancelled {
			t.Errorf("the job queued before the crash is %s, want cancelled", got.State)
		}
	})
}

// askTwice can be started by a command and by workflow.start, under the
// same key (once per item).
const askTwice = `
name: Ask
triggers:
  - repository:
      repositories: [fake:oak/app]
      events:
        - command: ask
          on: issue
        - event: workflow.started
if_running: skip
steps:
  - id: answer
    uses: agent.run
    with:
      prompt: Answer it.
`

const goFlow = `
name: Go
triggers:
  - repository:
      repositories: [fake:oak/app]
      events:
        - command: go
          on: issue
steps:
  - uses: workflow.start
    with:
      workflow: Ask
`

// failedBesideLive leaves a failed run of askTwice under its item key and
// a live manual run beside it.
func (h *harness) failedBesideLive() (failed, live Run, is forge.Issue) {
	h.t.Helper()
	ask := h.save(yamlDef(h.t, askTwice))
	is = h.issue("alice", "Question", "Why?")
	h.results["agent.run"] = func(int) string { return failJob }
	h.handle(h.command(forge.IssueSubject(is.Number), "maint", "/oak ask"))
	h.settle()
	failed = h.only()
	h.wantRun(failed.ID, StateFailed, "")
	delete(h.results, "agent.run")
	h.do(func(e *Engine) error {
		var err error
		live, err = e.Start(h.t.Context(), StartRequest{WorkflowID: ask.ID, RepositoryID: h.repo.ID, Subject: forge.IssueSubject(is.Number), By: "admin"})
		return err
	})
	h.tickEngine(2)
	h.wantRun(live.ID, StateRunning, "")
	return failed, live, is
}

// A trigger that if_running turns away leaves the old run's key as it was, so
// the trigger stays deduplicated.
func TestSupersedeOnlyWhenARunStarts(t *testing.T) {
	t.Run("trigger", func(t *testing.T) {
		h := newHarness(t)
		failed, _, is := h.failedBesideLive()
		h.handle(h.command(forge.IssueSubject(is.Number), "maint", "/oak ask"))
		if got := h.run(failed.ID).DedupeKey; got != failed.DedupeKey {
			t.Errorf("the failed run's key became %q although no run started", got)
		}
		if n := len(h.runs()); n != 2 {
			t.Errorf("%d runs, want 2", n)
		}
	})
	t.Run("workflow.start", func(t *testing.T) {
		h := newHarness(t)
		failed, _, is := h.failedBesideLive()
		h.save(yamlDef(t, goFlow))
		h.handle(h.command(forge.IssueSubject(is.Number), "maint", "/oak go"))
		h.tickEngine(2)
		if got := h.run(failed.ID).DedupeKey; got != failed.DedupeKey {
			t.Errorf("the failed run's key became %q although no run started", got)
		}
		if n := len(h.runs()); n != 3 {
			t.Errorf("%d runs, want 3", n)
		}
	})
}

// Visibility is judged per run. A plain review on a private and a public
// repository only writes to the item each run is on.
func TestVisibilityIsJudgedPerRun(t *testing.T) {
	h := newHarness(t)
	h.addDocs()
	h.forge.SetPrivate(repoA, true)
	review := template(t, "review")
	review.SetRepositories(repoRefA, "fake:oak/docs")
	if _, err := h.e.Save(t.Context(), SaveRequest{Definition: review}); err != nil {
		t.Errorf("a review on a private and a public repository: %v", err)
	}

	// A run on the private repository that writes into the public one is
	// still refused, and so is one on the public repository that reads the
	// private one by name.
	pr := yamlDef(t, docsFlow)
	pr.Name = "Docs from private"
	pr.SetRepositories(repoRefA)
	if _, err := h.e.Save(t.Context(), SaveRequest{Definition: pr}); !hasProblem(err, "allow_private_to_public") {
		t.Errorf("private into public: %v", err)
	}
	reads := yamlDef(t, `
name: Reads private
triggers:
  - repository:
      repositories: [fake:oak/app]
      events:
        - command: look
          on: issue
steps:
  - id: look
    uses: agent.run
    with:
      repository: fake:oak/app
      prompt: Look.
      output:
        summary: string
  - uses: forge.comment
    with:
      body: "{{ steps.look.output.summary }}"
`)
	reads.SetRepositories("fake:oak/docs")
	if _, err := h.e.Save(t.Context(), SaveRequest{Definition: reads}); !hasProblem(err, "allow_private_to_public") {
		t.Errorf("public run reading private: %v", err)
	}
}

const noteFlow = `
name: Note
triggers:
  - repository:
      repositories: [fake:oak/app]
      events:
        - command: note
          on: issue
steps:
  - id: note
    uses: forge.comment
    with:
      body: Noted.
`

// startNotes starts noteFlow on n issues and returns the runs by issue.
func (h *harness) startNotes(n int) map[int]Run {
	h.t.Helper()
	h.save(yamlDef(h.t, noteFlow))
	for range n {
		is := h.issue("alice", "Note", "")
		h.handle(h.command(forge.IssueSubject(is.Number), "maint", "/oak note"))
	}
	out := map[int]Run{}
	for _, r := range h.runs() {
		out[r.Subject.Number] = r
	}
	return out
}

// tickAsync runs one engine tick in the background.
func (h *harness) tickAsync(ctx context.Context) chan error {
	done := make(chan error, 1)
	go func() { done <- h.e.Tick(ctx) }()
	return done
}

// waitFor polls cond for up to two seconds.
func waitFor(cond func() bool) bool {
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if cond() {
			return true
		}
	}
	return cond()
}

// One slow step call does not hold up the other runs.
func TestSlowRunDoesNotHoldOthers(t *testing.T) {
	h := newHarness(t)
	release := make(chan struct{})
	var mu sync.Mutex
	slowRun := ""
	h.behave["forge.comment"] = func(ctx context.Context, env steps.Env, _ *steps.Claim) (steps.Result, error) {
		mu.Lock()
		if slowRun == "" {
			slowRun = env.Run.ID
		}
		slow := slowRun == env.Run.ID
		mu.Unlock()
		if slow {
			select {
			case <-release:
			case <-ctx.Done():
				return steps.Result{}, ctx.Err()
			}
		}
		return steps.Result{Outputs: map[string]any{}}, nil
	}
	runs := h.startNotes(3)
	done := h.tickAsync(t.Context())
	ok := waitFor(func() bool {
		n := 0
		for _, r := range runs {
			if h.run(r.ID).State == StateDone {
				n++
			}
		}
		return n == 2
	})
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if !ok {
		t.Fatal("the other runs waited for the slow one")
	}
	for _, r := range runs {
		h.wantRun(r.ID, StateDone, "")
	}
	if n := h.e.lockCount(); n != 0 {
		t.Errorf("%d advance locks left after the tick", n)
	}
}

// Under Run a slow call must not keep other runs from their later steps
// either: runs that only start once it hangs still finish.
func TestRunGoesOnBesideASlowCall(t *testing.T) {
	h := newHarness(t)
	started := make(chan struct{})
	var once sync.Once
	var mu sync.Mutex
	slowRun := ""
	h.behave["forge.comment"] = func(ctx context.Context, env steps.Env, _ *steps.Claim) (steps.Result, error) {
		mu.Lock()
		if slowRun == "" {
			slowRun = env.Run.ID
		}
		slow := slowRun == env.Run.ID
		mu.Unlock()
		if slow {
			once.Do(func() { close(started) })
			<-ctx.Done()
			return steps.Result{}, ctx.Err()
		}
		return steps.Result{Outputs: map[string]any{}}, nil
	}
	first := h.startNotes(1)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- h.e.Run(ctx) }()
	stop := sync.OnceFunc(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	defer stop()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the first run never reached its step")
	}
	w := h.run(first[1].ID)
	is := h.issue("alice", "Later", "Started while another run hangs.")
	later, err := h.e.Start(t.Context(), StartRequest{WorkflowID: w.WorkflowID, RepositoryID: w.RepositoryID,
		Subject: forge.IssueSubject(is.Number), By: "admin"})
	if err != nil {
		t.Fatal(err)
	}
	if !waitFor(func() bool { return h.run(later.ID).State == StateDone }) {
		t.Error("a later run waited for the slow call")
	}
	stop()
	h.wantRun(w.ID, StateRunning, "")
	if n := h.e.lockCount(); n != 0 {
		t.Errorf("%d advances left after Run returned", n)
	}
}

// A decision model that hangs fails the run visibly instead of being asked
// for good.
func TestDecisionPastItsDeadlineFailsTheRun(t *testing.T) {
	h := newHarness(t)
	d := template(t, "triage")
	d.If = &workflow.Condition{Ask: "Is this a bug?", Threshold: 0.7}
	h.save(d)
	h.e.o.Decider = hangingDecider{}
	h.e.o.CallTimeout = 20 * time.Millisecond
	h.handle(issueEvent(forge.EventIssueOpened, h.issue("alice", "Slow", "x")))
	if err := h.e.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	r := h.only()
	h.wantRun(r.ID, StateFailed, StateFailed)
	if !strings.Contains(h.run(r.ID).Reason, "could not answer") {
		t.Errorf("reason = %q", h.run(r.ID).Reason)
	}
}

type hangingDecider struct{}

func (hangingDecider) Decide(ctx context.Context, _ Question) (Answer, error) {
	<-ctx.Done()
	return Answer{}, ctx.Err()
}

// A step call past its deadline is a retry; a shutdown is neither a failure
// nor a counted try.
func TestStepCallDeadlineAndShutdown(t *testing.T) {
	slow := func(ctx context.Context, _ steps.Env, _ *steps.Claim) (steps.Result, error) {
		select {
		case <-ctx.Done():
			return steps.Result{}, ctx.Err()
		case <-time.After(3 * time.Second):
			return steps.Result{}, errors.New("too slow")
		}
	}
	t.Run("deadline", func(t *testing.T) {
		h := newHarness(t)
		h.behave["forge.comment"] = slow
		r := h.startNotes(1)[1]
		h.e.o.CallTimeout = 50 * time.Millisecond
		start := time.Now()
		if err := h.e.Tick(t.Context()); err != nil {
			t.Fatal(err)
		}
		if d := time.Since(start); d > 2*time.Second {
			t.Errorf("the tick took %s", d)
		}
		h.wantRun(r.ID, StateRunning, "")
		var tries int
		var msg string
		if err := h.db.QueryRowContext(t.Context(), `SELECT tries, error FROM run_steps WHERE run_id = ? AND step_id = 'note'`, r.ID).Scan(&tries, &msg); err != nil {
			t.Fatal(err)
		}
		if tries != 1 || !strings.Contains(msg, "Retrying") {
			t.Errorf("tries %d, error %q; want one counted try", tries, msg)
		}
	})
	t.Run("shutdown", func(t *testing.T) {
		h := newHarness(t)
		h.behave["forge.comment"] = slow
		r := h.startNotes(1)[1]
		ctx, cancel := context.WithCancel(t.Context())
		done := h.tickAsync(ctx)
		time.Sleep(50 * time.Millisecond)
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		h.wantRun(r.ID, StateRunning, "")
		var tries int
		var state, msg string
		if err := h.db.QueryRowContext(t.Context(), `SELECT state, tries, error FROM run_steps WHERE run_id = ? AND step_id = 'note'`, r.ID).Scan(&state, &tries, &msg); err != nil {
			t.Fatal(err)
		}
		if state != StateRunning || tries != 0 || msg != "" {
			t.Errorf("step %s, tries %d, error %q after a shutdown; want it untouched", state, tries, msg)
		}
	})
}

// checkingAction is forge.comment with an outcome check that blocks.
type checkingAction struct {
	fakeAction
	block chan struct{}
}

func (a checkingAction) CheckOutcome(ctx context.Context, _ steps.Env, _ steps.Done) (json.RawMessage, error) {
	select {
	case <-a.block:
	case <-ctx.Done():
	}
	return json.RawMessage(`{}`), nil
}

func (checkingAction) SummarizeOutcomes([]json.RawMessage) (json.RawMessage, error) {
	return json.RawMessage(`{}`), nil
}

// A slow outcome check does not hold up advances.
func TestOutcomeChecksDoNotBlockAdvances(t *testing.T) {
	h := newHarness(t)
	block := make(chan struct{})
	defer close(block)
	if err := h.reg.Register("forge.comment", checkingAction{fakeAction{h: h, uses: "forge.comment"}, block}); err != nil {
		t.Fatal(err)
	}
	first := h.startNotes(1)[1]
	h.settle()
	h.wantRun(first.ID, StateDone, "")
	h.clock.Advance(OutcomeDelay + time.Hour)
	is := h.issue("alice", "Another", "")
	h.handle(h.command(forge.IssueSubject(is.Number), "maint", "/oak note"))
	var second Run
	for _, r := range h.runs() {
		if r.Subject.Number == is.Number {
			second = r
		}
	}
	h.e.o.Tick = 10 * time.Millisecond
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() { _ = h.e.Run(ctx) }()
	if !waitFor(func() bool { return h.run(second.ID).State == StateDone }) {
		t.Fatal("a run waited for an outcome check")
	}
}

func (h *harness) problem(runID string) string {
	h.t.Helper()
	var p string
	if err := h.db.QueryRowContext(h.t.Context(), `SELECT problem FROM runs WHERE id = ?`, runID).Scan(&p); err != nil {
		h.t.Fatal(err)
	}
	return p
}

// Trouble that will not pass by itself shows on the run and fails its step
// after a while; transient trouble only delays it.
func TestStuckRun(t *testing.T) {
	t.Run("revoked credentials", func(t *testing.T) {
		h := newHarness(t)
		r := h.startNotes(1)[1]
		h.mu.Lock()
		h.forgesErr = fmt.Errorf("mint token: %w", forge.ErrUnauthorized)
		h.mu.Unlock()
		h.tickEngine(1)
		h.wantRun(r.ID, StateRunning, "")
		if p := h.problem(r.ID); !strings.Contains(p, "credentials") {
			t.Fatalf("problem %q, want a sentence about the credentials", p)
		}
		h.clock.Advance(time.Hour)
		h.tickEngine(1)
		h.wantRun(r.ID, StateRunning, "")
		h.clock.Advance(2 * 24 * time.Hour)
		h.tickEngine(1)
		h.wantRun(r.ID, StateFailed, "")
		if s := h.wantStep(r.ID, "note", StateFailed, ""); !strings.Contains(s.Error, "credentials") {
			t.Errorf("step error %q", s.Error)
		}
		h.mu.Lock()
		h.forgesErr = nil
		h.mu.Unlock()
		if _, err := h.e.Retry(t.Context(), r.ID); err != nil {
			t.Fatal(err)
		}
		h.settle()
		h.wantRun(r.ID, StateDone, "")
		if p := h.problem(r.ID); p != "" {
			t.Errorf("problem %q stayed after the run went on", p)
		}
	})
	t.Run("transient", func(t *testing.T) {
		h := newHarness(t)
		r := h.startNotes(1)[1]
		h.mu.Lock()
		h.forgesErr = fmt.Errorf("mint token: %w", forge.ErrUnavailable)
		h.mu.Unlock()
		for range 4 {
			h.tickEngine(1)
			h.clock.Advance(24 * time.Hour)
		}
		h.wantRun(r.ID, StateRunning, "")
		if p := h.problem(r.ID); p != "" {
			t.Errorf("transient trouble showed %q", p)
		}
	})
}

// The skip reason states the model's actual answer, also under not.
func TestDecisionReasonStatesTheAnswer(t *testing.T) {
	h := newHarness(t)
	d := template(t, "triage")
	d.If = &workflow.Condition{All: []workflow.Condition{*d.If, {Not: &workflow.Condition{Ask: "Is this spam?", Threshold: 0.5}}}}
	h.save(d)
	h.decider.answers = map[string]Answer{"Is this spam?": {Yes: true, Probability: 0.95, Reason: "It sells things."}}
	is := h.issue("alice", "Buy now", "Cheap.")
	h.handle(issueEvent(forge.EventIssueOpened, is))
	h.settle()
	r := h.wantRun(h.only().ID, StateSkipped, StateSkipped)
	if !strings.Contains(r.Reason, "answered yes") || strings.Contains(r.Reason, "answered no") {
		t.Errorf("reason %q, want the yes the model gave", r.Reason)
	}
}

// A condition that cannot be evaluated is logged, not taken for a plain no.
func TestFreeCheckErrorIsLogged(t *testing.T) {
	h := newHarness(t)
	d := yamlDef(t, noteFlow)
	d.If = &workflow.Condition{Field: "item.title", Is: &workflow.Value{V: "Note"}}
	w := h.save(d)
	// A stored definition the evaluator cannot read: a check without an
	// operator, which Save would refuse.
	var raw string
	if err := h.db.QueryRowContext(t.Context(), `SELECT definition FROM workflow_versions WHERE workflow_id = ?`, w.ID).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatal(err)
	}
	m["if"] = map[string]any{"field": "item.number"}
	b, _ := json.Marshal(m)
	if _, err := h.db.ExecContext(t.Context(), `UPDATE workflow_versions SET definition = ? WHERE workflow_id = ?`, string(b), w.ID); err != nil {
		t.Fatal(err)
	}
	h.rebuild()
	is := h.issue("alice", "Note", "")
	h.handle(h.command(forge.IssueSubject(is.Number), "maint", "/oak note"))
	h.mu.Lock()
	logs := h.logs.String()
	h.mu.Unlock()
	if !strings.Contains(logs, "no operator") {
		t.Errorf("the evaluation error was not logged:\n%s\n%s\n%d runs", logs, b, len(h.runs()))
	}
}
