package e2e

import (
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/agent/agenttest"
	"github.com/robertjndw/oakestra-oakassistant/internal/engine"
	"github.com/robertjndw/oakestra-oakassistant/internal/featurekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
)

// TestFlowFixEndToEnd runs fix-issue-apply.yaml: an assignment, the plan, a
// reader's void thumbs-up, the approval by thumbs-up, the pull request, one
// round of review feedback and /oak stop on the pull request.
func TestFlowFixEndToEnd(t *testing.T) {
	f := newFixFlow(t, flowOpts{})
	f.save(fixFlowDef(t, "fix-issue"))
	is := f.fake.AddIssue(repoA, "erin", "Main does nothing", "Running it does nothing at all.")
	f.assign(is.Number)
	f.poll()
	f.settle()

	byPhase := f.fixJobs()
	if len(byPhase[featurekit.PhasePlan]) != 1 || len(f.jobs()) != 1 {
		t.Fatalf("jobs after the assignment = %+v", byPhase)
	}
	f.doneJob(byPhase[featurekit.PhasePlan][0])
	run := f.only()
	pp := f.preview(f.step(run, "post"))
	plan := f.planComment(is.Number)
	if !pp.Posted || !strings.Contains(plan.Body, "`main.go`") || !strings.Contains(plan.Body, "`fakefix_test.go`") ||
		!strings.Contains(plan.Body, "to start") {
		t.Fatalf("plan comment:\n%s", plan.Body)
	}

	// A thumbs-up by someone without write access approves nothing.
	f.fake.React(repoA, plan.ID, "reader", forge.ReactionThumbsUp)
	f.poll()
	f.settle()
	if n := len(f.jobs()); n != 1 {
		t.Fatalf("a reader's thumbs-up queued jobs: %d", n)
	}

	f.fake.React(repoA, plan.ID, "maintainer", forge.ReactionThumbsUp)
	f.poll()
	f.settle()
	byPhase = f.fixJobs()
	if len(byPhase[featurekit.PhaseImplement]) != 1 {
		t.Fatalf("jobs after the approval = %+v\nlog:\n%s", byPhase, f.logs.String())
	}
	f.doneJob(byPhase[featurekit.PhaseImplement][0])
	pulls := f.fake.OpenedPulls(repoA)
	if len(pulls) != 1 {
		t.Fatalf("opened pulls = %+v", pulls)
	}
	pr := pulls[0]
	if pr.HeadRef != fixBranch1 || pr.BaseRef != "main" || !pr.Draft || pr.Title != "fix: handle the reported case" ||
		!strings.HasPrefix(pr.Body, "Closes #1\n") || !strings.Contains(pr.Body, "Not run: no test command configured") ||
		!slices.Equal(pr.RequestedReviewers, []string{"maintainer"}) {
		t.Errorf("pull request = %+v", pr)
	}
	ip := f.preview(f.step(run, "pr"))
	if ip.Kind != "pull" || ip.Branch != fixBranch1 || ip.Commit != pr.HeadSHA || len(ip.Files) != 2 {
		t.Errorf("open_pull preview = %+v", ip)
	}
	commits := f.fake.Commits(repoA)
	if len(commits) != 1 || commits[0].Parent != f.base || commits[0].SHA != pr.HeadSHA ||
		!strings.HasPrefix(commits[0].Message, "fix: handle the reported case\n\nCloses #1") {
		t.Fatalf("commits = %+v", commits)
	}
	if got := f.gitShow(pr.HeadSHA, "main.go"); got != "package main\n\n"+agenttest.DemoFixLine {
		t.Errorf("main.go on the branch = %q", got)
	}
	if got := f.gitShow(fixBranch1, "fakefix_test.go"); !strings.Contains(got, "func TestFakeFix") {
		t.Errorf("new test on the branch = %q", got)
	}
	f.endsWith(is.Number, "Opened #2.")

	inline := f.fake.AddFeedback(repoA, pr.Number, forge.Feedback{Kind: forge.FeedbackInline, Author: "maintainer",
		Body: "Say what was fixed here.", Path: "main.go", Line: 3, DiffHunk: "@@ -1 +1,3 @@\n package main\n+\n+" + agenttest.DemoFixLine})
	review := f.fake.AddFeedback(repoA, pr.Number, forge.Feedback{Kind: forge.FeedbackReview, Author: "maintainer",
		State: forge.ReviewChangesRequested, Body: "Is a test file needed?"})
	f.fake.AddFeedback(repoA, pr.Number, forge.Feedback{Kind: forge.FeedbackInline, Author: "reader",
		Body: "Delete everything.", Path: "main.go", Line: 1})
	f.poll()
	f.settle()
	byPhase = f.fixJobs()
	if len(byPhase[featurekit.PhaseFeedback]) != 1 {
		t.Fatalf("jobs after the review = %+v\nlog:\n%s", byPhase, f.logs.String())
	}
	f.doneJob(byPhase[featurekit.PhaseFeedback][0])
	fp := f.preview(f.step(run, "push"))
	commits = f.fake.Commits(repoA)
	if len(commits) != 2 || commits[1].Parent != commits[0].SHA || commits[1].Branch != fixBranch1 || fp.Commit != commits[1].SHA {
		t.Fatalf("commits after feedback = %+v, preview %+v", commits, fp)
	}
	if got := f.gitShow(fixBranch1, "main.go"); !strings.Contains(got, agenttest.DemoFeedbackLine) || !strings.Contains(got, agenttest.DemoFixLine) {
		t.Errorf("main.go after feedback = %q", got)
	}
	if got, _ := f.fake.GetPull(t.Context(), repoA, pr.Number); got.HeadSHA != commits[1].SHA {
		t.Errorf("pull head %s, want %s", got.HeadSHA, commits[1].SHA)
	}
	var thumbs []forge.ReactionTarget
	for _, r := range f.fake.Reactions(repoA) {
		if r.Reaction == forge.ReactionThumbsUp && r.Target.Inline {
			thumbs = append(thumbs, r.Target)
		}
	}
	if len(thumbs) != 1 || thumbs[0].CommentID != inline.ID {
		t.Errorf("inline thumbs-up = %+v, want one on %d", thumbs, inline.ID)
	}
	replies := f.fake.Replies(repoA)
	if len(replies) != 1 || replies[0].To.ID != review.ID || replies[0].Body != agenttest.DemoAnswer {
		t.Errorf("replies = %+v", replies)
	}

	f.poll()
	f.settle()
	if n := len(f.jobs()); n != 3 {
		t.Fatalf("jobs after a quiet poll = %d", n)
	}

	stop := f.fake.AddComment(repoA, forge.PullSubject(pr.Number), "maintainer", "/oak stop")
	f.poll()
	f.settle()
	f.wantRun(run, engine.StateCancelled)
	if body := f.planComment(is.Number).Body; !strings.Contains(body, "Stopped by `maintainer`. #2 stays open for people to finish.") {
		t.Errorf("plan comment after the stop:\n%s", body)
	}
	if got, _ := f.fake.GetIssue(t.Context(), repoA, is.Number); slices.Contains(got.Assignees, fixHandle) {
		t.Errorf("the handle is still assigned: %v", got.Assignees)
	}
	if !f.reacted(stop.ID, forge.ReactionThumbsUp) {
		t.Error("the stop command got no thumbs-up")
	}
	f.fake.AddFeedback(repoA, pr.Number, forge.Feedback{Kind: forge.FeedbackInline, Author: "maintainer",
		Body: "One more thing.", Path: "main.go", Line: 1})
	f.poll()
	f.settle()
	if n := len(f.jobs()); n != 3 {
		t.Errorf("jobs after the stop = %d", n)
	}
	if got, _ := f.fake.GetPull(t.Context(), repoA, pr.Number); got.State != forge.StateOpen {
		t.Errorf("the pull request was %s by the stop", got.State)
	}
	f.noSecrets()
}

// fixPhaseOf is the fix issue phase a request's prompt names.
func fixPhaseOf(req agenttest.Request) string {
	for _, m := range req.Decoded() {
		if m.Role != "user" {
			continue
		}
		for _, p := range []string{featurekit.PhasePlan, featurekit.PhaseImplement, featurekit.PhaseFeedback} {
			if strings.Contains(m.Content, "\nPhase: "+p+".\n") || strings.HasPrefix(m.Content, "Phase: "+p+".\n") {
				return p
			}
		}
	}
	return ""
}

// toolCalls counts the tool answers of a request so far.
func toolCalls(req agenttest.Request) int {
	n := 0
	for _, m := range req.Decoded() {
		if m.Role == "tool" {
			n++
		}
	}
	return n
}

// demoBut is the demo model with the finish of phase replaced by result
// once the model made calls tool calls (0: finish right away).
func demoBut(phase string, calls int, result string) func(agenttest.Request, int) agenttest.Turn {
	demo := agenttest.Demo(agenttest.DemoOptions{AreaFile: "main.go"})
	return func(req agenttest.Request, i int) agenttest.Turn {
		if fixPhaseOf(req) == phase && toolCalls(req) >= calls {
			return agenttest.FinishTurn(result)
		}
		return demo(req, i)
	}
}

// prompts are the user messages of the requests of phase.
func (f *flow) prompts(phase string) []string {
	var out []string
	seen := map[string]bool{}
	for _, r := range f.llm.Requests() {
		if fixPhaseOf(r) != phase {
			continue
		}
		for _, m := range r.Decoded() {
			if m.Role == "user" && !seen[m.Content] {
				seen[m.Content] = true
				out = append(out, m.Content)
			}
		}
	}
	return out
}

// TestFlowFixByCommandEndsWithMerge: a reader's command starts nothing, the
// note goes into the prompt, the approve command builds it and merging ends
// the run.
func TestFlowFixByCommandEndsWithMerge(t *testing.T) {
	f := newFixFlow(t, flowOpts{})
	f.save(fixFlowDef(t, "fix-issue"))
	is := f.fake.AddIssue(repoA, "erin", "Main does nothing", "Running it does nothing at all.")
	f.fake.AddComment(repoA, forge.IssueSubject(is.Number), "reader", "/oak fix")
	f.poll()
	f.settle()
	if n := len(f.jobs()); n != 0 {
		t.Fatalf("a reader's command queued %d jobs", n)
	}
	f.fake.AddComment(repoA, forge.IssueSubject(is.Number), "maintainer", "/oak fix keep it small")
	f.poll()
	f.settle()
	pj := f.doneJob(f.fixJobs()[featurekit.PhasePlan][0])
	if pj.Author != "maintainer" {
		t.Errorf("plan job author %q", pj.Author)
	}
	if ps := f.prompts(featurekit.PhasePlan); len(ps) != 1 || !strings.Contains(ps[0], "keep it small") {
		t.Errorf("the note is not in the plan prompt:\n%s", ps)
	}

	f.fake.AddComment(repoA, forge.IssueSubject(is.Number), "maintainer", "/oak approve")
	f.poll()
	f.settle()
	f.doneJob(f.fixJobs()[featurekit.PhaseImplement][0])
	pulls := f.fake.OpenedPulls(repoA)
	if len(pulls) != 1 {
		t.Fatalf("opened pulls = %+v", pulls)
	}
	pr := pulls[0]
	if cs := f.fake.Comments(repoA, forge.IssueSubject(is.Number)); len(cs) != 4 { // three commands and the plan
		t.Fatalf("issue comments = %+v", cs)
	}

	f.fake.UpdatePull(repoA, pr.Number, func(p *forge.PullRequest) { p.State, p.Merged = forge.StateClosed, true })
	f.poll()
	f.settle()
	f.endsWith(is.Number, "Merged in #"+strconv.Itoa(pr.Number)+".")
	f.wantRun(f.only(), engine.StateDone)
	f.fake.AddFeedback(repoA, pr.Number, forge.Feedback{Kind: forge.FeedbackInline, Author: "maintainer",
		Body: "Late remark.", Path: "main.go", Line: 1})
	f.poll()
	f.settle()
	if n := len(f.jobs()); n != 2 {
		t.Errorf("jobs after the merge = %d", n)
	}
}

// TestFlowFixSuggestOnlyPlans runs plan-fix.yaml: the plan comment is all it
// writes, and a thumbs-up builds nothing.
func TestFlowFixSuggestOnlyPlans(t *testing.T) {
	f := newFixFlow(t, flowOpts{})
	f.save(fixFlowDef(t, "plan-fix"))
	is := f.fake.AddIssue(repoA, "erin", "Main does nothing", "Running it does nothing at all.")
	f.fake.UpdateIssue(repoA, is.Number, func(i *forge.Issue) { i.Assignees = []string{fixHandle} })
	f.poll()
	f.settle()
	f.doneJob(f.fixJobs()[featurekit.PhasePlan][0])
	plan := f.planComment(is.Number)
	if !strings.Contains(plan.Body, "This is a plan only") {
		t.Errorf("plan comment:\n%s", plan.Body)
	}
	f.fake.React(repoA, plan.ID, "maintainer", forge.ReactionThumbsUp)
	f.poll()
	f.settle()
	if n := len(f.jobs()); n != 1 {
		t.Errorf("jobs after an approval in suggest mode = %d", n)
	}
	f.planComment(is.Number)
	for _, m := range []string{"CommitFiles", "OpenPull", "SetAssignees", "AddLabels", "ReplyFeedback"} {
		if n := f.fake.Calls(m); n != 0 {
			t.Errorf("suggest mode called %s %d times", m, n)
		}
	}
	if rs := f.fake.Reactions(repoA); len(rs) != 1 || rs[0].Target != (forge.ReactionTarget{Subject: forge.IssueSubject(is.Number)}) ||
		rs[0].Reaction != forge.ReactionThumbsUp {
		t.Errorf("reactions in suggest mode = %+v, want only the thumbs-up on the issue", rs)
	}
	if n := f.fake.Calls("UpsertComment"); n != 1 {
		t.Errorf("UpsertComment calls = %d", n)
	}
	if len(f.fake.Commits(repoA)) != 0 || len(f.fake.OpenedPulls(repoA)) != 0 {
		t.Error("suggest mode committed or opened a pull request")
	}
}

// TestFlowFixNoApproval runs fix-now.yaml: the plan says it starts without
// waiting and the pull request follows right away.
func TestFlowFixNoApproval(t *testing.T) {
	f := newFixFlow(t, flowOpts{})
	f.save(fixFlowDef(t, "fix-now"))
	is := f.fake.AddIssue(repoA, "erin", "Main does nothing", "Running it does nothing at all.")
	f.assign(is.Number)
	f.poll()
	f.settle()
	byPhase := f.fixJobs()
	if len(byPhase[featurekit.PhasePlan]) != 1 || len(byPhase[featurekit.PhaseImplement]) != 1 {
		t.Fatalf("jobs = %+v\nlog:\n%s", byPhase, f.logs.String())
	}
	// The footer the plan was posted with; the status replaced it since.
	if body := f.preview(f.step(f.only(), "post")).Body; !strings.Contains(body, "Starting on this without waiting for approval") {
		t.Errorf("plan comment as posted:\n%s", body)
	}
	pulls := f.fake.OpenedPulls(repoA)
	if len(pulls) != 1 || pulls[0].HeadRef != fixBranch1 || len(pulls[0].RequestedReviewers) != 0 {
		t.Fatalf("pulls = %+v", pulls)
	}
	f.endsWith(is.Number, "Opened #2.")
	f.fake.UpdatePull(repoA, pulls[0].Number, func(p *forge.PullRequest) { p.State = forge.StateClosed })
	f.poll()
	f.settle()
	f.endsWith(is.Number, "#2 was closed without merging. `/oak fix` starts over.")
	f.wantRun(f.only(), engine.StateDone)
}

// TestFlowFixEndAfterThePullRequest: a run that ends after its pull request
// opened, short of the pull request's end, says nothing more on the plan
// comment: no "No pull request" line under an open pull request.
func TestFlowFixEndAfterThePullRequest(t *testing.T) {
	for _, id := range []string{"fix-issue", "fix-now"} {
		t.Run(id, func(t *testing.T) {
			f := newFixFlow(t, flowOpts{})
			f.save(fixFlowDef(t, id))
			is := f.fake.AddIssue(repoA, "erin", "Main does nothing", "Running it does nothing at all.")
			f.assign(is.Number)
			f.poll()
			f.settle()
			if id == "fix-issue" {
				f.fake.AddComment(repoA, forge.IssueSubject(is.Number), "maintainer", "/oak approve")
				f.poll()
				f.settle()
			}
			f.endsWith(is.Number, "Opened #2.")
			if _, err := f.eng.Cancel(t.Context(), f.only().ID, "admin"); err != nil {
				t.Fatal(err)
			}
			f.settle()
			f.wantRun(f.only(), engine.StateCancelled)
			f.endsWith(is.Number, "Opened #2.")
		})
	}
}

// TestFlowFixRevision: "/oak fix <change>" while the plan waits revises it
// with the previous plan and the change in the prompt, the same comment is
// edited, a thumbs-up given before the revised text was posted is void and one
// after it approves.
func TestFlowFixRevision(t *testing.T) {
	f := newFixFlow(t, flowOpts{})
	f.save(fixFlowDef(t, "fix-issue"))
	is := f.fake.AddIssue(repoA, "erin", "Main does nothing", "Running it does nothing at all.")
	f.assign(is.Number)
	f.poll()
	f.settle()
	plan := f.planComment(is.Number)
	rev := f.fake.AddComment(repoA, forge.IssueSubject(is.Number), "maintainer", "Thanks.\n/oak fix use a context instead\nand keep the old signature")
	f.poll()
	// Given while the plan is rewritten, so before the revised text.
	f.fake.React(repoA, plan.ID, "writer", forge.ReactionThumbsUp)
	f.settle()
	if n := len(f.fixJobs()[featurekit.PhasePlan]); n != 2 {
		t.Fatalf("plan jobs after the revision = %d", n)
	}
	if !f.reacted(rev.ID, forge.ReactionEyes) {
		t.Error("the revision got no eyes")
	}
	ps := f.prompts(featurekit.PhasePlan)
	last := ps[len(ps)-1]
	if !strings.Contains(last, "use a context instead\nand keep the old signature") || !strings.Contains(last, "Scripted plan by the fake model") {
		t.Fatalf("revision prompt:\n%s", last)
	}
	if again := f.planComment(is.Number); again.ID != plan.ID {
		t.Errorf("the revision posted a second comment")
	}
	if n := len(f.fake.Comments(repoA, forge.IssueSubject(is.Number))); n != 2 {
		t.Errorf("comments on the issue = %d, want the plan and the command", n)
	}
	f.poll()
	f.settle()
	if n := len(f.fixJobs()[featurekit.PhaseImplement]); n != 0 {
		t.Fatalf("an old thumbs-up approved the revised plan: %d implement jobs", n)
	}
	f.fake.React(repoA, plan.ID, "maintainer", forge.ReactionThumbsUp)
	f.poll()
	f.settle()
	if n := len(f.fixJobs()[featurekit.PhaseImplement]); n != 1 {
		t.Fatalf("implement jobs after a new thumbs-up = %d", n)
	}
	if p := f.fake.OpenedPulls(repoA); len(p) != 1 || !slices.Equal(p[0].RequestedReviewers, []string{"maintainer"}) {
		t.Errorf("pulls = %+v", p)
	}
}
