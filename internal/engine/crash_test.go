package engine

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// crashScenario is the longest flow: fix issue in apply mode with a
// revision, an approval by thumbs-up, a pull request, a feedback round and
// the merge, next to triage starting enrichment.
func crashScenario(h *harness) (fixRun string) {
	h.save(template(h.t, "fix-issue-apply"))
	is := h.issue("alice", "Crash", "It crashes.")
	is = h.forge.UpdateIssue(repoA, is.Number, func(i *forge.Issue) { i.Assignees = []string{"oak-bot[bot]"} })
	h.handle(issueEvent(forge.EventIssueAssigned, is))
	h.settle()
	runID := h.only().ID
	h.handle(h.command(forge.IssueSubject(is.Number), "maint", "/oak fix with a test"))
	h.settle()
	h.approve(runID, "maint")
	p := h.openedPull(runID)
	h.forge.AddFeedback(repoA, p.Number, forge.Feedback{Kind: forge.FeedbackInline, Author: "maint", Body: "Rename it.", Path: "main.go", Line: 1})
	h.polled()
	h.settle()
	h.closePull(p, true)
	return runID
}

func (h *harness) wantScenarioDone(runID string) {
	h.t.Helper()
	h.wantRun(runID, StateDone, StateDone)
	h.wantStep(runID, "merged", StateDone, "")
	if n := h.doneRows(runID, "plan"); n != 2 {
		h.t.Errorf("%d plan rows, want 2", n)
	}
	if n := h.doneRows(runID, "revise"); n != 1 {
		h.t.Errorf("%d feedback rounds, want 1", n)
	}
	h.wantEffectsOnce()
	// One job per agent step row: a crash between queuing a job and
	// recording it finds the job by its key.
	var rows, jobsN, dup int
	if err := h.db.QueryRowContext(h.t.Context(), `SELECT
		(SELECT COUNT(*) FROM run_steps WHERE job_key != ''),
		(SELECT COUNT(*) FROM jobs WHERE owner = 'engine'),
		(SELECT COUNT(*) FROM (SELECT dedupe_key FROM jobs GROUP BY dedupe_key HAVING COUNT(*) > 1))`).Scan(&rows, &jobsN, &dup); err != nil {
		h.t.Fatal(err)
	}
	if rows != jobsN || dup != 0 {
		h.t.Errorf("%d agent rows, %d jobs, %d duplicated keys", rows, jobsN, dup)
	}
	if n := h.pullsAdded(); n != 1 {
		h.t.Errorf("%d pull requests opened, want 1", n)
	}
	// Every kept change set was released once its consumer finished.
	var held int
	if err := h.db.QueryRowContext(h.t.Context(), `SELECT COUNT(*) FROM run_jobs WHERE changes IN ('held', 'release') OR (retired = 1 AND cancelled = 0)`).Scan(&held); err != nil {
		h.t.Fatal(err)
	}
	if held != 0 {
		h.t.Errorf("%d change sets still kept after the run ended", held)
	}
}

// pullsAdded counts the pull requests the fake open_pull step added.
func (h *harness) pullsAdded() int {
	n := 0
	for i := 1; i < 50; i++ {
		p, err := h.forge.GetPull(h.t.Context(), repoA, i)
		if err == nil && p.Author.Login == "oak-bot[bot]" {
			n++
		}
	}
	return n
}

func TestCrashScenarioWithoutCrash(t *testing.T) {
	h := newHarness(t)
	h.wantScenarioDone(crashScenario(h))
}

// TestCrashAtEveryPoint stops the engine at each database write and each
// step call of the scenario in turn, rebuilds it on the same database and
// lets the poller redeliver and the tick come back. The run must end the
// same way with every external write made once.
func TestCrashAtEveryPoint(t *testing.T) {
	probe := newHarness(t)
	var points []string
	var mu sync.Mutex
	probe.hook = func(p string) { mu.Lock(); points = append(points, p); mu.Unlock() }
	probe.rebuild()
	crashScenario(probe)
	if len(points) < 50 {
		t.Fatalf("only %d crash points", len(points))
	}
	kinds := map[string]bool{}
	for _, p := range points {
		kinds[p] = true
	}
	for _, want := range []string{"db:insert-step", "db:claim", "db:complete-step", "db:open-wait", "db:consume-wait",
		"db:start-run", "job:enqueue", "db:job-id", "step:fix.post_plan:run", "step:fix.post_plan:ran",
		"step:fix.plan:finalize", "step:forge.open_pull:ran", "db:finish-repeat", "db:end-run", "job:release"} {
		if !kinds[want] {
			t.Errorf("the scenario never reaches %s", want)
		}
	}
	for i, point := range points {
		t.Run(fmt.Sprintf("%03d %s", i, point), func(t *testing.T) {
			t.Parallel()
			h := newHarness(t)
			var mu sync.Mutex
			n := 0
			crashed := ""
			h.hook = func(p string) {
				mu.Lock()
				n++
				hit := n == i+1
				if hit {
					crashed = p
				}
				mu.Unlock()
				if hit {
					panic(crash{point: p})
				}
			}
			h.rebuild()
			runID := crashScenario(h)
			if crashed == "" {
				t.Fatalf("never crashed at %s", point)
			}
			h.wantScenarioDone(runID)
		})
	}
}

func (h *harness) doneRows(runID, stepID string) int {
	n := 0
	for _, s := range h.stepRows(runID, stepID) {
		if s.State == StateDone {
			n++
		}
	}
	return n
}

// crashScenarioB covers what the first scenario does not reach: a stored
// decision, an early command, a wait's timeout, a cancel with finally and
// a retried action, an end step and a failed step.
func crashScenarioB(h *harness) (runs []string) {
	h.decider.answers = map[string]Answer{"Is this a real bug report?": {Yes: true, Probability: 0.9}}
	d := template(h.t, "fix-issue")
	d.If = &workflow.Condition{All: []workflow.Condition{*d.If, {Ask: "Is this a real bug report?", Threshold: 0.7}}}
	h.save(d)
	tries := 0
	h.behave["forge.unassign_assistant"] = func(context.Context, steps.Env, *steps.Claim) (steps.Result, error) {
		h.mu.Lock()
		defer h.mu.Unlock()
		tries++
		if tries == 1 {
			return steps.Result{}, fmt.Errorf("unassign: %w", forge.ErrUnavailable)
		}
		return steps.Result{}, nil
	}
	start := func() (forge.Issue, string) {
		is := h.issue("alice", "Crash", "It crashes.")
		h.handle(h.command(forge.IssueSubject(is.Number), "maint", "/oak fix"))
		h.do(func(e *Engine) error { return e.Tick(h.t.Context()) })
		var id string
		for _, r := range h.runs() {
			if r.Subject.Number == is.Number {
				id = r.ID
			}
		}
		return is, id
	}

	// Early command while the plan is written, then the wait times out.
	is1, r1 := start()
	h.handle(h.command(forge.IssueSubject(is1.Number), "maint", "/oak fix also the docs"))
	h.settle()
	h.clock.Advance(15 * 24 * time.Hour)
	h.settle()

	// Stopped while waiting; finally's unassign is retried once.
	is2, r2 := start()
	h.settle()
	h.handle(h.command(forge.IssueSubject(is2.Number), "maint", "/oak stop"))
	h.settle()
	h.clock.Advance(time.Minute)
	h.settle()

	// The end step.
	h.results["fix.plan"] = func(int) string {
		return `{"outcome":"cannot_plan","outputs":{"plan":{},"reason":"Nothing to plan."}}`
	}
	_, r3 := start()
	h.settle()

	// A failed step.
	h.behave["fix.post_plan"] = failAction
	delete(h.results, "fix.plan")
	_, r4 := start()
	h.settle()
	return []string{r1, r2, r3, r4}
}

func (h *harness) wantScenarioBDone(runs []string) {
	h.t.Helper()
	h.wantRun(runs[0], StateDone, StateDone)
	if n := h.doneRows(runs[0], "plan"); n != 2 {
		h.t.Errorf("%d plans in the first run, want 2 (the early command revises once)", n)
	}
	h.wantRun(runs[1], StateCancelled, "stopped")
	h.wantFinally(runs[1], map[string]string{"finally[0]": StateDone, "finally[1]": StateDone})
	h.wantRun(runs[2], StateDone, "cannot_plan")
	h.wantRun(runs[3], StateFailed, StateFailed)
	h.wantFinally(runs[3], map[string]string{"finally[2]": StateDone})
	h.wantEffectsOnce()
	var early int
	if err := h.db.QueryRowContext(h.t.Context(), `SELECT COUNT(*) FROM run_events WHERE use = 'early' AND used_at IS NOT NULL`).Scan(&early); err != nil {
		h.t.Fatal(err)
	}
	if early != 1 {
		h.t.Errorf("%d early commands used, want 1", early)
	}
}

func TestCrashScenarioBWithoutCrash(t *testing.T) {
	h := newHarness(t)
	h.wantScenarioBDone(crashScenarioB(h))
}

func TestCrashAtEveryPointB(t *testing.T) {
	probe := newHarness(t)
	var points []string
	var mu sync.Mutex
	probe.hook = func(p string) { mu.Lock(); points = append(points, p); mu.Unlock() }
	probe.rebuild()
	crashScenarioB(probe)
	kinds := map[string]bool{}
	for _, p := range points {
		kinds[p] = true
	}
	for _, want := range []string{"db:store-answer", "decide", "db:keep-early", "db:timeout-wait", "db:cancel-run",
		"db:retry-step", "db:end-step", "db:fail-step", "db:finish-finally"} {
		if !kinds[want] {
			t.Errorf("the scenario never reaches %s", want)
		}
	}
	for i, point := range points {
		t.Run(fmt.Sprintf("%03d %s", i, point), func(t *testing.T) {
			t.Parallel()
			h := newHarness(t)
			var mu sync.Mutex
			n := 0
			h.hook = func(p string) {
				mu.Lock()
				n++
				hit := n == i+1
				mu.Unlock()
				if hit {
					panic(crash{point: p})
				}
			}
			h.rebuild()
			h.wantScenarioBDone(crashScenarioB(h))
		})
	}
}

// docsWatchFlow opens a pull request in oak/docs from an issue of oak/app
// and answers feedback and "/oak fix" on it until it closes.
const docsWatchFlow = `
name: Docs
triggers:
  - repository:
      repositories: [fake:oak/app]
      events:
        - command: docs
          on: issue
steps:
  - id: code
    uses: agent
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
      max: 10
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
              fix:
                - command: fix
                  of: pr
                  early: true
              closed:
                - event: pull.closed
                  of: pr
            timeout: 30d
        - id: answer
          if:
            not:
              field: steps.review.outcome
              is: closed
          uses: agent
          with:
            prompt: Answer the review.
`

// crashScenarioC covers a pull request in another repository (commands,
// feedback and events reach the run through oak/docs), a command kept for
// a wait that opens later, and a retry after the run's end released a
// change set.
func crashScenarioC(h *harness) (runID string) {
	docs := h.addDocs()
	h.results["agent"] = func(int) string { return `{"changes":true,"outputs":{"output":{}}}` }
	h.behave["forge.open_pull"] = failAction
	h.save(yamlDef(h.t, docsWatchFlow))
	is := h.issue("maint", "Docs are wrong", "")
	h.handle(h.command(forge.IssueSubject(is.Number), "maint", "/oak docs"))
	h.settle()
	runID = h.only().ID
	h.mu.Lock()
	delete(h.behave, "forge.open_pull")
	h.mu.Unlock()
	h.do(func(e *Engine) error {
		_, err := e.Retry(h.t.Context(), runID)
		if isStateError(err) && h.run(runID).State != StateFailed {
			// A crash after the retry committed: it was taken.
			return nil
		}
		return err
	})
	h.settle()

	p, err := h.forge.GetPull(h.t.Context(), repoDocs, 1)
	if err != nil {
		h.t.Fatalf("no pull request in oak/docs: %v", err)
	}
	h.forge.AddFeedback(repoDocs, p.Number, forge.Feedback{Kind: forge.FeedbackInline, Author: "maint", Body: "Fix the link.", Path: "a", Line: 1})
	h.polledIn(docs)
	// The answer's job is queued but not done when the command comes, so
	// the command is kept for the next wait.
	h.tickEngine(1)
	cm := h.forge.AddComment(repoDocs, forge.PullSubject(p.Number), "maint", "/oak fix the title too")
	h.handleIn(docs, forge.Event{Kind: forge.EventCommentCreated, Subject: forge.PullSubject(p.Number), Comment: &cm})
	h.settle()
	p = h.forge.UpdatePull(repoDocs, p.Number, func(pr *forge.PullRequest) { pr.State = forge.StateClosed })
	h.handleIn(docs, pullEvent(forge.EventPullClosed, p))
	h.settle()
	return runID
}

func (h *harness) wantScenarioCDone(runID string) {
	h.t.Helper()
	h.wantRun(runID, StateDone, StateDone)
	outcomes := map[string]int{}
	for _, s := range h.stepRows(runID, "review") {
		if s.State == StateDone {
			outcomes[s.Outcome]++
		}
	}
	if outcomes["feedback"] != 1 || outcomes["fix"] != 1 || outcomes["closed"] != 1 {
		h.t.Errorf("review outcomes %v, want one feedback, one fix, one closed: %s", outcomes, h.describe(runID))
	}
	h.wantEffectsOnce()
	var early, open, live, kept int
	if err := h.db.QueryRowContext(h.t.Context(), `SELECT
		(SELECT COUNT(*) FROM run_events WHERE use = 'early' AND used_at IS NOT NULL),
		(SELECT COUNT(*) FROM run_events WHERE use = 'early' AND used_at IS NULL),
		(SELECT COUNT(*) FROM jobs WHERE owner = 'engine' AND state IN ('queued', 'launching', 'running')),
		(SELECT COUNT(*) FROM job_changes)`).Scan(&early, &open, &live, &kept); err != nil {
		h.t.Fatal(err)
	}
	if early != 1 || open != 0 {
		h.t.Errorf("%d early commands used and %d left, want 1 and 0", early, open)
	}
	if live != 0 || kept != 0 {
		h.t.Errorf("%d engine jobs still live and %d change sets kept after the run", live, kept)
	}
	var unclean int
	if err := h.db.QueryRowContext(h.t.Context(), `SELECT COUNT(*) FROM run_jobs WHERE changes IN ('held', 'release')
		OR (retired = 1 AND cancelled = 0)`).Scan(&unclean); err != nil {
		h.t.Fatal(err)
	}
	if unclean != 0 {
		h.t.Errorf("%d ledger entries not cleaned up", unclean)
	}
	if n := h.pullsAdded(); n != 0 {
		h.t.Errorf("%d pull requests opened in oak/app", n)
	}
	if pulls, _, _ := h.forge.ListOpenPulls(h.t.Context(), repoDocs); len(pulls) != 0 {
		h.t.Errorf("%d pull requests still open in oak/docs", len(pulls))
	}
	if _, err := h.forge.GetPull(h.t.Context(), repoDocs, 2); !errors.Is(err, forge.ErrNotFound) {
		h.t.Errorf("a second pull request in oak/docs: %v", err)
	}
}

func TestCrashScenarioCWithoutCrash(t *testing.T) {
	h := newHarness(t)
	h.wantScenarioCDone(crashScenarioC(h))
}

func TestCrashAtEveryPointC(t *testing.T) {
	probe := newHarness(t)
	var points []string
	var mu sync.Mutex
	probe.hook = func(p string) { mu.Lock(); points = append(points, p); mu.Unlock() }
	probe.rebuild()
	crashScenarioC(probe)
	kinds := map[string]bool{}
	for _, p := range points {
		kinds[p] = true
	}
	for _, want := range []string{"db:retry-run", "db:keep-early", "db:open-wait", "db:consume-wait", "job:release",
		"db:job-id", "step:forge.open_pull:ran"} {
		if !kinds[want] {
			t.Errorf("the scenario never reaches %s", want)
		}
	}
	for i, point := range points {
		t.Run(fmt.Sprintf("%03d %s", i, point), func(t *testing.T) {
			t.Parallel()
			h := newHarness(t)
			var mu sync.Mutex
			n := 0
			h.hook = func(p string) {
				mu.Lock()
				n++
				hit := n == i+1
				mu.Unlock()
				if hit {
					panic(crash{point: p})
				}
			}
			h.rebuild()
			h.wantScenarioCDone(crashScenarioC(h))
		})
	}
}
