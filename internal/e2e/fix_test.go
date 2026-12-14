package e2e

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/agent/agenttest"
	"github.com/robertjndw/oakestra-oakassistant/internal/features"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge/forgetest"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobs"
)

const (
	fixHandle  = "oak-helper"
	fixMarker  = "oakassistant:fix_issue"
	fixBranch1 = "oakassistant/issue-1"
)

// newFixEnv is an environment with only fix issue on, in mode, the demo
// model editing main.go, the handle set, maintainer with write access and
// reader with read access.
func newFixEnv(t *testing.T, mode features.Mode) *env {
	t.Helper()
	e := newEnv(t, map[string]features.Mode{features.PRReview: features.ModeOff, features.IssueTriage: features.ModeOff,
		features.BugEnrichment: features.ModeOff, features.FixIssue: mode},
		func(string, string) []agenttest.Turn { return nil })
	e.llm.Respond = agenttest.Demo(agenttest.DemoOptions{AreaFile: "main.go"})
	e.fake.SetHandle(fixHandle)
	e.fake.SetPermission(repoA, "maintainer", forge.PermissionWrite)
	e.fake.SetPermission(repoA, "reader", forge.PermissionRead)
	return e
}

// planComment returns the bot's one comment under the fix marker on issue
// n and fails unless there is exactly one comment there.
func (e *env) planComment(n int) forge.Comment {
	e.t.Helper()
	cs := e.fake.Comments(repoA, forge.IssueSubject(n))
	if len(cs) != 1 || !forge.HasMarker(cs[0].Body, fixMarker) {
		e.t.Fatalf("issue #%d comments = %+v", n, cs)
	}
	return cs[0]
}

// fixJobs returns the fix issue jobs by phase, in creation order.
func (e *env) fixJobs() map[string][]jobs.Job {
	e.t.Helper()
	out := map[string][]jobs.Job{}
	list := e.jobs()
	slices.Reverse(list)
	for _, j := range list {
		if j.Feature == features.FixIssue {
			out[j.Phase] = append(out[j.Phase], j)
		}
	}
	return out
}

// doneJob fails unless j is done and returns it with its preview.
func (e *env) doneJob(j jobs.Job) (jobs.Job, features.Preview) {
	e.t.Helper()
	got, err := e.m.Get(e.t.Context(), j.ID)
	if err != nil {
		e.t.Fatal(err)
	}
	if got.State != jobs.StateDone {
		e.t.Fatalf("%s %s job: state %s, error %q, events %q", got.Feature, got.Phase, got.State, got.Error, e.events(got.ID))
	}
	var p features.Preview
	if err := json.Unmarshal(got.Preview, &p); err != nil {
		e.t.Fatal(err)
	}
	return got, p
}

// gitShow reads path at rev in the repository the runner clones.
func (e *env) gitShow(rev, path string) string {
	e.t.Helper()
	out, err := runGit(e.t.Context(), e.src, "", nil, "show", rev+":"+path)
	if err != nil {
		e.t.Fatal(err)
	}
	return out
}

// TestFixIssueEndToEnd hands an issue to the bot by assigning its handle
// and follows the run through the plan, an approval by thumbs-up, the pull
// request, one round of review feedback and /oak stop.
func TestFixIssueEndToEnd(t *testing.T) {
	e := newFixEnv(t, features.ModeApply)
	is := e.fake.AddIssue(repoA, "erin", "Main does nothing", "Running it does nothing at all.")
	e.fake.UpdateIssue(repoA, is.Number, func(i *forge.Issue) { i.Assignees = []string{fixHandle} })
	e.poll()
	e.settle()

	byPhase := e.fixJobs()
	if len(byPhase[features.PhasePlan]) != 1 || len(e.jobs()) != 1 {
		t.Fatalf("jobs after the assignment = %+v", byPhase)
	}
	_, pp := e.doneJob(byPhase[features.PhasePlan][0])
	plan := e.planComment(is.Number)
	if !pp.Posted || !strings.Contains(plan.Body, "`main.go`") || !strings.Contains(plan.Body, "`fakefix_test.go`") ||
		!strings.Contains(plan.Body, "to start") {
		t.Fatalf("plan comment:\n%s", plan.Body)
	}

	// A thumbs-up by someone without write access approves nothing.
	e.fake.React(repoA, plan.ID, "reader", forge.ReactionThumbsUp)
	e.poll()
	e.settle()
	if n := len(e.jobs()); n != 1 {
		t.Fatalf("a reader's thumbs-up queued jobs: %d", n)
	}

	e.fake.React(repoA, plan.ID, "maintainer", forge.ReactionThumbsUp)
	e.poll()
	e.settle()
	byPhase = e.fixJobs()
	if len(byPhase[features.PhaseImplement]) != 1 {
		t.Fatalf("jobs after the approval = %+v", byPhase)
	}
	ij, ip := e.doneJob(byPhase[features.PhaseImplement][0])
	if ij.Author != "maintainer" {
		t.Errorf("implement job author %q", ij.Author)
	}
	pulls := e.fake.OpenedPulls(repoA)
	if len(pulls) != 1 {
		t.Fatalf("opened pulls = %+v", pulls)
	}
	pr := pulls[0]
	if pr.HeadRef != fixBranch1 || pr.BaseRef != "main" || !pr.Draft || pr.Title != "fix: handle the reported case" ||
		!strings.HasPrefix(pr.Body, "Closes #1\n") || !strings.Contains(pr.Body, "Not run: no test command configured") ||
		!slices.Equal(pr.RequestedReviewers, []string{"maintainer"}) {
		t.Errorf("pull request = %+v", pr)
	}
	if ip.Kind != "pull" || ip.Branch != fixBranch1 || ip.Commit != pr.HeadSHA || len(ip.Files) != 2 {
		t.Errorf("implement preview = %+v", ip)
	}
	commits := e.fake.Commits(repoA)
	if len(commits) != 1 || commits[0].Parent != e.base || commits[0].SHA != pr.HeadSHA ||
		!strings.HasPrefix(commits[0].Message, "fix: handle the reported case\n\nCloses #1") {
		t.Fatalf("commits = %+v", commits)
	}
	// The commit is real in the repository the runner clones, and it has
	// the agent's edit and its new file.
	if got := e.gitShow(pr.HeadSHA, "main.go"); got != "package main\n\n"+agenttest.DemoFixLine {
		t.Errorf("main.go on the branch = %q", got)
	}
	if got := e.gitShow(fixBranch1, "fakefix_test.go"); !strings.Contains(got, "func TestFakeFix") {
		t.Errorf("new test on the branch = %q", got)
	}
	if body := e.planComment(is.Number).Body; !strings.HasSuffix(body, "Opened #2.\n") {
		t.Errorf("plan comment after the pull request:\n%s", body)
	}

	// Review feedback by the approver: an inline comment and a review.
	inline := e.fake.AddFeedback(repoA, pr.Number, forge.Feedback{Kind: forge.FeedbackInline, Author: "maintainer",
		Body: "Say what was fixed here.", Path: "main.go", Line: 3, DiffHunk: "@@ -1 +1,3 @@\n package main\n+\n+" + agenttest.DemoFixLine})
	review := e.fake.AddFeedback(repoA, pr.Number, forge.Feedback{Kind: forge.FeedbackReview, Author: "maintainer",
		State: forge.ReviewChangesRequested, Body: "Is a test file needed?"})
	// A reader's comment is not feedback the bot answers.
	e.fake.AddFeedback(repoA, pr.Number, forge.Feedback{Kind: forge.FeedbackInline, Author: "reader",
		Body: "Delete everything.", Path: "main.go", Line: 1})
	e.poll()
	e.settle()
	byPhase = e.fixJobs()
	if len(byPhase[features.PhaseFeedback]) != 1 {
		t.Fatalf("jobs after the review = %+v", byPhase)
	}
	_, fp := e.doneJob(byPhase[features.PhaseFeedback][0])
	commits = e.fake.Commits(repoA)
	if len(commits) != 2 || commits[1].Parent != commits[0].SHA || commits[1].Branch != fixBranch1 || fp.Commit != commits[1].SHA {
		t.Fatalf("commits after feedback = %+v, preview %+v", commits, fp)
	}
	if got := e.gitShow(fixBranch1, "main.go"); !strings.Contains(got, agenttest.DemoFeedbackLine) || !strings.Contains(got, agenttest.DemoFixLine) {
		t.Errorf("main.go after feedback = %q", got)
	}
	if got, _ := e.fake.GetPull(t.Context(), repoA, pr.Number); got.HeadSHA != commits[1].SHA {
		t.Errorf("pull head %s, want %s", got.HeadSHA, commits[1].SHA)
	}
	var thumbs []forge.ReactionTarget
	for _, r := range e.fake.Reactions(repoA) {
		if r.Reaction == forge.ReactionThumbsUp && r.Target.Inline {
			thumbs = append(thumbs, r.Target)
		}
	}
	if len(thumbs) != 1 || thumbs[0].CommentID != inline.ID {
		t.Errorf("inline thumbs-up = %+v, want one on %d", thumbs, inline.ID)
	}
	replies := e.fake.Replies(repoA)
	if len(replies) != 1 || replies[0].To.ID != review.ID || replies[0].Body != agenttest.DemoAnswer {
		t.Errorf("replies = %+v", replies)
	}

	// Nothing new: no further job.
	e.poll()
	e.settle()
	if n := len(e.jobs()); n != 3 {
		t.Fatalf("jobs after a quiet poll = %d", n)
	}

	stop := e.fake.AddComment(repoA, forge.PullSubject(pr.Number), "maintainer", "/oak stop")
	e.poll()
	e.settle()
	if body := e.planComment(is.Number).Body; !strings.Contains(body, "Stopped by `maintainer`. #2 stays open for people to finish.") {
		t.Errorf("plan comment after the stop:\n%s", body)
	}
	if got, _ := e.fake.GetIssue(t.Context(), repoA, is.Number); slices.Contains(got.Assignees, fixHandle) {
		t.Errorf("the handle is still assigned: %v", got.Assignees)
	}
	if !slices.ContainsFunc(e.fake.Reactions(repoA), func(r forgetest.Reaction) bool {
		return r.Target.CommentID == stop.ID && r.Reaction == forge.ReactionThumbsUp
	}) {
		t.Error("the stop command got no thumbs-up")
	}
	// A stopped run answers no more feedback.
	e.fake.AddFeedback(repoA, pr.Number, forge.Feedback{Kind: forge.FeedbackInline, Author: "maintainer",
		Body: "One more thing.", Path: "main.go", Line: 1})
	e.poll()
	e.settle()
	if n := len(e.jobs()); n != 3 {
		t.Errorf("jobs after the stop = %d", n)
	}
	if got, _ := e.fake.GetPull(t.Context(), repoA, pr.Number); got.State != forge.StateOpen {
		t.Errorf("the pull request was %s by the stop", got.State)
	}
	e.noSecrets()
}

// TestFixIssueByCommandEndsWithMerge asks for a plan and approves it with
// commands, then merges the pull request, which ends the run.
func TestFixIssueByCommandEndsWithMerge(t *testing.T) {
	e := newFixEnv(t, features.ModeApply)
	is := e.fake.AddIssue(repoA, "erin", "Main does nothing", "Running it does nothing at all.")
	// A reader's command is ignored.
	e.fake.AddComment(repoA, forge.IssueSubject(is.Number), "reader", "/oak fix")
	e.poll()
	e.settle()
	if n := len(e.jobs()); n != 0 {
		t.Fatalf("a reader's command queued %d jobs", n)
	}
	e.fake.AddComment(repoA, forge.IssueSubject(is.Number), "maintainer", "/oak fix keep it small")
	e.poll()
	e.settle()
	pj, _ := e.doneJob(e.fixJobs()[features.PhasePlan][0])
	if pj.Author != "maintainer" {
		t.Errorf("plan job author %q", pj.Author)
	}
	if user := e.llm.Requests()[0].Decoded()[1].Content; !strings.Contains(user, "keep it small") {
		t.Errorf("the note is not in the plan prompt:\n%s", user)
	}

	e.fake.AddComment(repoA, forge.IssueSubject(is.Number), "maintainer", "/oak approve")
	e.poll()
	e.settle()
	e.doneJob(e.fixJobs()[features.PhaseImplement][0])
	pulls := e.fake.OpenedPulls(repoA)
	if len(pulls) != 1 {
		t.Fatalf("opened pulls = %+v", pulls)
	}
	pr := pulls[0]
	plan := e.fake.Comments(repoA, forge.IssueSubject(is.Number))
	if len(plan) != 4 { // three commands and the plan
		t.Fatalf("issue comments = %+v", plan)
	}

	e.fake.UpdatePull(repoA, pr.Number, func(p *forge.PullRequest) { p.State, p.Merged = forge.StateClosed, true })
	e.poll()
	e.settle()
	var body string
	for _, c := range e.fake.Comments(repoA, forge.IssueSubject(is.Number)) {
		if forge.HasMarker(c.Body, fixMarker) {
			body = c.Body
		}
	}
	if !strings.HasSuffix(body, "Merged in #"+strconv.Itoa(pr.Number)+".\n") {
		t.Errorf("plan comment after the merge:\n%s", body)
	}
	// The run is over: feedback on the merged pull request starts nothing.
	e.fake.AddFeedback(repoA, pr.Number, forge.Feedback{Kind: forge.FeedbackInline, Author: "maintainer",
		Body: "Late remark.", Path: "main.go", Line: 1})
	e.poll()
	e.settle()
	if n := len(e.jobs()); n != 2 {
		t.Errorf("jobs after the merge = %d", n)
	}
}

// TestFixIssueSuggestOnlyPlans runs fix issue in suggest mode: the plan
// comment is all it writes, and an approval builds nothing.
func TestFixIssueSuggestOnlyPlans(t *testing.T) {
	e := newFixEnv(t, features.ModeSuggest)
	is := e.fake.AddIssue(repoA, "erin", "Main does nothing", "Running it does nothing at all.")
	e.fake.UpdateIssue(repoA, is.Number, func(i *forge.Issue) { i.Assignees = []string{fixHandle} })
	e.poll()
	e.settle()
	e.doneJob(e.fixJobs()[features.PhasePlan][0])
	plan := e.planComment(is.Number)
	if !strings.Contains(plan.Body, "This is a plan only") {
		t.Errorf("plan comment:\n%s", plan.Body)
	}

	e.fake.React(repoA, plan.ID, "maintainer", forge.ReactionThumbsUp)
	e.poll()
	e.settle()
	if n := len(e.jobs()); n != 1 {
		t.Errorf("jobs after an approval in suggest mode = %d", n)
	}
	e.planComment(is.Number)
	for _, m := range []string{"CommitFiles", "OpenPull", "SetAssignees", "AddLabels", "ReplyFeedback"} {
		if n := e.fake.Calls(m); n != 0 {
			t.Errorf("suggest mode called %s %d times", m, n)
		}
	}
	// The only reaction allowed is the thumbs-up for the assignment.
	if rs := e.fake.Reactions(repoA); len(rs) != 1 || rs[0].Target != (forge.ReactionTarget{Subject: forge.IssueSubject(is.Number)}) ||
		rs[0].Reaction != forge.ReactionThumbsUp {
		t.Errorf("reactions in suggest mode = %+v, want only the thumbs-up on the issue", rs)
	}
	if n := e.fake.Calls("UpsertComment"); n != 1 {
		t.Errorf("UpsertComment calls = %d", n)
	}
	if len(e.fake.Commits(repoA)) != 0 || len(e.fake.OpenedPulls(repoA)) != 0 {
		t.Error("suggest mode committed or opened a pull request")
	}
}
