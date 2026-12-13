package fixissue

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/features"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
)

const timeoutError = "The job did not finish within the job timeout of 30m0s. Raise the job timeout under Settings, then retry."

func (e *env) ended(j features.Job, reason string) {
	e.t.Helper()
	if err := e.f.JobEnded(e.t.Context(), e.fake, e.repo, j, reason); err != nil {
		e.t.Fatalf("JobEnded: %v", err)
	}
}

func (e *env) preparedPlan(issue int, ev forge.Event) features.Job {
	e.t.Helper()
	j := e.job(features.PhasePlan, forge.IssueSubject(issue), features.ModeApply)
	j.Event = ev
	if _, err := e.f.Prepare(e.t.Context(), e.fake, e.repo, j); err != nil {
		e.t.Fatalf("Prepare plan: %v", err)
	}
	return j
}

func TestJobEndedPlan(t *testing.T) {
	t.Run("first plan", func(t *testing.T) {
		e := setup(t)
		is := e.fake.AddIssue(repoA, "alice", "Retry loops forever", "boom")
		j := e.preparedPlan(is.Number, forge.Event{})
		e.ended(j, timeoutError)
		r := e.run(is.Number)
		want := "No plan: The job did not finish within the job timeout of 30m0s. `/oak fix` to try again."
		if r.state != stateStopped || r.status != want {
			t.Errorf("run = %+v", r)
		}
		if body := e.planComment(is.Number).Body; !strings.HasSuffix(body, planHeader+"\n\n"+want+"\n") {
			t.Errorf("comment =\n%s", body)
		}
		// The stopped run starts over on the advertised command.
		if ts := e.command(forge.IssueSubject(is.Number), "maint", "/oak fix", features.ModeApply); len(ts) != 1 {
			t.Errorf("fix after the failed plan = %+v", ts)
		}
	})
	t.Run("revision", func(t *testing.T) {
		e := setup(t)
		is := e.fake.AddIssue(repoA, "alice", "Retry loops forever", "boom")
		e.plan(is.Number, features.ModeApply, forge.Event{})
		c := e.fake.AddComment(repoA, forge.IssueSubject(is.Number), "maint", "/oak fix keep the metrics")
		j := e.preparedPlan(is.Number, e.commentEvent(c))
		e.ended(j, "The model did not finish the task (max steps).")
		body := e.planComment(is.Number).Body
		if e.run(is.Number).state != stateStopped || !strings.Contains(body, "1. `internal/auth/retry.go`") ||
			!strings.HasSuffix(body, "\nNo new plan: The model did not finish the task (max steps). `/oak fix <change>` to try again.\n") {
			t.Errorf("comment =\n%s", body)
		}
	})
	t.Run("skip of its own", func(t *testing.T) {
		e := setup(t)
		is := e.fake.AddIssue(repoA, "alice", "Retry loops forever", "boom")
		e.opened(is.Number)
		before := e.planComment(is.Number).Body
		// Prepare skips a plan while the run is being built; its end must not
		// stop the run.
		j := e.job(features.PhasePlan, forge.IssueSubject(is.Number), features.ModeApply)
		if _, err := e.f.Prepare(t.Context(), e.fake, e.repo, j); !isSkip(err) {
			t.Fatalf("Prepare = %v", err)
		}
		e.ended(j, skipBuilding)
		if r := e.run(is.Number); r.state != statePROpen || e.planComment(is.Number).Body != before {
			t.Errorf("run = %+v", r)
		}
	})
}

func TestJobEndedImplement(t *testing.T) {
	t.Run("failed", func(t *testing.T) {
		e := setup(t)
		is := e.fake.AddIssue(repoA, "alice", "Retry loops forever", "boom")
		e.approved(is.Number)
		j := e.implementJob(is.Number, nil)
		if body := e.planComment(is.Number).Body; !strings.HasSuffix(body, "working on it.\n") {
			t.Fatalf("comment before =\n%s", body)
		}
		e.ended(j, "The job was not finished after 40 steps. Raise the steps for fix_issue under Settings, then retry. Ask @alice.")
		body := e.planComment(is.Number).Body
		want := "\nNo pull request: The job was not finished after 40 steps. `/oak fix <change>` to try again.\n"
		if r := e.run(is.Number); r.state != stateStopped || !strings.HasSuffix(body, want) || strings.Contains(body, "@alice") {
			t.Errorf("state %s, comment =\n%s", r.state, body)
		}
		// The hint is truthful: approve no longer applies, fix starts over.
		if ts := e.command(forge.IssueSubject(is.Number), "maint", "/oak approve", features.ModeApply); len(ts) != 0 {
			t.Errorf("approve on the stopped run = %+v", ts)
		}
		if ts := e.command(forge.IssueSubject(is.Number), "maint", "/oak fix smaller steps", features.ModeApply); len(ts) != 1 ||
			ts[0].Phase != features.PhasePlan {
			t.Errorf("fix on the stopped run = %+v", ts)
		}
	})
	t.Run("long and unsafe reason", func(t *testing.T) {
		e := setup(t)
		is := e.fake.AddIssue(repoA, "alice", "Retry loops forever", "boom")
		e.approved(is.Number)
		j := e.implementJob(is.Number, nil)
		e.ended(j, "Ask @alice <!-- oakassistant:x --> "+strings.Repeat("word ", 100))
		st := e.run(is.Number).status
		if strings.Contains(st, "@alice") || strings.Contains(st, "<!--") || len([]rune(st)) > maxEndReason+80 ||
			!strings.Contains(st, "...") {
			t.Errorf("status = %q", st)
		}
	})
	t.Run("does not overwrite what the feature wrote", func(t *testing.T) {
		for _, tt := range []struct {
			name   string
			before func(e *env, j features.Job)
		}{
			{"refused change set", func(e *env, j features.Job) {
				if _, err := e.f.Publish(e.t.Context(), e.fake, e.repo, j, json.RawMessage(changeResult), false); err != nil {
					e.t.Fatal(err)
				}
			}},
			{"stopped by a person", func(e *env, j features.Job) {
				e.command(forge.IssueSubject(j.Subject.Number), "maint", "/oak stop", features.ModeApply)
			}},
			{"pull request opened", func(e *env, j features.Job) {
				j.Changes = changes("a.go")
				if _, err := e.f.Publish(e.t.Context(), e.fake, e.repo, j, json.RawMessage(changeResult), false); err != nil {
					e.t.Fatal(err)
				}
			}},
		} {
			t.Run(tt.name, func(t *testing.T) {
				e := setup(t)
				is := e.fake.AddIssue(repoA, "alice", "Retry loops forever", "boom")
				e.approved(is.Number)
				j := e.implementJob(is.Number, nil)
				tt.before(e, j)
				state, body := e.run(is.Number).state, e.planComment(is.Number).Body
				e.ended(j, "Publishing failed: whatever.")
				if r := e.run(is.Number); r.state != state || e.planComment(is.Number).Body != body {
					t.Errorf("state %s -> %s, comment =\n%s", state, r.state, e.planComment(is.Number).Body)
				}
			})
		}
	})
	t.Run("dry run", func(t *testing.T) {
		e := setup(t)
		is := e.fake.AddIssue(repoA, "alice", "Retry loops forever", "boom")
		e.approved(is.Number)
		j := e.implementJob(is.Number, nil)
		j.DryRun = true
		e.ended(j, timeoutError)
		if r := e.run(is.Number); r.state != stateImplement {
			t.Errorf("state = %s", r.state)
		}
	})
}

func TestJobEndedFeedback(t *testing.T) {
	e := setup(t)
	is := e.fake.AddIssue(repoA, "alice", "Retry loops forever", "boom")
	pull := e.opened(is.Number)
	e.fake.AddFeedback(repoA, pull.Number, forge.Feedback{Kind: forge.FeedbackInline, Author: "maint", Body: "rename this", Path: "a.go", Line: 1})
	ts := e.watch(features.ModeApply)
	if len(ts) != 1 {
		t.Fatalf("triggers = %+v", ts)
	}
	j, _, _ := e.feedbackJob(pull, forge.Event{})
	before := e.run(is.Number)
	comments := len(e.fake.Comments(repoA, forge.PullSubject(pull.Number))) + len(e.fake.Comments(repoA, forge.IssueSubject(is.Number)))
	e.ended(j, timeoutError)
	after := e.run(is.Number)
	if after.state != statePROpen || after.status != before.status || after.feedbackKey != before.feedbackKey {
		t.Errorf("run = %+v", after)
	}
	if n := len(e.fake.Comments(repoA, forge.PullSubject(pull.Number))) + len(e.fake.Comments(repoA, forge.IssueSubject(is.Number))); n != comments {
		t.Errorf("comments %d -> %d", comments, n)
	}
	// The same feedback is not asked for again on its own (that would rerun
	// a job that may fail for good), but a command or new feedback is.
	if ts := e.watch(features.ModeApply); len(ts) != 0 {
		t.Errorf("watch after the failure = %+v", ts)
	}
	if ts := e.command(forge.PullSubject(pull.Number), "maint", "/oak fix rename it", features.ModeApply); len(ts) != 1 {
		t.Errorf("fix on the pull request = %+v", ts)
	}
	e.fake.AddFeedback(repoA, pull.Number, forge.Feedback{Kind: forge.FeedbackInline, Author: "maint", Body: "and this", Path: "a.go", Line: 2})
	if ts := e.watch(features.ModeApply); len(ts) != 1 {
		t.Errorf("watch after new feedback = %+v", ts)
	}
}

func TestEndReason(t *testing.T) {
	for in, want := range map[string]string{
		"":                              "The job ended without a result.",
		"One. Two.":                     "One.",
		"No full stop":                  "No full stop.",
		"  spread\nover   lines.  ":     "spread over lines.",
		"Version 1.2 broke. Then more.": "Version 1.2 broke.",
	} {
		if got := endReason(in); got != want {
			t.Errorf("endReason(%q) = %q, want %q", in, got, want)
		}
	}
}
