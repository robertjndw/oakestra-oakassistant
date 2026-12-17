package e2e

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/agent/agenttest"
	"github.com/robertjndw/oakestra-oakassistant/internal/engine"
	"github.com/robertjndw/oakestra-oakassistant/internal/featurekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge/forgetest"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
	fixstep "github.com/robertjndw/oakestra-oakassistant/internal/steps/fix"
)

// before runs hook once before the first Run of the wrapped action.
type before struct {
	steps.ActionStep
	done *atomic.Bool
	hook func()
}

func (b before) Run(ctx context.Context, env steps.Env, claim *steps.Claim) (steps.Result, error) {
	if b.done.CompareAndSwap(false, true) {
		b.hook()
	}
	return b.ActionStep.Run(ctx, env, claim)
}

// foreignPush commits a change to branch as a person would, in the
// repository the runner clones, and moves the pull request's head.
func (f *flow) foreignPush(pr int, branch string) string {
	f.t.Helper()
	b, err := f.fake.GetBranch(f.t.Context(), repoA, branch)
	if err != nil {
		f.t.Fatal(err)
	}
	sha, err := commitInRepo(f.t.Context(), f.src, f.t.TempDir(), forgetest.FakeCommit{Parent: b.SHA, Branch: branch, Message: "by hand",
		Changed: []forge.FileChange{{Path: "NOTES.md", Mode: forge.ModeFile, Content: []byte("pushed by a person\n")}}})
	if err != nil {
		f.t.Fatal(err)
	}
	f.fake.SetBranch(repoA, branch, sha)
	f.fake.UpdatePull(repoA, pr, func(p *forge.PullRequest) { p.HeadSHA = sha })
	return sha
}

// review adds the maintainer's two kinds of feedback to pr.
func (f *flow) review(pr int, text string) (inline, review forge.Feedback) {
	inline = f.fake.AddFeedback(repoA, pr, forge.Feedback{Kind: forge.FeedbackInline, Author: "maintainer",
		Body: "Inline: " + text, Path: "main.go", Line: 3})
	review = f.fake.AddFeedback(repoA, pr, forge.Feedback{Kind: forge.FeedbackReview, Author: "maintainer",
		State: forge.ReviewChangesRequested, Body: "Review: " + text})
	return inline, review
}

// botReplies counts the assistant's answers to feedback id.
func (f *flow) botReplies(id int64) int {
	n := 0
	for _, r := range f.fake.Replies(repoA) {
		if r.To.ID == id {
			n++
		}
	}
	return n
}

// TestFlowFixMovedBranch has someone push to the bot's branch while a
// round's job runs: nothing is committed over it, no answer is posted on
// the stale commit, and the round is done again on the new head without
// anyone writing, answering each item once.
func TestFlowFixMovedBranch(t *testing.T) {
	var pushed atomic.Bool
	var f *flow
	var pr forge.PullRequest
	foreign := ""
	f = newFixFlow(t, flowOpts{wrap: func(id string, real steps.ActionStep) steps.ActionStep {
		if id != fixstep.PushStep {
			return real
		}
		return before{ActionStep: real, done: &pushed, hook: func() { foreign = f.foreignPush(pr.Number, pr.HeadRef) }}
	}})
	_, pr = approvedPull(t, f)
	inline, rev := f.review(pr.Number, "rename it")
	f.poll()
	f.settle()
	run := f.only()
	if n := len(f.fixJobs()[featurekit.PhaseFeedback]); n != 2 {
		t.Fatalf("feedback jobs = %d, want the round and its repeat\nlog:\n%s", n, f.logs.String())
	}
	pushes := f.rows(run, "push")
	if len(pushes) != 2 || pushes[0].Outcome != "moved" || pushes[1].Outcome != "pushed" {
		t.Fatalf("push rows = %+v", pushes)
	}
	commits := f.fake.Commits(repoA)
	if len(commits) != 2 || commits[1].Parent != foreign || commits[1].Branch != pr.HeadRef {
		t.Fatalf("commits = %+v (foreign %s)", commits, foreign)
	}
	if got := f.gitShow(pr.HeadRef, "NOTES.md"); got != "pushed by a person" {
		t.Errorf("the person's commit is gone: %q", got)
	}
	if n := f.botReplies(rev.ID); n != 1 {
		t.Errorf("replies to the review = %d", n)
	}
	thumbs := 0
	for _, r := range f.fake.Reactions(repoA) {
		if r.Target.CommentID == inline.ID && r.Reaction == forge.ReactionThumbsUp {
			thumbs++
		}
	}
	if thumbs != 1 {
		t.Errorf("thumbs-up on the inline comment = %d", thumbs)
	}
	f.wantRun(run, engine.StateWaiting)
}

// TestFlowFixFailedRound lets a round's job fail: nothing is answered,
// and the next round answers the items the failed one left with its own.
func TestFlowFixFailedRound(t *testing.T) {
	f := newFixFlow(t, flowOpts{})
	demo := agenttest.Demo(agenttest.DemoOptions{AreaFile: "main.go"})
	var failed atomic.Bool
	f.llm.Respond = func(req agenttest.Request, i int) agenttest.Turn {
		if fixPhaseOf(req) == featurekit.PhaseFeedback && !failed.Load() {
			if toolCalls(req) >= 1 {
				failed.Store(true)
				return agenttest.FinishTurn(`{"phase":"plan","plan":{"summary":"x","steps":[{"path":"a","change":"b"}]}}`)
			}
		}
		return demo(req, i)
	}
	_, pr := approvedPull(t, f)
	_, first := f.review(pr.Number, "first")
	f.poll()
	f.settle()
	run := f.only()
	if rows := f.rows(run, "revise"); len(rows) != 1 || rows[0].State != engine.StateFailed {
		t.Fatalf("revise rows = %+v", rows)
	}
	if len(f.fake.Replies(repoA)) != 0 || len(f.fake.Commits(repoA)) != 1 {
		t.Fatalf("the failed round wrote: replies %+v", f.fake.Replies(repoA))
	}
	_, second := f.review(pr.Number, "second")
	f.poll()
	f.settle()
	if f.botReplies(first.ID) != 1 || f.botReplies(second.ID) != 1 {
		t.Errorf("replies = %+v", f.fake.Replies(repoA))
	}
	ps := f.prompts(featurekit.PhaseFeedback)
	last := ps[len(ps)-1]
	if !strings.Contains(last, "Review: first") || !strings.Contains(last, "Review: second") {
		t.Errorf("the second round's prompt lacks an item:\n%s", last)
	}
	// The failed round does not count toward the hand-over.
	pushes := f.rows(run, "push")
	if p := pushes[len(pushes)-1]; p.Outputs["rounds"] != float64(1) && p.Outputs["rounds"] != int64(1) {
		t.Errorf("rounds after one published round = %v", p.Outputs["rounds"])
	}
	// Nothing is answered twice.
	answers := len(f.fake.Replies(repoA))
	f.poll()
	f.settle()
	if n := len(f.fake.Replies(repoA)); n != answers {
		t.Errorf("replies after a quiet poll = %d", n)
	}
}

// TestFlowFixHandOver hands over after max_feedback_rounds published
// rounds, once: later feedback and commands start nothing, and merging
// still ends the run with its status.
func TestFlowFixHandOver(t *testing.T) {
	f := newFixFlow(t, flowOpts{})
	f.save(fixFlowDef(t, "fix-issue-apply", withSetting("max_feedback_rounds", 1)))
	is := f.fake.AddIssue(repoA, "erin", "Main does nothing", "Running it does nothing at all.")
	f.assign(is.Number)
	f.poll()
	f.settle()
	f.fake.AddComment(repoA, forge.IssueSubject(is.Number), "maintainer", "/oak approve")
	f.poll()
	f.settle()
	pr := f.fake.OpenedPulls(repoA)[0]
	f.review(pr.Number, "one")
	f.poll()
	f.settle()
	f.review(pr.Number, "two")
	f.poll()
	f.settle()
	if n := len(f.fixJobs()[featurekit.PhaseFeedback]); n != 1 {
		t.Fatalf("feedback jobs = %d", n)
	}
	var handed []forge.Comment
	for _, c := range f.fake.Comments(repoA, forge.PullSubject(pr.Number)) {
		if forge.HasMarker(c.Body, fixMarker) {
			handed = append(handed, c)
		}
	}
	want := "OakAssistant stops here after 1 rounds of feedback. The pull request is yours: push to `oakassistant/issue-1` or merge it as it is.\n"
	if len(handed) != 1 || !strings.HasSuffix(handed[0].Body, want) {
		t.Fatalf("hand-over comments = %+v", handed)
	}
	f.endsWith(is.Number, "Opened #2. Handed over to people after 1 rounds of feedback.")
	run := f.wantRun(f.only(), engine.StateWaiting)
	cmd := f.fake.AddComment(repoA, forge.PullSubject(pr.Number), "maintainer", "/oak fix more")
	f.review(pr.Number, "three")
	f.poll()
	f.settle()
	if n := len(f.fixJobs()[featurekit.PhaseFeedback]); n != 1 {
		t.Errorf("feedback jobs after the hand-over = %d", n)
	}
	if n := len(f.rows(run, "hand_over")); n != 2 {
		t.Errorf("hand_over rows = %d, want the one below the cap and the one that handed over", n)
	}
	if !f.reacted(cmd.ID, forge.ReactionConfused) {
		t.Error("a command after the hand-over got no confused reaction")
	}
	f.fake.UpdatePull(repoA, pr.Number, func(p *forge.PullRequest) { p.State, p.Merged = forge.StateClosed, true })
	f.poll()
	f.settle()
	f.endsWith(is.Number, "Merged in #2.")
	f.wantRun(run, engine.StateDone)
}

// TestFlowFixMergeDuringRound merges the pull request while a round is
// about to run: nothing is committed or answered, and the run ends with
// the merge's status.
func TestFlowFixMergeDuringRound(t *testing.T) {
	f := newFixFlow(t, flowOpts{})
	is, pr := approvedPull(t, f)
	f.review(pr.Number, "one")
	f.poll()
	f.fake.UpdatePull(repoA, pr.Number, func(p *forge.PullRequest) { p.State, p.Merged = forge.StateClosed, true })
	f.settleCancelled()
	f.poll()
	f.settle()
	f.wantRun(f.only(), engine.StateDone)
	f.endsWith(is.Number, "Merged in #2.")
	if len(f.fake.Commits(repoA)) != 1 || len(f.fake.Replies(repoA)) != 0 {
		t.Errorf("commits %+v, replies %+v", f.fake.Commits(repoA), f.fake.Replies(repoA))
	}
}

// TestFlowFixPullGone deletes the pull request while the run waits for
// feedback: the run sees it gone by its state, not by an event, and ends
// as closed.
func TestFlowFixPullGone(t *testing.T) {
	f := newFixFlow(t, flowOpts{})
	is, pr := approvedPull(t, f)
	f.fake.DeletePull(repoA, pr.Number)
	f.poll()
	f.settle()
	f.wantRun(f.only(), engine.StateDone)
	f.endsWith(is.Number, "#2 was closed without merging. `/oak fix` starts over.")
}

// TestFlowFixDeletedPlanComment deletes the plan comment while the run
// waits for approval: the run ends quietly and nothing posts it again.
func TestFlowFixDeletedPlanComment(t *testing.T) {
	f := newFixFlow(t, flowOpts{})
	is := planned(t, f, "fix-issue-apply")
	f.fake.DeleteComment(repoA, f.planComment(is.Number).ID)
	f.poll()
	f.settle()
	r := f.wantRun(f.only(), engine.StateCancelled)
	if r.Outcome != engine.OutcomeCommentDeleted {
		t.Errorf("run = %+v", r)
	}
	f.noPlanComment(is.Number)
}

// TestFlowFixNewRequestAfterStop asks again after a stop: the new plan
// revises the stopped run's plan, with the note as the change and the
// stop as how the last attempt ended, as fix_runs had it. After a merge a
// new request plans afresh.
func TestFlowFixNewRequestAfterStop(t *testing.T) {
	f := newFixFlow(t, flowOpts{})
	is := planned(t, f, "fix-issue-apply")
	f.fake.AddComment(repoA, forge.IssueSubject(is.Number), "maintainer", "/oak stop")
	f.poll()
	f.settle()
	f.fake.AddComment(repoA, forge.IssueSubject(is.Number), "maintainer", "/oak fix try a smaller change")
	f.poll()
	f.settle()
	ps := f.prompts(featurekit.PhasePlan)
	last := ps[len(ps)-1]
	if !strings.Contains(last, "try a smaller change") || !strings.Contains(last, "Scripted plan by the fake model") ||
		!strings.Contains(last, "Stopped by `maintainer`. `/oak fix` starts over.") {
		t.Fatalf("plan prompt after the stop:\n%s", last)
	}
	if n := len(f.runs()); n != 2 {
		t.Fatalf("runs = %d", n)
	}
	f.planComment(is.Number)
}

// TestFlowFixDryRun runs the apply template as an admin's dry run: the
// plan is shown, nothing reaches the forge, and the wait ends the run.
func TestFlowFixDryRun(t *testing.T) {
	f := newFixFlow(t, flowOpts{})
	w := f.save(fixFlowDef(t, "fix-issue-apply"))
	is := f.fake.AddIssue(repoA, "erin", "Main does nothing", "Running it does nothing at all.")
	run, err := f.eng.Start(t.Context(), engine.StartRequest{WorkflowID: w.ID, RepositoryID: f.repo.ID,
		Subject: forge.IssueSubject(is.Number), DryRun: true, By: "admin"})
	if err != nil {
		t.Fatal(err)
	}
	f.settle()
	r, _ := f.eng.GetRun(t.Context(), run.ID)
	if r.State == engine.StateRunning || r.State == engine.StateWaiting {
		t.Fatalf("dry run still %s", r.State)
	}
	if p := f.preview(f.step(run, "post")); p.Posted || !strings.Contains(p.Body, "Scripted plan by the fake model") {
		t.Errorf("post preview = %+v", p)
	}
	for _, m := range []string{"UpsertComment", "AddComment", "CommitFiles", "OpenPull", "AddReaction", "SetAssignees", "AddLabels", "ReplyFeedback"} {
		if n := f.fake.Calls(m); n != 0 {
			t.Errorf("dry run called %s %d times", m, n)
		}
	}
	f.noPlanComment(is.Number)
}

// TestFlowFixApprovers is the approvers option as from on the matchers:
// a writer outside the list neither approves (by thumbs-up or command)
// nor gives feedback a round answers; the approver does.
func TestFlowFixApprovers(t *testing.T) {
	f := newFixFlow(t, flowOpts{})
	f.save(fixFlowDef(t, "fix-issue-apply", withSetting("approvers", []string{"maintainer"})))
	is := f.fake.AddIssue(repoA, "erin", "Main does nothing", "Running it does nothing at all.")
	f.assign(is.Number)
	f.poll()
	f.settle()
	plan := f.planComment(is.Number)
	f.fake.React(repoA, plan.ID, "writer", forge.ReactionThumbsUp)
	f.fake.AddComment(repoA, forge.IssueSubject(is.Number), "writer", "/oak approve")
	f.poll()
	f.settle()
	if n := len(f.fixJobs()[featurekit.PhaseImplement]); n != 0 {
		t.Fatalf("a writer outside the approvers approved: %d implement jobs", n)
	}
	f.fake.React(repoA, plan.ID, "maintainer", forge.ReactionThumbsUp)
	f.poll()
	f.settle()
	if n := len(f.fake.OpenedPulls(repoA)); n != 1 {
		t.Fatalf("pulls after the approver's thumbs-up = %d", n)
	}
	f.fake.AddFeedback(repoA, 2, forge.Feedback{Kind: forge.FeedbackReview, Author: "writer", State: forge.ReviewChangesRequested, Body: "No."})
	f.poll()
	f.settle()
	if n := len(f.fixJobs()[featurekit.PhaseFeedback]); n != 0 {
		t.Errorf("feedback outside the approvers started a round")
	}
	_, rev := f.review(2, "yes")
	f.poll()
	f.settle()
	if n := len(f.fixJobs()[featurekit.PhaseFeedback]); n != 1 || f.botReplies(rev.ID) != 1 {
		t.Errorf("feedback jobs %d, replies %+v", n, f.fake.Replies(repoA))
	}
}
