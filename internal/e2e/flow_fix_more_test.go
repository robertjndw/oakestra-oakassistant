package e2e

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/agent/agenttest"
	"github.com/robertjndw/oakestra-oakassistant/internal/engine"
	"github.com/robertjndw/oakestra-oakassistant/internal/featurekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/fixplan"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// planned takes a new issue to a posted plan in the apply template and
// returns it.
func planned(t *testing.T, f *flow, template string) forge.Issue {
	t.Helper()
	f.save(fixFlowDef(t, template))
	is := f.fake.AddIssue(repoA, "erin", "Main does nothing", "Running it does nothing at all.")
	f.assign(is.Number)
	f.poll()
	f.settle()
	f.planComment(is.Number)
	return is
}

// approvedPull takes a new issue to an open pull request through an
// approval by command and returns both.
func approvedPull(t *testing.T, f *flow) (forge.Issue, forge.PullRequest) {
	t.Helper()
	is := planned(t, f, "fix-issue-apply")
	f.fake.AddComment(repoA, forge.IssueSubject(is.Number), "maintainer", "/oak approve")
	f.poll()
	f.settle()
	pulls := f.fake.OpenedPulls(repoA)
	if len(pulls) != 1 {
		t.Fatalf("pulls = %+v\nlog:\n%s", pulls, f.logs.String())
	}
	return is, pulls[0]
}

// TestFlowFixExpiry: nobody approves within the wait's fourteen days, the run
// ends and the comment says so; a thumbs-up after that builds nothing.
func TestFlowFixExpiry(t *testing.T) {
	f := newFixFlow(t, flowOpts{})
	is := planned(t, f, "fix-issue-apply")
	f.skew.Store(int64(13 * 24 * time.Hour))
	f.poll()
	f.settle()
	f.wantRun(f.only(), engine.StateWaiting)
	f.skew.Store(int64(15 * 24 * time.Hour))
	f.poll()
	f.settle()
	r := f.wantRun(f.only(), engine.StateCancelled)
	if r.Outcome != "timeout" {
		t.Errorf("run = %+v", r)
	}
	f.endsWith(is.Number, "Expired: nobody approved this plan in 14 days. `/oak fix` starts over.")
	f.fake.React(repoA, f.planComment(is.Number).ID, "maintainer", forge.ReactionThumbsUp)
	f.poll()
	f.settle()
	if n := len(f.fixJobs()[featurekit.PhaseImplement]); n != 0 {
		t.Errorf("an expired plan was approved: %d implement jobs", n)
	}
}

// TestFlowFixCloseWhilePlanning closes the issue while its plan is
// written: the run ends without a status line.
func TestFlowFixCloseWhilePlanning(t *testing.T) {
	f := newFixFlow(t, flowOpts{})
	f.save(fixFlowDef(t, "fix-issue-apply"))
	is := f.fake.AddIssue(repoA, "erin", "Main does nothing", "Running it does nothing at all.")
	f.assign(is.Number)
	f.poll()
	f.fake.UpdateIssue(repoA, is.Number, func(i *forge.Issue) { i.State = forge.StateClosed })
	f.poll()
	f.settleCancelled()
	r := f.wantRun(f.only(), engine.StateCancelled)
	if r.Outcome != "issue_closed" {
		t.Errorf("run = %+v", r)
	}
	f.noPlanComment(is.Number)
}

// TestFlowFixStopEveryPhase: "/oak stop" by a writer stops the run while it
// plans, while it waits for approval, while it builds and while the pull
// request is open (on the issue and on the pull request); the comment says who
// stopped it, the handle is unassigned, and a reader's stop does nothing.
func TestFlowFixStopEveryPhase(t *testing.T) {
	tests := []struct {
		name string
		// at brings the run to the phase and returns the subject to stop on.
		at   func(t *testing.T, f *flow, is forge.Issue) forge.Subject
		want string
		plan bool
	}{
		{"while planning", func(t *testing.T, f *flow, is forge.Issue) forge.Subject {
			f.poll()
			return forge.IssueSubject(is.Number)
		}, "Stopped by `maintainer`. `/oak fix` starts over.", false},
		{"awaiting approval", func(t *testing.T, f *flow, is forge.Issue) forge.Subject {
			f.poll()
			f.settle()
			return forge.IssueSubject(is.Number)
		}, "Stopped by `maintainer`. `/oak fix` starts over.", true},
		{"while building", func(t *testing.T, f *flow, is forge.Issue) forge.Subject {
			f.poll()
			f.settle()
			f.fake.AddComment(repoA, forge.IssueSubject(is.Number), "maintainer", "/oak approve")
			f.poll()
			return forge.IssueSubject(is.Number)
		}, "Stopped by `maintainer`. `/oak fix` starts over.", true},
		{"pull request open, on the issue", func(t *testing.T, f *flow, is forge.Issue) forge.Subject {
			f.poll()
			f.settle()
			f.fake.AddComment(repoA, forge.IssueSubject(is.Number), "maintainer", "/oak approve")
			f.poll()
			f.settle()
			return forge.IssueSubject(is.Number)
		}, "Stopped by `maintainer`. #2 stays open for people to finish.", true},
		{"pull request open, on the pull request", func(t *testing.T, f *flow, is forge.Issue) forge.Subject {
			f.poll()
			f.settle()
			f.fake.AddComment(repoA, forge.IssueSubject(is.Number), "maintainer", "/oak approve")
			f.poll()
			f.settle()
			return forge.PullSubject(2)
		}, "Stopped by `maintainer`. #2 stays open for people to finish.", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixFlow(t, flowOpts{})
			f.save(fixFlowDef(t, "fix-issue-apply"))
			is := f.fake.AddIssue(repoA, "erin", "Main does nothing", "Running it does nothing at all.")
			f.assign(is.Number)
			s := tt.at(t, f, is)
			// A reader cannot stop it.
			f.fake.AddComment(repoA, s, "reader", "/oak stop")
			f.poll()
			if r := f.only(); r.State == engine.StateCancelled {
				t.Fatalf("a reader stopped the run")
			}
			stop := f.fake.AddComment(repoA, s, "maintainer", "/oak stop")
			f.poll()
			f.settleCancelled()
			r := f.wantRun(f.only(), engine.StateCancelled)
			if r.Outcome != "stopped" {
				t.Errorf("run = %+v", r)
			}
			f.endsWith(is.Number, tt.want)
			body := f.planComment(is.Number).Body
			if got := strings.Contains(body, "Scripted plan by the fake model"); got != tt.plan {
				t.Errorf("plan shown = %v, want %v:\n%s", got, tt.plan, body)
			}
			if got, _ := f.fake.GetIssue(t.Context(), repoA, is.Number); slices.Contains(got.Assignees, fixHandle) {
				t.Errorf("the handle is still assigned: %v", got.Assignees)
			}
			if !f.reacted(stop.ID, forge.ReactionThumbsUp) {
				t.Error("the stop got no thumbs-up")
			}
			n := len(f.jobs())
			f.poll()
			f.settle()
			if len(f.jobs()) != n {
				t.Error("a stopped run queued a job")
			}
		})
	}
}

// TestFlowFixCannotPlan: the model says why it cannot plan, the comment says
// so and how to retry, and nothing waits.
func TestFlowFixCannotPlan(t *testing.T) {
	f := newFixFlow(t, flowOpts{})
	f.llm.Respond = demoBut(featurekit.PhasePlan, 1, `{"phase":"plan","plan":{"summary":"","steps":[],"cannot_plan":"The issue does not say what should happen."}}`)
	f.save(fixFlowDef(t, "fix-issue-apply"))
	is := f.fake.AddIssue(repoA, "erin", "Main does nothing", "Running it does nothing at all.")
	f.assign(is.Number)
	f.poll()
	f.settle()
	r := f.wantRun(f.only(), engine.StateDone)
	if r.Outcome != "cannot_plan" || r.Reason != "The issue does not say what should happen." {
		t.Errorf("run = %+v", r)
	}
	want := forge.WithMarker(fixMarker, fixplan.NoPlanComment("", "The issue does not say what should happen."))
	if body := f.planComment(is.Number).Body; body != want {
		t.Errorf("comment:\n%s\nwant:\n%s", body, want)
	}
}

// TestFlowFixNoPullRequest covers the ways an approved plan ends without
// a pull request, each with the sentence the plan comment ends with:
// blocked, a protected path, too many files, no change at all, and every
// branch name taken.
func TestFlowFixNoPullRequest(t *testing.T) {
	tests := []struct {
		name    string
		respond string // implement finish after one call, "" for the demo
		edit    func(f *flow)
		def     func(*workflow.Definition)
		want    string
		outcome string
	}{
		{name: "blocked", respond: `{"phase":"implement","change":{"title":"x","summary":"x","bullets":["x"],"tests":{"status":"not_run"},"blocked":"main.go has no function to change."}}`,
			want:    "No pull request: The plan could not be implemented as written: main.go has no function to change. `/oak fix <change>` to try again.",
			outcome: "blocked"},
		{name: "no change", respond: `{"phase":"implement","change":{"title":"fix: x","summary":"Done.","bullets":["x"],"tests":{"status":"not_run"}}}`,
			want: "No pull request: The job ended without changing a file. `/oak fix <change>` to try again.", outcome: "failed"},
		// Only the pull request step's cap: with the setting the implement job
		// would be told the cap too and stop before the step that checks it.
		{name: "too many files", def: withInput("pr", "max_changed_files", int64(1)), want: "No pull request: The change touches 2 files, more than the 1 allowed here. `/oak fix <change>` to try again.", outcome: "failed"},
		{name: "protected path", def: withSetting("protected_paths", []string{"fakefix_test.go"}), want: "No pull request: The change touches `fakefix_test.go`, which is protected in this repository. `/oak fix <change>` to try again.", outcome: "failed"},
		{name: "every branch taken", edit: func(f *flow) {
			for _, n := range fixplan.BranchNames(fixBranch1) {
				f.fake.SetBranch(repoA, n, f.base)
			}
		}, want: "No pull request: The branches `oakassistant/issue-1` to `oakassistant/issue-1-9` all exist already; delete the ones that are not needed, then try again. `/oak fix <change>` to try again.", outcome: "failed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixFlow(t, flowOpts{})
			if tt.respond != "" {
				f.llm.Respond = demoBut(featurekit.PhaseImplement, 1, tt.respond)
			}
			if tt.edit != nil {
				tt.edit(f)
			}
			d := fixFlowDef(t, "fix-issue-apply")
			if tt.def != nil {
				tt.def(d)
			}
			f.save(d)
			is := f.fake.AddIssue(repoA, "erin", "Main does nothing", "Running it does nothing at all.")
			f.assign(is.Number)
			f.poll()
			f.settle()
			f.fake.AddComment(repoA, forge.IssueSubject(is.Number), "maintainer", "/oak approve")
			f.poll()
			f.settle()
			r := f.wantRun(f.only(), engine.StateFailed)
			if r.Outcome != tt.outcome {
				t.Errorf("run = %+v", r)
			}
			f.endsWith(is.Number, tt.want)
			if n := len(f.fake.OpenedPulls(repoA)); n != 0 || len(f.fake.Commits(repoA)) != 0 {
				t.Errorf("pulls %d, commits %d", n, len(f.fake.Commits(repoA)))
			}
		})
	}
}

// TestFlowFixTakenBranch: a branch under the plain name that the run did not
// create is left alone, and the run claims the next free name.
func TestFlowFixTakenBranch(t *testing.T) {
	f := newFixFlow(t, flowOpts{})
	f.fake.SetBranch(repoA, fixBranch1, f.base)
	f.fake.SetBranch(repoA, fixBranch1+"-2", f.base)
	_, pr := approvedPull(t, f)
	if pr.HeadRef != fixBranch1+"-3" {
		t.Errorf("head = %s", pr.HeadRef)
	}
	if b, _ := f.fake.GetBranch(t.Context(), repoA, fixBranch1); b.SHA != f.base {
		t.Errorf("the taken branch moved to %s", b.SHA)
	}
	if c := f.fake.Commits(repoA); len(c) != 1 || c[0].Branch != fixBranch1+"-3" {
		t.Errorf("commits = %+v", c)
	}
}

// defFrom decodes a definition for the flow's repository.
func defFrom(t *testing.T, y string) *workflow.Definition {
	t.Helper()
	d, err := workflow.DecodeYAML([]byte(y))
	if err != nil {
		t.Fatal(err)
	}
	d.Repositories = []string{repoRef}
	return d
}

// settleCancelled is settle for a test that cancels a job its runner may
// already be starting: the runner's refusal of the cancelled job is the
// expected end, any other runner error still fails.
func (f *flow) settleCancelled() {
	f.t.Helper()
	f.settleWith(func(err error) bool { return strings.Contains(err.Error(), "was cancelled") })
}

// failIn is the demo model with every request of phase answered in plain
// text, which ends that job failed.
func failIn(phase string) func(agenttest.Request, int) agenttest.Turn {
	demo := agenttest.Demo(agenttest.DemoOptions{AreaFile: "main.go"})
	return func(req agenttest.Request, i int) agenttest.Turn {
		if fixPhaseOf(req) == phase {
			return agenttest.TextTurn("I would rather not.")
		}
		return demo(req, i)
	}
}

// TestFlowFixJobFails: a plan, a revision or an implement job that fails ends
// the run, and the plan comment's last line says why in one sentence and how
// to retry ("No plan", "No new plan", "No pull request"), with the job's error
// cut to its first sentence.
func TestFlowFixJobFails(t *testing.T) {
	t.Run("first plan", func(t *testing.T) {
		f := newFixFlow(t, flowOpts{})
		f.llm.Respond = failIn(featurekit.PhasePlan)
		f.save(fixFlowDef(t, "fix-issue-apply"))
		is := f.fake.AddIssue(repoA, "erin", "Main does nothing", "Running it does nothing at all.")
		f.assign(is.Number)
		f.poll()
		f.settle()
		j := f.fixJobs()[featurekit.PhasePlan][0]
		j, _ = f.m.Get(t.Context(), j.ID)
		f.wantRun(f.only(), engine.StateFailed)
		want := "No plan: " + fixplan.EndReason(j.Error) + " `/oak fix` to try again."
		if body := f.planComment(is.Number).Body; body != forge.WithMarker(fixMarker, fixplan.StatusComment(nil, want)) {
			t.Errorf("comment =\n%s\nwant last line %q", body, want)
		}
	})
	t.Run("revision", func(t *testing.T) {
		f := newFixFlow(t, flowOpts{})
		is := planned(t, f, "fix-issue-apply")
		f.llm.Respond = failIn(featurekit.PhasePlan)
		f.fake.AddComment(repoA, forge.IssueSubject(is.Number), "maintainer", "/oak fix keep the metrics")
		f.poll()
		f.settle()
		js := f.fixJobs()[featurekit.PhasePlan]
		j, _ := f.m.Get(t.Context(), js[len(js)-1].ID)
		f.wantRun(f.only(), engine.StateFailed)
		body := f.planComment(is.Number).Body
		if !strings.Contains(body, "1. `main.go`") {
			t.Errorf("the earlier plan is gone:\n%s", body)
		}
		f.endsWith(is.Number, "No new plan: "+fixplan.EndReason(j.Error)+" `/oak fix <change>` to try again.")
	})
	t.Run("implement", func(t *testing.T) {
		f := newFixFlow(t, flowOpts{})
		f.llm.Respond = failIn(featurekit.PhaseImplement)
		is := planned(t, f, "fix-issue-apply")
		f.fake.AddComment(repoA, forge.IssueSubject(is.Number), "maintainer", "/oak approve")
		f.poll()
		f.settle()
		j, _ := f.m.Get(t.Context(), f.fixJobs()[featurekit.PhaseImplement][0].ID)
		f.wantRun(f.only(), engine.StateFailed)
		f.endsWith(is.Number, "No pull request: "+fixplan.EndReason(j.Error)+" `/oak fix <change>` to try again.")
		// The advertised command starts over; approve no longer applies.
		ap := f.fake.AddComment(repoA, forge.IssueSubject(is.Number), "maintainer", "/oak approve")
		f.poll()
		f.settle()
		if !f.reacted(ap.ID, forge.ReactionConfused) || len(f.runs()) != 1 {
			t.Errorf("approve on the ended run: confused %v, runs %d", f.reacted(ap.ID, forge.ReactionConfused), len(f.runs()))
		}
		f.llm.Respond = agenttest.Demo(agenttest.DemoOptions{AreaFile: "main.go"})
		f.fake.AddComment(repoA, forge.IssueSubject(is.Number), "maintainer", "/oak fix smaller steps")
		f.poll()
		f.settle()
		if n := len(f.runs()); n != 2 {
			t.Errorf("runs after /oak fix = %d", n)
		}
	})
}
