package engine

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge/forgetest"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// The built-in templates, each driven with fake steps to every
// ending it can reach.

func (h *harness) pull(author string) forge.PullRequest {
	return h.forge.AddPull(repoA, forge.PullRequest{Title: "Add", Author: forge.User{Login: author}, HeadSHA: "h1",
		HeadRef: "feature", State: forge.StateOpen})
}

// wantFinally checks which finally steps ran (done) and which were
// skipped, by index.
func (h *harness) wantFinally(runID string, want map[string]string) {
	h.t.Helper()
	got := map[string]string{}
	for _, s := range h.steps(runID) {
		if strings.HasPrefix(s.Path, "finally") {
			got[s.Path] = s.State
		}
	}
	for p, st := range want {
		if got[p] != st {
			h.t.Errorf("%s is %q, want %q (all: %v)", p, got[p], st, got)
		}
	}
	for p, st := range got {
		if _, ok := want[p]; !ok && st != StateSkipped {
			h.t.Errorf("%s is %q, want skipped", p, st)
		}
	}
}

// wantEnded checks that the fix templates' one finally status ran, with
// the unassign step only after a stop, and that it saw how the run ended:
// its outcome and the type of the step it ended at, which is all the step
// works the status line out from.
func (h *harness) wantEnded(runID, outcome, uses string) {
	h.t.Helper()
	want := map[string]string{"finally[0]": StateDone}
	if outcome == "stopped" {
		want["finally[1]"] = StateDone
	}
	h.wantFinally(runID, want)
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, env := range slices.Backward(h.ran) {
		if env.Run.ID != runID || env.Inputs["status"] != "run_ended" {
			continue
		}
		run, _ := env.Data["run"].(map[string]any)
		if run["outcome"] != outcome || (run["uses"] != nil || uses != "") && run["uses"] != uses {
			h.t.Errorf("the run_ended status saw run %v, want outcome %q at a step of type %q", run, outcome, uses)
		}
		return
	}
	h.t.Errorf("no run_ended status ran for run %s", runID)
}

func (h *harness) wantStep(runID, stepID, state, outcome string) RunStep {
	h.t.Helper()
	rows := h.stepRows(runID, stepID)
	if len(rows) == 0 {
		h.t.Fatalf("no row for step %s; steps: %s", stepID, h.describe(runID))
	}
	last := rows[0]
	for _, r := range rows[1:] {
		if iterationLess(last.Iteration, r.Iteration) {
			last = r
		}
	}
	if last.State != state || (outcome != "" && last.Outcome != outcome) {
		h.t.Fatalf("step %s is %s/%s (%q), want %s/%s; steps: %s", stepID, last.State, last.Outcome, last.Error, state, outcome,
			h.describe(runID))
	}
	return last
}

func (h *harness) reactions(s forge.Subject) []forge.Reaction {
	var out []forge.Reaction
	for _, r := range h.forge.Reactions(repoA) {
		if r.Target.Subject == s {
			out = append(out, r.Reaction)
		}
	}
	return out
}

func TestTemplateReview(t *testing.T) {
	for _, id := range []string{"review", "review-request-changes"} {
		t.Run(id+"/done by command", func(t *testing.T) {
			h := newHarness(t)
			h.save(template(t, id))
			p := h.pull("alice")
			ev := h.command(forge.PullSubject(p.Number), "maint", "/oak review")
			h.handle(ev)
			h.settle()
			r := h.wantRun(h.only().ID, StateDone, StateDone)
			if r.Automatic {
				t.Error("a command's run is automatic")
			}
			h.wantStep(r.ID, "post", StateDone, "")
			if got := h.reactions(forge.PullSubject(p.Number)); len(got) != 1 || got[0] != forge.ReactionEyes {
				t.Errorf("reactions = %v, want eyes", got)
			}
			h.wantEffectsOnce()
		})
		t.Run(id+"/done by review request", func(t *testing.T) {
			h := newHarness(t)
			h.save(template(t, id))
			p := h.pull("alice")
			h.handle(pullEvent(forge.EventPullReviewRequested, p))
			h.settle()
			r := h.wantRun(h.only().ID, StateDone, StateDone)
			if !r.Automatic {
				t.Error("a review request's run is manual")
			}
			if got := h.reactions(forge.PullSubject(p.Number)); len(got) != 1 || got[0] != forge.ReactionThumbsUp {
				t.Errorf("reactions = %v, want thumbs-up", got)
			}
		})
		t.Run(id+"/failed then retried", func(t *testing.T) {
			h := newHarness(t)
			h.save(template(t, id))
			h.results["review.run"] = func(int) string { return failJob }
			p := h.pull("alice")
			h.handle(h.command(forge.PullSubject(p.Number), "maint", "/oak review"))
			h.settle()
			r := h.wantRun(h.only().ID, StateFailed, StateFailed)
			if r.Reason == "" || r.EndStep != "review" {
				t.Errorf("reason %q at %q", r.Reason, r.EndStep)
			}
			delete(h.results, "review.run")
			if _, err := h.e.Retry(t.Context(), r.ID); err != nil {
				t.Fatal(err)
			}
			h.settle()
			h.wantRun(r.ID, StateDone, StateDone)
		})
		t.Run(id+"/replaced by a newer head", func(t *testing.T) {
			h := newHarness(t)
			h.save(template(t, id))
			p := h.pull("alice")
			h.handle(h.command(forge.PullSubject(p.Number), "maint", "/oak review"))
			h.do(func(e *Engine) error { return e.Tick(t.Context()) })
			first := h.only()
			p = h.forge.PushPull(repoA, p.Number, "h2")
			h.handle(h.command(forge.PullSubject(p.Number), "maint", "/oak review"))
			h.settle()
			h.wantRun(first.ID, StateCancelled, "replaced")
			var newer Run
			for _, r := range h.runs() {
				if r.ID != first.ID {
					newer = r
				}
			}
			h.wantRun(newer.ID, StateDone, StateDone)
			if h.callCount("review.post") != 1 {
				t.Errorf("review.post ran %d times", h.callCount("review.post"))
			}
		})
		t.Run(id+"/nothing for the assistant's own pull request or an outsider", func(t *testing.T) {
			h := newHarness(t)
			h.save(template(t, id))
			own := h.pull("oak-bot[bot]")
			h.handle(h.command(forge.PullSubject(own.Number), "maint", "/oak review"))
			other := h.pull("alice")
			h.handle(h.command(forge.PullSubject(other.Number), "outsider", "/oak review"))
			h.settle()
			if rs := h.runs(); len(rs) != 0 {
				t.Fatalf("%d runs", len(rs))
			}
			if got := h.reactions(forge.PullSubject(other.Number)); len(got) != 0 {
				t.Errorf("outsider's command got %v", got)
			}
			if got := h.reactions(forge.PullSubject(own.Number)); len(got) != 1 || got[0] != forge.ReactionConfused {
				t.Errorf("refused command got %v, want confused", got)
			}
		})
	}
}

func TestTemplateTriage(t *testing.T) {
	for _, id := range []string{"triage", "triage-with-writes"} {
		t.Run(id+"/bug starts enrichment", func(t *testing.T) {
			h := newHarness(t)
			h.save(template(t, id))
			h.save(template(t, "enrichment"))
			is := h.issue("alice", "Crash", "It crashes.")
			h.handle(issueEvent(forge.EventIssueOpened, is))
			h.settle()
			rs := h.runs()
			if len(rs) != 2 {
				t.Fatalf("%d runs, want triage and enrichment", len(rs))
			}
			var tri, enr Run
			for _, r := range rs {
				if r.ParentRunID == "" {
					tri = r
				} else {
					enr = r
				}
			}
			h.wantRun(tri.ID, StateDone, StateDone)
			h.wantStep(tri.ID, "enrich", StateDone, "")
			h.wantRun(enr.ID, StateDone, StateDone)
			if enr.ParentRunID != tri.ID || enr.Automatic {
				t.Errorf("enrichment run %+v", enr)
			}
			if id == "triage-with-writes" {
				h.wantStep(tri.ID, "labels", StateDone, "")
				h.wantStep(tri.ID, "assign", StateDone, "")
				h.wantStep(tri.ID, "issue_type", StateDone, "")
			}
			h.wantEffectsOnce()
		})
		t.Run(id+"/not a bug, no assignee", func(t *testing.T) {
			h := newHarness(t)
			h.save(template(t, id))
			h.results["triage.run"] = func(int) string {
				return `{"outputs":{"result":{},"type":"feature","confidence":0.9,"labels":[],"draft":{"type":"feature"}}}`
			}
			is := h.issue("alice", "Idea", "Add a thing.")
			h.handle(issueEvent(forge.EventIssueOpened, is))
			h.settle()
			r := h.wantRun(h.only().ID, StateDone, StateDone)
			h.wantStep(r.ID, "enrich", StateSkipped, "")
			h.wantStep(r.ID, "comment", StateDone, "")
			if id == "triage-with-writes" {
				h.wantStep(r.ID, "assign", StateSkipped, "")
				h.wantStep(r.ID, "issue_type", StateSkipped, "")
			}
		})
		t.Run(id+"/failed", func(t *testing.T) {
			h := newHarness(t)
			h.save(template(t, id))
			h.results["triage.run"] = func(int) string { return failJob }
			is := h.issue("alice", "Crash", "It crashes.")
			h.handle(issueEvent(forge.EventIssueOpened, is))
			h.settle()
			h.wantRun(h.only().ID, StateFailed, StateFailed)
		})
	}
}

func TestTemplateEnrichment(t *testing.T) {
	for _, id := range []string{"enrichment", "enrichment-verdict-label"} {
		t.Run(id+"/bug label", func(t *testing.T) {
			h := newHarness(t)
			h.save(template(t, id))
			is := h.issue("alice", "Crash", "It crashes.", "bug")
			h.handle(issueEvent(forge.EventIssueOpened, is))
			h.settle()
			r := h.wantRun(h.only().ID, StateDone, StateDone)
			h.wantStep(r.ID, "comment", StateDone, "")
			// once_per item: an edit of the same issue starts nothing.
			h.handle(issueEvent(forge.EventIssueUpdated, is))
			h.settle()
			if n := len(h.runs()); n != 1 {
				t.Fatalf("%d runs after an update", n)
			}
		})
		t.Run(id+"/no label, no run; command runs", func(t *testing.T) {
			h := newHarness(t)
			h.save(template(t, id))
			is := h.issue("alice", "Odd", "Something.")
			h.handle(issueEvent(forge.EventIssueOpened, is))
			h.settle()
			if n := len(h.runs()); n != 0 {
				t.Fatalf("%d runs without the label", n)
			}
			h.handle(h.command(forge.IssueSubject(is.Number), "maint", "/oak enrich"))
			// A second command while the first run is live takes its place
			// (if_running: replace), so a command is never lost behind an
			// automatic run; after it, it runs again (once_per: event).
			h.handle(h.command(forge.IssueSubject(is.Number), "maint", "/oak enrich"))
			h.settle()
			rs := h.runs()
			if len(rs) != 2 {
				t.Fatalf("%d runs, want the first replaced by the second", len(rs))
			}
			states := map[string]int{}
			for _, r := range rs {
				states[r.State]++
			}
			if states[StateCancelled] != 1 || states[StateDone] != 1 {
				t.Fatalf("run states %v, want one replaced and one done", states)
			}
			h.handle(h.command(forge.IssueSubject(is.Number), "maint", "/oak enrich"))
			h.settle()
			if n := len(h.runs()); n != 3 {
				t.Fatalf("%d runs, want one per command", n)
			}
		})
		t.Run(id+"/failed", func(t *testing.T) {
			h := newHarness(t)
			h.save(template(t, id))
			h.results["enrich.run"] = func(int) string { return failJob }
			is := h.issue("alice", "Crash", "It crashes.", "bug")
			h.handle(issueEvent(forge.EventIssueOpened, is))
			h.settle()
			h.wantRun(h.only().ID, StateFailed, StateFailed)
		})
	}
}

// startFix assigns the assistant to a new issue and settles.
func (h *harness) startFix(id string) (forge.Issue, Run) {
	h.t.Helper()
	h.save(template(h.t, id))
	is := h.issue("alice", "Crash", "It crashes.")
	is = h.forge.UpdateIssue(repoA, is.Number, func(i *forge.Issue) { i.Assignees = []string{"oak-bot[bot]"} })
	h.handle(issueEvent(forge.EventIssueAssigned, is))
	h.settle()
	return is, h.only()
}

func TestTemplatePlanFix(t *testing.T) {
	t.Run("revise then expire", func(t *testing.T) {
		h := newHarness(t)
		is, r := h.startFix("plan-fix")
		h.wantRun(r.ID, StateWaiting, "")
		if got := h.reactions(forge.IssueSubject(is.Number)); len(got) != 1 || got[0] != forge.ReactionThumbsUp {
			t.Errorf("assignment got %v, want thumbs-up", got)
		}
		h.handle(h.command(forge.IssueSubject(is.Number), "maint", "/oak fix use a map"))
		h.settle()
		h.wantRun(r.ID, StateWaiting, "")
		if n := len(h.stepRows(r.ID, "plan")); n != 2 {
			t.Fatalf("%d plans, want 2", n)
		}
		h.clock.Advance(15 * 24 * time.Hour)
		h.settle()
		h.wantRun(r.ID, StateDone, StateDone)
		h.wantStep(r.ID, "planning", StateDone, "until")
		h.wantEnded(r.ID, StateDone, "")
	})
	t.Run("cannot plan", func(t *testing.T) {
		h := newHarness(t)
		h.results["fix.plan"] = func(int) string {
			return `{"outcome":"cannot_plan","outputs":{"plan":{},"reason":"The issue says nothing."}}`
		}
		_, r := h.startFix("plan-fix")
		r = h.wantRun(r.ID, StateDone, "cannot_plan")
		if r.Reason != "The issue says nothing." {
			t.Errorf("reason %q", r.Reason)
		}
	})
	t.Run("stopped", func(t *testing.T) {
		h := newHarness(t)
		is, r := h.startFix("plan-fix")
		h.handle(h.command(forge.IssueSubject(is.Number), "maint", "/oak stop"))
		h.settle()
		h.wantRun(r.ID, StateCancelled, "stopped")
		h.wantEnded(r.ID, "stopped", "")
	})
	t.Run("issue closed", func(t *testing.T) {
		h := newHarness(t)
		is, r := h.startFix("plan-fix")
		is = h.forge.UpdateIssue(repoA, is.Number, func(i *forge.Issue) { i.State = forge.StateClosed })
		h.handle(issueEvent(forge.EventIssueClosed, is))
		h.settle()
		h.wantRun(r.ID, StateCancelled, "issue_closed")
		h.wantEnded(r.ID, "issue_closed", "")
	})
	t.Run("plan failed", func(t *testing.T) {
		h := newHarness(t)
		h.results["fix.plan"] = func(int) string { return failJob }
		_, r := h.startFix("plan-fix")
		h.wantRun(r.ID, StateFailed, StateFailed)
		h.wantEnded(r.ID, StateFailed, "fix.plan")
	})
}

// approve gives the plan comment a thumbs-up from login and settles.
func (h *harness) approve(runID, login string) {
	h.t.Helper()
	post := h.wantStep(runID, "post", StateDone, "")
	id, _ := post.Outputs["comment"].(map[string]any)["id"].(int64)
	h.forge.React(repoA, id, login, forge.ReactionThumbsUp)
	h.polled()
	h.settle()
}

// openedPull is the pull request the run's pr step opened.
func (h *harness) openedPull(runID string) forge.PullRequest {
	h.t.Helper()
	pr := h.wantStep(runID, "pr", StateDone, "")
	n, _ := pr.Outputs["number"].(int64)
	p, err := h.forge.GetPull(h.t.Context(), repoA, int(n))
	if err != nil {
		h.t.Fatal(err)
	}
	return p
}

func (h *harness) closePull(p forge.PullRequest, merged bool) {
	p = h.forge.UpdatePull(repoA, p.Number, func(pr *forge.PullRequest) { pr.State = forge.StateClosed; pr.Merged = merged })
	h.handle(pullEvent(forge.EventPullClosed, p))
	h.settle()
}

func TestTemplateFixIssue(t *testing.T) {
	t.Run("approved, feedback, merged", func(t *testing.T) {
		h := newHarness(t)
		_, r := h.startFix("fix-with-approval")
		h.wantRun(r.ID, StateWaiting, "")
		h.approve(r.ID, "maint")
		h.wantStep(r.ID, "approval", StateDone, "approved")
		h.wantStep(r.ID, "code", StateDone, "")
		p := h.openedPull(r.ID)
		h.wantRun(r.ID, StateWaiting, "")
		if h.waitingAt(r.ID) != "review" {
			t.Fatalf("waits at %q", h.waitingAt(r.ID))
		}
		h.forge.AddFeedback(repoA, p.Number, forge.Feedback{Kind: forge.FeedbackInline, Author: "maint", Body: "Rename it.", Path: "main.go", Line: 1})
		h.polled()
		h.settle()
		h.wantStep(r.ID, "push", StateDone, "pushed")
		// The same feedback does not count twice.
		h.polled()
		h.settle()
		if n := len(h.stepRows(r.ID, "revise")); n != 1 {
			t.Fatalf("%d feedback rounds, want 1", n)
		}
		h.closePull(p, true)
		h.wantRun(r.ID, StateDone, StateDone)
		h.wantStep(r.ID, "ended", StateDone, "")
		h.wantEnded(r.ID, StateDone, "")
		h.wantEffectsOnce()
	})
	t.Run("approved by command, closed, hand over after five rounds", func(t *testing.T) {
		h := newHarness(t)
		is, r := h.startFix("fix-with-approval")
		h.handle(h.command(forge.IssueSubject(is.Number), "maint", "/oak approve"))
		h.settle()
		p := h.openedPull(r.ID)
		for i := range 6 {
			h.handle(h.command(forge.PullSubject(p.Number), "maint", "/oak fix round"))
			h.settle()
			if i < 5 {
				h.wantStep(r.ID, "revise", StateDone, "")
			}
		}
		h.wantStep(r.ID, "hand_over", StateDone, "")
		doneRounds := func() int {
			n := 0
			for _, s := range h.stepRows(r.ID, "revise") {
				if s.State == StateDone {
					n++
				}
			}
			return n
		}
		if n := doneRounds(); n != 5 {
			t.Fatalf("%d feedback rounds, want 5 before the hand-over: %s", n, h.describe(r.ID))
		}
		if h.waitingAt(r.ID) != "handed" {
			t.Fatalf("waits at %q after the hand-over, want handed", h.waitingAt(r.ID))
		}
		// Later comments start no round and use up nothing.
		h.handle(h.command(forge.PullSubject(p.Number), "maint", "/oak fix more"))
		h.settle()
		if n := doneRounds(); n != 5 {
			t.Fatalf("%d feedback rounds after the hand-over, want 5", n)
		}
		h.closePull(p, false)
		h.wantRun(r.ID, StateDone, StateDone)
		h.wantStep(r.ID, "ended", StateDone, "")
	})
	t.Run("revised until the rounds are used up, never approved", func(t *testing.T) {
		h := newHarness(t)
		is, r := h.startFix("fix-with-approval")
		for range 20 {
			h.handle(h.command(forge.IssueSubject(is.Number), "maint", "/oak fix differently"))
			h.settle()
		}
		// Revisions are no approval: nothing may be built.
		if n := h.callCount("forge.open_pull"); n != 0 {
			t.Fatalf("opened %d pull requests without an approval: %s", n, h.describe(r.ID))
		}
		if rows := h.stepRows(r.ID, "code"); len(rows) != 0 {
			t.Fatalf("the plan was built without an approval: %s", h.describe(r.ID))
		}
		got := h.wantRun(r.ID, StateCancelled, "not_approved")
		if got.Reason == "" || got.EndStep != "not_approved" {
			t.Errorf("reason %q at %q", got.Reason, got.EndStep)
		}
		h.wantEnded(r.ID, "not_approved", "")
	})
	t.Run("blocked", func(t *testing.T) {
		h := newHarness(t)
		h.results["fix.implement"] = func(int) string {
			return `{"outcome":"blocked","outputs":{"reason":"The code is generated."}}`
		}
		is, r := h.startFix("fix-with-approval")
		h.handle(h.command(forge.IssueSubject(is.Number), "maint", "/oak approve"))
		h.settle()
		h.wantRun(r.ID, StateFailed, "blocked")
		h.wantEnded(r.ID, "blocked", "")
	})
	t.Run("expired", func(t *testing.T) {
		h := newHarness(t)
		_, r := h.startFix("fix-with-approval")
		h.clock.Advance(15 * 24 * time.Hour)
		h.settle()
		h.wantRun(r.ID, StateCancelled, "timeout")
		h.wantEnded(r.ID, "timeout", "")
	})
	t.Run("stopped on the pull request", func(t *testing.T) {
		h := newHarness(t)
		is, r := h.startFix("fix-with-approval")
		h.handle(h.command(forge.IssueSubject(is.Number), "maint", "/oak approve"))
		h.settle()
		p := h.openedPull(r.ID)
		h.handle(h.command(forge.PullSubject(p.Number), "maint", "/oak stop"))
		h.settle()
		r = h.wantRun(r.ID, StateCancelled, "stopped")
		h.wantEnded(r.ID, "stopped", "")
		if got := h.reactions(forge.PullSubject(p.Number)); len(got) != 1 || got[0] != forge.ReactionThumbsUp {
			t.Errorf("stop got %v, want thumbs-up", got)
		}
	})
	t.Run("pull request failed to open", func(t *testing.T) {
		h := newHarness(t)
		h.behave["forge.open_pull"] = failAction
		is, r := h.startFix("fix-with-approval")
		h.handle(h.command(forge.IssueSubject(is.Number), "maint", "/oak approve"))
		h.settle()
		h.wantRun(r.ID, StateFailed, StateFailed)
		h.wantEnded(r.ID, StateFailed, "forge.open_pull")
	})
}

func TestTemplateFixNow(t *testing.T) {
	t.Run("built without an approval", func(t *testing.T) {
		h := newHarness(t)
		is, r := h.startFix("fix-now")
		p := h.openedPull(r.ID)
		h.wantRun(r.ID, StateWaiting, "")
		if !r.Automatic {
			t.Error("an assignment's run is manual")
		}
		h.wantStep(r.ID, "planning", StateDone, workflow.OutcomeMax)
		// Closing the issue once the pull request is open leaves the run be:
		// people often close it by hand before they merge.
		is = h.forge.UpdateIssue(repoA, is.Number, func(i *forge.Issue) { i.State = forge.StateClosed })
		h.handle(issueEvent(forge.EventIssueClosed, is))
		h.settle()
		h.wantRun(r.ID, StateWaiting, "")
		h.closePull(p, false)
		h.wantRun(r.ID, StateDone, StateDone)
		h.wantStep(r.ID, "ended", StateDone, "")
		h.wantEnded(r.ID, StateDone, "")
	})
	t.Run("issue closed while it plans", func(t *testing.T) {
		h := newHarness(t)
		h.save(template(t, "fix-now"))
		is := h.issue("alice", "Crash", "It crashes.")
		is = h.forge.UpdateIssue(repoA, is.Number, func(i *forge.Issue) { i.Assignees = []string{"oak-bot[bot]"} })
		h.handle(issueEvent(forge.EventIssueAssigned, is))
		// One tick queues the plan's job; it is still running when the
		// issue is closed.
		h.do(func(e *Engine) error { return e.Tick(t.Context()) })
		r := h.only()
		if rows := h.stepRows(r.ID, "plan"); len(rows) != 1 || rows[0].JobID == "" {
			t.Fatalf("plan rows = %+v", rows)
		}
		is = h.forge.UpdateIssue(repoA, is.Number, func(i *forge.Issue) { i.State = forge.StateClosed })
		h.handle(issueEvent(forge.EventIssueClosed, is))
		h.settle()
		h.wantRun(r.ID, StateCancelled, "issue_closed")
		h.wantEnded(r.ID, "issue_closed", "fix.plan")
		if h.calls["forge.open_pull"] != 0 {
			t.Error("a cancelled run opened a pull request")
		}
	})
}

var _ = forgetest.Kind

// TestChangesOnThePinnedCommit: the engine keeps the commit an editing job
// was started on and fails the step when the change set says it was made
// on another one, whatever the runner claims, or when no commit was pinned
// to compare with; on the pinned commit it goes through.
func TestChangesOnThePinnedCommit(t *testing.T) {
	for _, tt := range []struct {
		pin   string
		state string
	}{
		{"base1", StateDone},
		{"another", StateFailed},
		{noPin, StateFailed},
	} {
		t.Run(tt.pin, func(t *testing.T) {
			h := newHarness(t)
			h.checkout = tt.pin
			_, r := h.startFix("fix-with-approval")
			h.approve(r.ID, "maint")
			code := h.stepRows(r.ID, "code")
			if len(code) != 1 || code[0].State != tt.state {
				t.Fatalf("code rows = %+v", code)
			}
			if tt.state == StateFailed {
				if code[0].Error != "The change was made on another commit than the one the job was started on." {
					t.Errorf("error = %q", code[0].Error)
				}
				if h.calls["forge.open_pull"] != 0 {
					t.Error("a change on the wrong commit reached open_pull")
				}
			}
		})
	}
}
