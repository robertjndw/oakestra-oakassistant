package fix

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/fixplan"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge/forgetest"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
	"github.com/robertjndw/oakestra-oakassistant/internal/kit"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
)

var repoA = forge.Repo{Owner: "oak", Name: "app"}

const (
	bot  = "oak-bot[bot]"
	base = forgetest.DefaultHeadSHA
)

var demoPlan = kit.FixPlan{Summary: "Stop the retry loop.", Steps: []kit.FixStep{{Path: "a.go", Change: "check expiry"}}}

func setup(t *testing.T) (*forgetest.Fake, steps.Env, forge.Issue) {
	t.Helper()
	f := forgetest.New(bot)
	f.AddRepo(repoA)
	f.SetPermission(repoA, "maint", forge.PermissionWrite)
	f.SetPermission(repoA, "reader", forge.PermissionRead)
	is := f.AddIssue(repoA, "alice", "Retry loops forever", "boom")
	env := steps.Env{Run: steps.Run{ID: "run1"}, Repository: forge.Repository{ID: "r1", ConnectionID: "c1", Repo: repoA},
		RepositoryRef: "fake:oak/app", Forge: f, Item: steps.Item{Subject: forge.IssueSubject(is.Number)}, Inputs: map[string]any{}}
	env.Target, env.TargetForge = env.Repository, f
	return f, env, is
}

type memClaim struct{ raw json.RawMessage }

func (m *memClaim) claim() *steps.Claim {
	return steps.NewClaim(m.raw, func(_ context.Context, raw json.RawMessage) error { m.raw = raw; return nil })
}

func failReason(err error) string {
	if fe, ok := errors.AsType[*steps.FailError](err); ok {
		return fe.Reason
	}
	if se, ok := errors.AsType[*steps.SkipError](err); ok {
		return "skip: " + se.Reason
	}
	if err != nil {
		return "error: " + err.Error()
	}
	return ""
}

func planBody(f *forgetest.Fake, issue int) string {
	for _, c := range f.Comments(repoA, forge.IssueSubject(issue)) {
		if forge.HasMarker(c.Body, fixplan.Marker) {
			return c.Body
		}
	}
	return ""
}

// ended is run.* in finally for a run that ended in state with outcome at
// a step of type uses ("" for a wait or an end).
func ended(state, outcome, uses, reason string) map[string]any {
	run := map[string]any{"state": state, "outcome": outcome}
	if uses != "" {
		run["uses"] = uses
	}
	if reason != "" {
		run["reason"] = reason
	}
	return run
}

// TestPostStatus: each status writes its line in place of the last one, a
// line of a live run never replaces one that ended it, an unchanged line
// writes nothing, and a comment someone deleted is not posted again once the
// plan was posted.
func TestPostStatus(t *testing.T) {
	post := func(t *testing.T, env steps.Env, in, run map[string]any) (steps.Result, error) {
		t.Helper()
		env.Inputs = in
		if run != nil {
			env.Data = map[string]any{"run": run}
		}
		return (&PostStatus{}).Run(t.Context(), env, (&memClaim{}).claim())
	}
	pull7 := map[string]any{"number": int64(7)}
	stopped := ended("cancelled", "stopped", "fix.implement", "")
	stopped["event"] = map[string]any{"author": "maint"}
	t.Run("lines", func(t *testing.T) {
		for _, tt := range []struct {
			name string
			in   map[string]any
			run  map[string]any
			pr   func(*forge.PullRequest)
			want string
		}{
			{"approved", map[string]any{"status": "approved", "by": "maint"}, nil, nil, "Approved by `maint`, working on it."},
			{"opened", map[string]any{"status": "opened", "pull": pull7}, nil, nil, "Opened #7."},
			{"stopped", map[string]any{"status": "run_ended"}, stopped, nil, "Stopped by `maint`. `/oak fix` starts over."},
			{"stopped with a pull request", map[string]any{"status": "run_ended", "pull": pull7}, stopped, nil,
				"Stopped by `maint`. #7 stays open for people to finish."},
			{"expired", map[string]any{"status": "run_ended", "days": int64(3)}, ended("cancelled", "timeout", "", "Nobody approved the plan in time."), nil,
				"Expired: nobody approved this plan in 3 days. `/oak fix` starts over."},
			{"plan failed", map[string]any{"status": "run_ended"}, ended("failed", "failed", "fix.plan", "The job did not finish within the job timeout of 30m0s. Raise it."), nil,
				"No new plan: The job did not finish within the job timeout of 30m0s. `/oak fix <change>` to try again."},
			{"plan comment failed", map[string]any{"status": "run_ended"}, ended("failed", "failed", "fix.post_plan", "The forge refused the comment."), nil,
				"No new plan: The forge refused the comment. `/oak fix <change>` to try again."},
			{"build failed", map[string]any{"status": "run_ended"}, ended("failed", "failed", "fix.implement", "The job was not finished after 40 steps. Raise the steps. Ask @alice."), nil,
				"No pull request: The job was not finished after 40 steps. `/oak fix <change>` to try again."},
			{"pull request failed", map[string]any{"status": "run_ended"}, ended("cancelled", "cancelled", "forge.open_pull", "The run was cancelled."), nil,
				"No pull request: The run was cancelled. `/oak fix <change>` to try again."},
			{"blocked", map[string]any{"status": "run_ended"}, ended("failed", "blocked", "", fixplan.ReasonBlocked("a.go is gone. Really.")), nil,
				"No pull request: The plan could not be implemented as written: a.go is gone. Really. `/oak fix <change>` to try again."},
			{"not approved", map[string]any{"status": "run_ended"}, ended("cancelled", "not_approved", "", "The plan was revised as often as one run allows and never approved."), nil,
				"No pull request: The plan was revised as often as one run allows and never approved. `/oak fix <change>` to try again."},
			{"merged", map[string]any{"status": "pull_ended", "pull": pull7}, nil, func(p *forge.PullRequest) { p.State, p.Merged = forge.StateClosed, true }, "Merged in #7."},
			{"closed", map[string]any{"status": "pull_ended", "pull": pull7}, nil, func(p *forge.PullRequest) { p.State = forge.StateClosed },
				"#7 was closed without merging. `/oak fix` starts over."},
			{"gone", map[string]any{"status": "pull_ended", "pull": pull7}, nil, nil, "#7 was closed without merging. `/oak fix` starts over."},
		} {
			t.Run(tt.name, func(t *testing.T) {
				f, env, is := setup(t)
				f.AddComment(repoA, forge.IssueSubject(is.Number), bot, forge.WithMarker(fixplan.Marker, fixplan.PlanComment(demoPlan, "footer")))
				if tt.pr != nil {
					pr := f.AddPull(repoA, forge.PullRequest{Title: "fix", Author: forge.User{Login: bot}})
					tt.in = maps.Clone(tt.in)
					tt.in["pull"] = map[string]any{"number": int64(pr.Number)}
					tt.want = strings.ReplaceAll(tt.want, "#7", "#"+strconv.Itoa(pr.Number))
					f.UpdatePull(repoA, pr.Number, tt.pr)
				}
				if _, err := post(t, env, tt.in, tt.run); err != nil {
					t.Fatal(err)
				}
				if body := planBody(f, is.Number); !strings.HasSuffix(body, "\n\n"+tt.want+"\n") || !strings.Contains(body, "1. `a.go`") {
					t.Errorf("comment =\n%s", body)
				}
			})
		}
	})
	// Nothing to add: the comment keeps its line, and the step says why.
	t.Run("quiet", func(t *testing.T) {
		withPull := map[string]any{"status": "run_ended", "pull": pull7}
		runEnded := map[string]any{"status": "run_ended"}
		for _, tt := range []struct {
			name string
			in   map[string]any
			run  map[string]any
			open bool
		}{
			{"done", runEnded, ended("done", "", "", ""), false},
			{"cannot plan", runEnded, ended("done", "cannot_plan", "", "Too big."), false},
			{"failure after the pull request opened", withPull, ended("failed", "failed", "fix.post_status", "The forge refused."), false},
			{"timeout with a pull request", withPull, ended("cancelled", "timeout", "", ""), false},
			{"issue closed", runEnded, ended("cancelled", "issue_closed", "fix.plan", ""), false},
			{"plan comment deleted", runEnded, ended("cancelled", "comment_deleted", "", ""), false},
			{"replaced", runEnded, ended("cancelled", "replaced", "fix.plan", ""), false},
			{"workflow deleted", runEnded, ended("cancelled", "deleted", "fix.implement", ""), false},
			{"wait failed", runEnded, ended("failed", "failed", "", "The forge kept failing."), false},
			{"cancelled while waiting", runEnded, ended("cancelled", "cancelled", "", "The run was cancelled."), false},
			{"pull request still open", map[string]any{"status": "pull_ended", "pull": pull7}, nil, true},
		} {
			t.Run(tt.name, func(t *testing.T) {
				f, env, is := setup(t)
				f.AddComment(repoA, forge.IssueSubject(is.Number), bot, forge.WithMarker(fixplan.Marker, fixplan.PlanComment(demoPlan, "footer")))
				in := maps.Clone(tt.in)
				if tt.open {
					pr := f.AddPull(repoA, forge.PullRequest{Title: "fix", Author: forge.User{Login: bot}})
					in["pull"] = map[string]any{"number": int64(pr.Number)}
				}
				res, err := post(t, env, in, tt.run)
				if err != nil || res.Note == "" || f.Calls("UpsertComment") != 0 || fixplan.LastLine(planBody(f, is.Number)) != "footer" {
					t.Errorf("err %v, note %q, comment\n%s", err, res.Note, planBody(f, is.Number))
				}
			})
		}
	})
	t.Run("run_ended outside finally", func(t *testing.T) {
		_, env, _ := setup(t)
		if _, err := post(t, env, map[string]any{"status": "run_ended"}, nil); !strings.Contains(failReason(err), "finally") {
			t.Errorf("err = %v", err)
		}
	})
	t.Run("no plan on a first plan", func(t *testing.T) {
		f, env, is := setup(t)
		if _, err := post(t, env, map[string]any{"status": "run_ended"}, ended("failed", "failed", "fix.plan", "The model did not finish.")); err != nil {
			t.Fatal(err)
		}
		want := forge.WithMarker(fixplan.Marker, fixplan.StatusComment(nil, "No plan: The model did not finish. `/oak fix` to try again."))
		if body := planBody(f, is.Number); body != want {
			t.Errorf("comment =\n%s", body)
		}
	})
	t.Run("long and unsafe reason", func(t *testing.T) {
		f, env, is := setup(t)
		run := ended("failed", "failed", "fix.implement", "Ask @alice <!-- oakassistant:x --> "+strings.Repeat("word ", 100))
		if _, err := post(t, env, map[string]any{"status": "run_ended"}, run); err != nil {
			t.Fatal(err)
		}
		st := fixplan.LastLine(planBody(f, is.Number))
		if strings.Contains(st, "@alice") || strings.Contains(st, "<!--") || !strings.Contains(st, "...") || len([]rune(st)) > 160+80 {
			t.Errorf("status = %q", st)
		}
	})
	t.Run("never over an ending", func(t *testing.T) {
		f, env, is := setup(t)
		f.AddComment(repoA, forge.IssueSubject(is.Number), bot, forge.WithMarker(fixplan.Marker, fixplan.PlanComment(demoPlan, "Stopped by `maint`. `/oak fix` starts over.")))
		before := planBody(f, is.Number)
		if _, err := post(t, env, map[string]any{"status": "opened", "pull": pull7}, nil); err != nil {
			t.Fatal(err)
		}
		if planBody(f, is.Number) != before || f.Calls("UpsertComment") != 0 {
			t.Errorf("a live line replaced the ending:\n%s", planBody(f, is.Number))
		}
	})
	t.Run("unchanged", func(t *testing.T) {
		f, env, is := setup(t)
		f.AddComment(repoA, forge.IssueSubject(is.Number), bot, forge.WithMarker(fixplan.Marker, fixplan.PlanComment(demoPlan, "Opened #7.")))
		if _, err := post(t, env, map[string]any{"status": "opened", "pull": pull7}, nil); err != nil {
			t.Fatal(err)
		}
		if n := f.Calls("UpsertComment"); n != 0 {
			t.Errorf("UpsertComment = %d", n)
		}
	})
	t.Run("deleted after posting", func(t *testing.T) {
		f, env, is := setup(t)
		res, err := post(t, env, map[string]any{"status": "run_ended", "posted": "done"}, stopped)
		if err != nil || planBody(f, is.Number) != "" || res.Note == "" {
			t.Errorf("err %v, comment %q, note %q", err, planBody(f, is.Number), res.Note)
		}
	})
	t.Run("stopped before any plan", func(t *testing.T) {
		f, env, is := setup(t)
		if _, err := post(t, env, map[string]any{"status": "run_ended"}, stopped); err != nil {
			t.Fatal(err)
		}
		if want := forge.WithMarker(fixplan.Marker, fixplan.StatusComment(nil, "Stopped by `maint`. `/oak fix` starts over.")); planBody(f, is.Number) != want {
			t.Errorf("comment =\n%s", planBody(f, is.Number))
		}
	})
	t.Run("dry run after the plan was shown", func(t *testing.T) {
		f, env, _ := setup(t)
		env.Run.DryRun = true
		res, err := post(t, env, map[string]any{"status": "building", "posted": "done"}, nil)
		if err != nil || res.Preview == nil || res.Preview.Body != fixplan.StatusBuilding() || strings.Contains(res.Note, "deleted") ||
			!strings.Contains(res.Note, "Dry run") || f.Calls("UpsertComment") != 0 {
			t.Errorf("err %v, preview %+v, note %q", err, res.Preview, res.Note)
		}
	})
	t.Run("dry run", func(t *testing.T) {
		f, env, _ := setup(t)
		env.Run.DryRun = true
		res, err := post(t, env, map[string]any{"status": "run_ended"}, stopped)
		if err != nil || res.Preview == nil || res.Preview.Posted || f.Calls("UpsertComment") != 0 {
			t.Errorf("err %v, preview %+v", err, res.Preview)
		}
	})
}

// TestPlanFinalize covers the plan result and the cannot-plan case.
func TestPlanFinalize(t *testing.T) {
	_, env, _ := setup(t)
	for _, tt := range []struct {
		result, outcome, fail string
	}{
		{`{"phase":"plan","plan":{"summary":"Do it.","steps":[{"path":"a.go","change":"x"}]}}`, "planned", ""},
		{`{"phase":"plan","plan":{"summary":"","steps":[],"cannot_plan":"The issue says nothing."}}`, "cannot_plan", ""},
		{`{"phase":"plan","plan":{"summary":"Do it.","steps":[]}}`, "", "The plan has no summary or no steps and does not say why."},
		{`{"phase":"implement","change":{"title":"x"}}`, "", "The model's result is not a plan."},
	} {
		res, err := (&Plan{}).Finalize(t.Context(), env, steps.AgentResult{Result: json.RawMessage(tt.result)})
		if got := failReason(err); got != tt.fail || res.Outcome != tt.outcome {
			t.Errorf("%s: outcome %q, fail %q", tt.result, res.Outcome, got)
		}
		if tt.outcome == "cannot_plan" && res.Outputs["reason"] != "The issue says nothing." {
			t.Errorf("outputs = %+v", res.Outputs)
		}
	}
}

// TestPlanPrepare: a change request revises the loop's plan, a note on a new
// run revises the plan an earlier run left unless its pull request was merged
// or closed, and the earlier run's ending goes with it.
func TestPlanPrepare(t *testing.T) {
	planOut := map[string]any{"summary": "Old plan.", "steps": []any{map[string]any{"path": "a.go", "change": "x"}}}
	inputsOf := func(t *testing.T, env steps.Env) kit.FixInputs {
		t.Helper()
		p, err := (&Plan{}).Prepare(t.Context(), env)
		if err != nil {
			t.Fatal(err)
		}
		var in kit.FixInputs
		if err := json.Unmarshal(p.Inputs, &in); err != nil {
			t.Fatal(err)
		}
		if p.ToolSet != jobapi.ToolSetReadOnly {
			t.Errorf("prepared = %+v", p)
		}
		return in
	}
	t.Run("change request", func(t *testing.T) {
		_, env, _ := setup(t)
		env.Inputs = map[string]any{"change_request": "use a context", "change_request_author": "maint", "note": "first note", "previous_plan": planOut}
		in := inputsOf(t, env)
		if in.Note != "use a context" || in.NoteAuthor != "maint" || in.Previous == nil || in.Previous.Plan.Summary != "Old plan." ||
			in.MaxChangedFiles != 20 || len(in.ProtectedPaths) != 1 || in.ProtectedPaths[0] != ".github/" {
			t.Errorf("inputs = %+v", in)
		}
	})
	for _, tt := range []struct {
		name, last, outcome string
		previous            bool
	}{
		{"after a stop", "Stopped by `maint`. `/oak fix` starts over.", "Stopped by `maint`. `/oak fix` starts over.", true},
		{"after a failure", "No pull request: The job failed. `/oak fix <change>` to try again.", "No pull request: The job failed. `/oak fix <change>` to try again.", true},
		{"while waiting", "👍 to start", "", true},
		{"after a merge", "Merged in #7.", "", false},
		{"after a close", "#7 was closed without merging. `/oak fix` starts over.", "", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f, env, is := setup(t)
			f.AddComment(repoA, forge.IssueSubject(is.Number), bot, forge.WithMarker(fixplan.Marker, fixplan.PlanComment(demoPlan, tt.last)))
			env.Inputs = map[string]any{"note": "smaller", "note_author": "maint"}
			env.Previous = &steps.Previous{Outputs: map[string]any{"plan": planOut}}
			in := inputsOf(t, env)
			if in.Note != "smaller" || in.NoteAuthor != "maint" || (in.Previous != nil) != tt.previous {
				t.Fatalf("inputs = %+v", in)
			}
			if tt.previous && in.Previous.Outcome != tt.outcome {
				t.Errorf("outcome = %q", in.Previous.Outcome)
			}
		})
	}
	t.Run("no note, no previous", func(t *testing.T) {
		_, env, _ := setup(t)
		env.Previous = &steps.Previous{Outputs: map[string]any{"plan": planOut}}
		if in := inputsOf(t, env); in.Previous != nil || in.Note != "" {
			t.Errorf("inputs = %+v", in)
		}
	})
	t.Run("closed issue", func(t *testing.T) {
		f, env, is := setup(t)
		f.UpdateIssue(repoA, is.Number, func(i *forge.Issue) { i.State = forge.StateClosed })
		if _, err := (&Plan{}).Prepare(t.Context(), env); !strings.HasPrefix(failReason(err), "skip: ") {
			t.Errorf("err = %v", err)
		}
	})
}

// TestImplementFinalize: the change set is held to the commit rules and to the
// commit the server pinned, a blocked plan ends with its sentence, and the
// tested line follows the runner's report.
func TestImplementFinalize(t *testing.T) {
	_, env, _ := setup(t)
	const change = `{"phase":"implement","change":{"title":"fix: stop retrying.","summary":"Retry stops.","bullets":["x"],"tests":{"status":"passed","command":"make test"}}}`
	cs := func(paths ...string) *jobapi.ChangeSet {
		c := &jobapi.ChangeSet{BaseSHA: base}
		for _, p := range paths {
			c.Files = append(c.Files, jobapi.FileChange{Path: p, Mode: jobapi.ModeFile, Content: []byte("x\n")})
		}
		return c
	}
	for _, tt := range []struct {
		name     string
		result   string
		changes  *jobapi.ChangeSet
		checkout string
		runner   steps.RunnerReport
		outcome  string
		fail     string
		tested   string
	}{
		{"done, tested by the runner", change, cs("a.go"), base, steps.RunnerReport{RunTool: true, RunCalls: 2}, "done", "", "Tested: `make test` passed"},
		{"claims a test it could not run", change, cs("a.go"), base, steps.RunnerReport{}, "done", "", "Not run: no test command configured"},
		{"wrong base", change, cs("a.go"), "f00d", steps.RunnerReport{}, "", fixplan.ReasonWrongBase, ""},
		{"protected", change, cs(".github/x.yml"), base, steps.RunnerReport{}, "", "The change touches `.github/x.yml`, which is protected in this repository.", ""},
		{"nothing changed", change, nil, base, steps.RunnerReport{}, "", fixplan.ReasonNoChange, ""},
		{"blocked", `{"phase":"implement","change":{"title":"x","summary":"x","bullets":["x"],"tests":{"status":"not_run"},"blocked":"a.go is gone."}}`,
			nil, base, steps.RunnerReport{}, "blocked", "", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			res, err := (&Implement{}).Finalize(t.Context(), env, steps.AgentResult{JobID: "j1", Result: json.RawMessage(tt.result),
				Changes: tt.changes, Checkout: tt.checkout, Runner: tt.runner})
			if got := failReason(err); got != tt.fail || res.Outcome != tt.outcome {
				t.Fatalf("outcome %q, fail %q", res.Outcome, got)
			}
			if tt.outcome == "blocked" && res.Outputs["reason"] != "The plan could not be implemented as written: a.go is gone." {
				t.Errorf("outputs = %+v", res.Outputs)
			}
			if tt.tested != "" {
				body, _ := res.Outputs["body"].(string)
				if !strings.Contains(body, tt.tested) || !strings.HasPrefix(body, "Closes #1\n") || res.Outputs["title"] != "fix: stop retrying" {
					t.Errorf("outputs = %+v", res.Outputs)
				}
			}
		})
	}
}

// openPull adds the assistant's pull request from branch.
func openPull(f *forgetest.Fake, branch string) forge.PullRequest {
	f.SetBranch(repoA, branch, base)
	return f.AddPull(repoA, forge.PullRequest{Author: forge.User{Login: bot}, Title: "fix", HeadRef: branch, HeadSHA: base, BaseRef: "main", State: forge.StateOpen})
}

func pullIn(p forge.PullRequest) map[string]any {
	return map[string]any{"number": int64(p.Number), "repository": "fake:oak/app", "head_ref": p.HeadRef}
}

// TestFeedbackRound: a round takes the items its request counted and the ones
// earlier rounds left unanswered, never an item that came after its request,
// never an answered one, and only on the run's own open branch.
func TestFeedbackRound(t *testing.T) {
	f, env, _ := setup(t)
	p := openPull(f, "oakassistant/issue-1")
	a := f.AddFeedback(repoA, p.Number, forge.Feedback{Kind: forge.FeedbackReview, Author: "maint", State: forge.ReviewChangesRequested, Body: "A"})
	b := f.AddFeedback(repoA, p.Number, forge.Feedback{Kind: forge.FeedbackInline, Author: "maint", Body: "B", Path: "a.go", Line: 1})
	c := f.AddFeedback(repoA, p.Number, forge.Feedback{Kind: forge.FeedbackInline, Author: "maint", Body: "C, later", Path: "a.go", Line: 2})
	ref := func(fb forge.Feedback) map[string]any {
		return map[string]any{"kind": string(fb.Kind), "id": int64(fb.ID)}
	}
	env.Inputs = map[string]any{"pull": pullIn(p), "request": map[string]any{"feedback": []any{ref(b)}}, "answered": []any{}}
	// An earlier round took a and failed.
	env.Earlier = []steps.Earlier{{State: "failed", Inputs: map[string]any{"request": map[string]any{"feedback": []any{ref(a)}}}}}
	prep, err := (&Feedback{}).Prepare(t.Context(), env)
	if err != nil {
		t.Fatal(err)
	}
	var in kit.FixInputs
	if err := json.Unmarshal(prep.Inputs, &in); err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, it := range in.Feedback {
		ids = append(ids, it.ID)
	}
	want := []string{fixplan.ItemID("review", a.ID), fixplan.ItemID("inline", b.ID)}
	if strings.Join(ids, ",") != strings.Join(want, ",") || prep.ToolSet != jobapi.ToolSetEditRun || prep.Refs.HeadRef != p.HeadRef {
		t.Errorf("items %v (want %v, not %d), prepared %+v", ids, want, c.ID, prep)
	}
	// Answered items stay out, and with nothing left the round skips.
	env.Inputs["answered"] = []any{fixplan.ItemID("review", a.ID)}
	if err := f.ReplyFeedback(t.Context(), repoA, p.Number, b, "done"); err != nil {
		t.Fatal(err)
	}
	if _, err := (&Feedback{}).Prepare(t.Context(), env); failReason(err) != "skip: "+skipNoItems {
		t.Errorf("err = %v", err)
	}
	// Another branch, a fork or a closed pull request is not the run's.
	for name, edit := range map[string]func(*forge.PullRequest){
		"other branch": func(p *forge.PullRequest) { p.HeadRef = "feature" },
		"fork":         func(p *forge.PullRequest) { p.IsFork = true },
		"closed":       func(p *forge.PullRequest) { p.State = forge.StateClosed },
	} {
		f2, env2, _ := setup(t)
		p2 := openPull(f2, "oakassistant/issue-1")
		f2.UpdatePull(repoA, p2.Number, edit)
		env2.Inputs = map[string]any{"pull": pullIn(p2), "request": map[string]any{}}
		if _, err := (&Feedback{}).Prepare(t.Context(), env2); !strings.HasPrefix(failReason(err), "skip: ") {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	// Replies to items outside the round are dropped.
	res, err := (&Feedback{}).Finalize(t.Context(), env, steps.AgentResult{Result: json.RawMessage(`{"phase":"feedback","replies":[` +
		`{"id":"` + fixplan.ItemID("inline", b.ID) + `","action":"answered","reply":"ok"},` +
		`{"id":"` + fixplan.ItemID("inline", c.ID) + `","action":"answered","reply":"too early"}]}`)})
	if err != nil {
		t.Fatal(err)
	}
	if rs, _ := res.Outputs["replies"].([]any); len(rs) != 1 {
		t.Errorf("replies = %+v", res.Outputs["replies"])
	}
}

// TestPushAndReply: the commit goes on the job's base only, a moved branch is
// outcome moved with nothing answered, each item is answered once across
// rounds and retries, and only published rounds count.
func TestPushAndReply(t *testing.T) {
	setupPush := func(t *testing.T) (*forgetest.Fake, steps.Env, forge.PullRequest, forge.Feedback) {
		f, env, _ := setup(t)
		p := openPull(f, "oakassistant/issue-1")
		fb := f.AddFeedback(repoA, p.Number, forge.Feedback{Kind: forge.FeedbackReview, Author: "maint", State: forge.ReviewChangesRequested, Body: "A"})
		cs := &jobapi.ChangeSet{BaseSHA: base, Files: []jobapi.FileChange{{Path: "a.go", Mode: jobapi.ModeFile, Content: []byte("x\n")}}}
		env.Changes = func(context.Context, any) (*steps.Changes, error) {
			return &steps.Changes{Set: cs, Repository: env.Repository.ID}, nil
		}
		env.Inputs = map[string]any{"pull": pullIn(p), "branch": p.HeadRef, "changes": map[string]any{"kind": "changes", "job_id": "j1"},
			"replies": []any{map[string]any{"id": fixplan.ItemID("review", fb.ID), "action": "answered", "reply": "Kept as is."}}}
		return f, env, p, fb
	}
	t.Run("pushed and answered once", func(t *testing.T) {
		f, env, p, fb := setupPush(t)
		m := &memClaim{}
		res, err := (&PushAndReply{}).Run(t.Context(), env, m.claim())
		if err != nil || res.Outcome != "pushed" || res.Outputs["rounds"] != int64(1) {
			t.Fatalf("res %+v, err %v", res, err)
		}
		cm := f.Commits(repoA)
		if len(cm) != 1 || cm[0].Parent != base || cm[0].Branch != p.HeadRef || cm[0].Message != fixplan.FeedbackCommitMessage(1) {
			t.Errorf("commits = %+v", cm)
		}
		// A retry of the same step and a later round with the same reply
		// answer nothing again.
		if _, err := (&PushAndReply{}).Run(t.Context(), env, m.claim()); err != nil {
			t.Fatal(err)
		}
		env.Earlier = []steps.Earlier{{State: "done", Outcome: "pushed", Outputs: res.Outputs}}
		env.Inputs["changes"] = nil
		res2, err := (&PushAndReply{}).Run(t.Context(), env, (&memClaim{}).claim())
		if err != nil || res2.Outputs["rounds"] != int64(2) {
			t.Fatalf("res %+v, err %v", res2, err)
		}
		n := 0
		for _, r := range f.Replies(repoA) {
			if r.To.ID == fb.ID {
				n++
			}
		}
		if n != 1 || len(f.Commits(repoA)) != 1 {
			t.Errorf("replies to the review = %d, commits %d", n, len(f.Commits(repoA)))
		}
	})
	t.Run("changes made in another repository are not committed", func(t *testing.T) {
		f, env, _, _ := setupPush(t)
		cs := &jobapi.ChangeSet{BaseSHA: base, Files: []jobapi.FileChange{{Path: "a.go", Mode: jobapi.ModeFile, Content: []byte("x\n")}}}
		env.Changes = func(context.Context, any) (*steps.Changes, error) {
			return &steps.Changes{Set: cs, Repository: "r-docs"}, nil
		}
		res, err := (&PushAndReply{}).Run(t.Context(), env, (&memClaim{}).claim())
		if err != nil {
			t.Fatal(err)
		}
		if n := len(f.Commits(repoA)); n != 0 || res.Preview == nil || !slices.ContainsFunc(res.Preview.Notes, func(n string) bool {
			return strings.Contains(n, "another repository")
		}) {
			t.Errorf("commits %d, preview %+v", n, res.Preview)
		}
	})
	t.Run("crash after the reply", func(t *testing.T) {
		f, env, p, fb := setupPush(t)
		m := &memClaim{}
		if _, err := (&PushAndReply{}).Run(t.Context(), env, m.claim()); err != nil {
			t.Fatal(err)
		}
		// The claim as it was right before the answer was recorded.
		var cl pushClaim
		_ = json.Unmarshal(m.raw, &cl)
		cl.Answered, cl.Replying, cl.Text = nil, fixplan.ItemID("review", fb.ID), fixplan.ReplyText("Kept as is.")
		m.raw, _ = json.Marshal(cl)
		if _, err := (&PushAndReply{}).Run(t.Context(), env, m.claim()); err != nil {
			t.Fatal(err)
		}
		if n := len(f.Replies(repoA)); n != 1 {
			t.Errorf("replies after the retry = %d", n)
		}
		_ = p
	})
	t.Run("moved", func(t *testing.T) {
		f, env, p, _ := setupPush(t)
		f.SetBranch(repoA, p.HeadRef, "f00d")
		res, err := (&PushAndReply{}).Run(t.Context(), env, (&memClaim{}).claim())
		if err != nil || res.Outcome != "moved" || res.Outputs["rounds"] != int64(0) || len(f.Replies(repoA)) != 0 {
			t.Fatalf("res %+v, err %v, replies %d", res, err, len(f.Replies(repoA)))
		}
		if b := f.Branches(repoA)[p.HeadRef]; b != "f00d" {
			t.Errorf("the branch was overwritten: %s", b)
		}
	})
	t.Run("someone else pushed between two tries", func(t *testing.T) {
		f, env, p, _ := setupPush(t)
		f.SetBranch(repoA, p.HeadRef, "f00d")
		m := &memClaim{raw: []byte(`{"made":"c0ffee"}`)}
		res, err := (&PushAndReply{}).Run(t.Context(), env, m.claim())
		if err != nil || res.Outcome != "moved" || len(f.Replies(repoA)) != 0 {
			t.Fatalf("res %+v, err %v, replies %d", res, err, len(f.Replies(repoA)))
		}
	})
	t.Run("crash after the commit", func(t *testing.T) {
		f, env, p, _ := setupPush(t)
		f.SetBranch(repoA, p.HeadRef, "c0ffee")
		m := &memClaim{raw: []byte(`{"made":"c0ffee"}`)}
		res, err := (&PushAndReply{}).Run(t.Context(), env, m.claim())
		if err != nil || res.Outcome != "pushed" || res.Outputs["commit"] != "c0ffee" || f.Calls("CommitFiles") != 0 {
			t.Fatalf("res %+v, err %v, commits %d", res, err, f.Calls("CommitFiles"))
		}
	})
	t.Run("refused change set", func(t *testing.T) {
		f, env, _, fb := setupPush(t)
		maxed := maps.Clone(env.Inputs)
		maxed["protected_paths"] = []any{"a.go"}
		env.Inputs = maxed
		res, err := (&PushAndReply{}).Run(t.Context(), env, (&memClaim{}).claim())
		if err != nil || res.Outcome != "nothing" || len(f.Commits(repoA)) != 0 {
			t.Fatalf("res %+v, err %v", res, err)
		}
		rs := f.Replies(repoA)
		if len(rs) != 1 || rs[0].To.ID != fb.ID || !strings.Contains(rs[0].Body, "Kept as is.") {
			t.Errorf("replies = %+v", rs)
		}
	})
	t.Run("not the run's pull request", func(t *testing.T) {
		f, env, p, _ := setupPush(t)
		f.UpdatePull(repoA, p.Number, func(p *forge.PullRequest) { p.State = forge.StateClosed })
		if _, err := (&PushAndReply{}).Run(t.Context(), env, (&memClaim{}).claim()); !strings.HasPrefix(failReason(err), "skip: ") {
			t.Errorf("err = %v", err)
		}
	})
}

// TestHandOver writes nothing below the cap and hands over once at it.
func TestHandOver(t *testing.T) {
	f, env, is := setup(t)
	f.AddComment(repoA, forge.IssueSubject(is.Number), bot, forge.WithMarker(fixplan.Marker, fixplan.PlanComment(demoPlan, "Opened #2.")))
	p := openPull(f, "oakassistant/issue-1")
	env.Inputs = map[string]any{"pull": pullIn(p), "branch": p.HeadRef, "rounds": int64(4), "max_rounds": int64(5)}
	res, err := (&HandOver{}).Run(t.Context(), env, (&memClaim{}).claim())
	if err != nil || res.Outputs["handed"] != false || f.Calls("UpsertComment") != 0 {
		t.Fatalf("below the cap: %+v, %v", res, err)
	}
	env.Inputs["rounds"] = int64(5)
	for range 2 {
		res, err = (&HandOver{}).Run(t.Context(), env, (&memClaim{}).claim())
		if err != nil || res.Outputs["handed"] != true {
			t.Fatalf("at the cap: %+v, %v", res, err)
		}
	}
	var on []string
	for _, c := range f.Comments(repoA, forge.PullSubject(p.Number)) {
		on = append(on, c.Body)
	}
	if len(on) != 1 || !strings.HasSuffix(on[0], fixplan.HandOverComment(5, p.HeadRef)) {
		t.Errorf("pull request comments = %q", on)
	}
	if !strings.HasSuffix(planBody(f, is.Number), "\nOpened #2. Handed over to people after 5 rounds of feedback.\n") {
		t.Errorf("plan comment =\n%s", planBody(f, is.Number))
	}
}
