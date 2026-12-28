package engine

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
	"github.com/robertjndw/oakestra-oakassistant/internal/triggers"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// onGo is the head of a workflow the command go starts on an issue.
const onGo = `name: Flow
triggers:
  - repository: {repositories: [fake:oak/app], events: [{command: go, on: issue}]}
`

func (h *harness) retry(runID string) {
	h.t.Helper()
	if _, err := h.e.Retry(h.t.Context(), runID); err != nil {
		h.t.Fatal(err)
	}
	h.settle()
}

// codeAnswers makes agent.run hand on a change set, or none.
func (h *harness) codeAnswers(changes bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.results["agent.run"] = func(int) string {
		if changes {
			return `{"changes":true,"outputs":{"output":{}}}`
		}
		return `{"outputs":{"output":{}}}`
	}
}

func (h *harness) setBehave(uses string, fn func(context.Context, steps.Env, *steps.Claim) (steps.Result, error)) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if fn == nil {
		delete(h.behave, uses)
		return
	}
	h.behave[uses] = fn
}

const codeThenPull = onGo + `steps:
  - {id: code, uses: agent.run, with: {tools: edit, prompt: Fix it.}}
  - {id: say, uses: forge.comment, with: {body: Done.}}
  - {id: pr, uses: forge.open_pull, with: {changes: '{{ steps.code.changes }}', title: Fix}}
  - {id: tell, uses: forge.add_labels, with: {labels: [done]}}
`

// needsChanges is an open_pull that fails for good, or needs its change set
// to be there.
func needsChanges(fail *bool) func(context.Context, steps.Env, *steps.Claim) (steps.Result, error) {
	return func(ctx context.Context, env steps.Env, _ *steps.Claim) (steps.Result, error) {
		cs, err := env.Changes(ctx, env.Inputs["changes"])
		if err != nil {
			return steps.Result{}, err
		}
		if cs == nil {
			return steps.Result{}, steps.Fail("The changes are gone.", nil)
		}
		if *fail {
			return steps.Result{}, steps.Fail("Not accepted.", nil)
		}
		return steps.Result{}, nil
	}
}

func TestRetryMakesReleasedChangesAgain(t *testing.T) {
	t.Run("retried twice", func(t *testing.T) {
		h := newHarness(t)
		h.codeAnswers(true)
		fail := true
		h.setBehave("forge.open_pull", needsChanges(&fail))
		h.save(yamlDef(t, codeThenPull))
		id := h.goCommand()
		for range 3 {
			h.retry(id)
			if r := h.wantRun(id, StateFailed, StateFailed); r.Reason != "Not accepted." {
				t.Fatalf("reason %q", r.Reason)
			}
		}
		fail = false
		h.retry(id)
		h.wantRun(id, StateDone, StateDone)
		code, pr := h.wantStep(id, "code", StateDone, ""), h.wantStep(id, "pr", StateDone, "")
		if !strings.Contains(string(pr.Inputs), code.JobID) {
			t.Errorf("the pull request step's inputs %s do not name the job %s", pr.Inputs, code.JobID)
		}
		if cs, err := h.m.Changes(t.Context(), code.JobID); err != nil || cs != nil {
			t.Errorf("the change set outlived the step that used it: %v", err)
		}
	})
	t.Run("failed in between", func(t *testing.T) {
		h := newHarness(t)
		h.codeAnswers(true)
		fail := false
		h.setBehave("forge.open_pull", needsChanges(&fail))
		h.setBehave("forge.comment", failAction)
		h.save(yamlDef(t, codeThenPull))
		id := h.goCommand()
		h.wantRun(id, StateFailed, StateFailed)
		h.setBehave("forge.comment", nil)
		h.retry(id)
		h.wantRun(id, StateDone, StateDone)
	})
	t.Run("used already", func(t *testing.T) {
		h := newHarness(t)
		h.codeAnswers(true)
		h.setBehave("forge.add_labels", failAction)
		h.save(yamlDef(t, codeThenPull))
		id := h.goCommand()
		h.wantRun(id, StateFailed, StateFailed)
		h.setBehave("forge.add_labels", nil)
		h.retry(id)
		h.wantRun(id, StateDone, StateDone)
		if n := h.callCount("agent.run"); n != 1 {
			t.Errorf("the agent ran %d times although its pull request was open", n)
		}
	})
	t.Run("made inside a branch", func(t *testing.T) {
		h := newHarness(t)
		h.codeAnswers(true)
		fail := false
		h.setBehave("forge.open_pull", needsChanges(&fail))
		h.setBehave("forge.comment", failAction)
		h.save(yamlDef(t, onGo+`steps:
  - id: route
    branch:
      cases:
        - name: issue
          if: {field: item.kind, is: issue}
          steps:
            - {id: code, uses: agent.run, with: {tools: edit, prompt: Fix it.}}
  - {id: say, uses: forge.comment, with: {body: Done.}}
  - {id: pr, uses: forge.open_pull, with: {changes: '{{ steps.code.changes }}', title: Fix}}
`))
		id := h.goCommand()
		h.wantRun(id, StateFailed, StateFailed)
		h.setBehave("forge.comment", nil)
		h.retry(id)
		h.wantRun(id, StateDone, StateDone)
		h.wantStep(id, "pr", StateDone, "")
	})
	t.Run("skipped in an earlier round", func(t *testing.T) {
		h := newHarness(t)
		h.codeAnswers(true)
		fail := false
		h.setBehave("forge.open_pull", needsChanges(&fail))
		h.save(yamlDef(t, onGo+`steps:
  - {id: code, uses: agent.run, with: {tools: edit, prompt: Fix it.}}
  - id: rounds
    repeat:
      max: 2
      until: {field: steps.ask.outcome, is: 'yes'}
      steps:
        - {id: ask, wait: {timeout: 1d, for: {'yes': [{command: approve}], 'again': [{command: again}]}}}
        - {id: pr, if: {field: steps.ask.outcome, is: 'yes'}, uses: forge.open_pull, with: {changes: '{{ steps.code.changes }}', title: Fix}}
`))
		id := h.goCommand()
		subject := h.only().Subject
		h.handle(h.command(subject, "maint", "/oak again"))
		h.settle()
		h.clock.Advance(25 * time.Hour)
		h.settle()
		h.wantRun(id, StateCancelled, workflow.OutcomeTimeout)
		h.retry(id)
		h.handle(h.command(subject, "maint", "/oak approve"))
		h.settle()
		h.wantRun(id, StateDone, StateDone)
	})
	t.Run("needed in a later round", func(t *testing.T) {
		h := newHarness(t)
		h.codeAnswers(true)
		fail := false
		h.setBehave("forge.open_pull", needsChanges(&fail))
		h.setBehave("forge.comment", failAction)
		h.save(yamlDef(t, onGo+`steps:
  - {id: code, uses: agent.run, with: {tools: edit, prompt: Fix it.}}
  - id: rounds
    repeat:
      max: 2
      steps:
        - {id: pr, if: {field: loop.index, is: 1}, uses: forge.open_pull, with: {changes: '{{ steps.code.changes }}', title: Fix}}
        - {id: say, uses: forge.comment, with: {body: Done.}}
`))
		id := h.goCommand()
		h.wantRun(id, StateFailed, StateFailed)
		h.setBehave("forge.comment", nil)
		h.retry(id)
		h.wantRun(id, StateDone, StateDone)
	})
	t.Run("skipped in the last round", func(t *testing.T) {
		h := newHarness(t)
		h.codeAnswers(true)
		h.setBehave("forge.comment", failAction)
		h.save(yamlDef(t, onGo+`steps:
  - {id: code, uses: agent.run, with: {tools: edit, prompt: Fix it.}}
  - id: rounds
    repeat:
      max: 1
      steps:
        - {id: pr, if: {field: item.kind, is: pull}, uses: forge.open_pull, with: {changes: '{{ steps.code.changes }}', title: Fix}}
        - {id: say, uses: forge.comment, with: {body: Done.}}
`))
		id := h.goCommand()
		h.wantRun(id, StateFailed, StateFailed)
		h.setBehave("forge.comment", nil)
		h.retry(id)
		h.wantRun(id, StateDone, StateDone)
		if n := h.callCount("agent.run"); n != 1 {
			t.Errorf("the agent ran %d times although nothing can use its changes", n)
		}
	})
	t.Run("used by one of two steps", func(t *testing.T) {
		h := newHarness(t)
		h.codeAnswers(true)
		h.setBehave("forge.comment", failAction)
		h.save(yamlDef(t, onGo+`steps:
  - {id: code, uses: agent.run, with: {tools: edit, prompt: Fix it.}}
  - {id: pr, if: {field: item.kind, is: issue}, uses: forge.open_pull, with: {changes: '{{ steps.code.changes }}', title: Fix}}
  - {id: say, uses: forge.comment, with: {body: Done.}}
  - {id: other, if: {field: item.kind, is: pull}, uses: forge.open_pull, with: {changes: '{{ steps.code.changes }}', title: Fix}}
`))
		id := h.goCommand()
		h.wantRun(id, StateFailed, StateFailed)
		h.setBehave("forge.comment", nil)
		h.retry(id)
		h.wantRun(id, StateDone, StateDone)
		if n := h.callCount("agent.run"); n != 1 {
			t.Errorf("the agent ran %d times although its pull request was open", n)
		}
	})
	t.Run("read from the previous round", func(t *testing.T) {
		h := newHarness(t)
		h.codeAnswers(true)
		fail, says := false, 0
		h.setBehave("forge.open_pull", needsChanges(&fail))
		h.setBehave("forge.comment", func(context.Context, steps.Env, *steps.Claim) (steps.Result, error) {
			says++
			if says == 2 {
				return steps.Result{}, steps.Fail("Not now.", nil)
			}
			return steps.Result{}, nil
		})
		h.save(yamlDef(t, onGo+`steps:
  - id: rounds
    repeat:
      max: 2
      steps:
        - {id: say, uses: forge.comment, with: {body: Hi.}}
        - {id: pr, if: {field: loop.index, is: 1}, uses: forge.open_pull, with: {changes: '{{ loop.previous.code.changes }}', title: Fix}}
        - {id: code, uses: agent.run, with: {tools: edit, prompt: Fix it.}}
`))
		id := h.goCommand()
		h.wantRun(id, StateFailed, StateFailed)
		h.retry(id)
		h.wantRun(id, StateDone, StateDone)
		// Round 0 twice, round 1 once: nothing reads what round 1 made.
		if n := h.callCount("agent.run"); n != 3 {
			t.Errorf("the agent ran %d times, want 3", n)
		}
	})
}

// A step whose input is gone on a retry is skipped, not tried for ever.
func TestRetriedStepWithoutItsInputIsSkipped(t *testing.T) {
	h := newHarness(t)
	h.codeAnswers(true)
	h.setBehave("forge.open_pull", failAction)
	h.save(yamlDef(t, codeThenPull))
	id := h.goCommand()
	h.wantRun(id, StateFailed, StateFailed)
	h.codeAnswers(false)
	h.retry(id)
	h.wantRun(id, StateDone, StateDone)
	if pr := h.wantStep(id, "pr", StateSkipped, ""); pr.Error != "It needs steps.code.changes, which has no value." {
		t.Errorf("skipped with %q", pr.Error)
	}
}

func TestPrepareEndsAStepWithoutItsInput(t *testing.T) {
	h := newHarness(t)
	h.save(yamlDef(t, onGo+`steps:
  - {id: first, uses: agent.run, with: {prompt: One., output: {answer: string}}}
  - {id: second, uses: agent.run, with: {prompt: 'Two {{ steps.first.output.answer }}'}}
`))
	is := h.issue("maint", "Something", "")
	h.handle(h.command(forge.IssueSubject(is.Number), "maint", "/oak go"))
	h.tickEngine(1)
	h.finishJobs()
	if err := h.m.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	h.tickEngine(2)
	id := h.only().ID
	second := h.wantStep(id, "second", StateRunning, "")
	if _, err := h.db.ExecContext(t.Context(), `UPDATE run_steps SET outputs = '{}' WHERE run_id = ? AND step_id = 'first'`, id); err != nil {
		t.Fatal(err)
	}
	j, err := h.m.Get(t.Context(), second.JobID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := (owner{h.e}).Prepare(t.Context(), j); err == nil || !strings.Contains(err.Error(), "steps.first.output.answer") {
		t.Fatalf("prepare = %v", err)
	}
	h.wantStep(id, "second", StateSkipped, "")
}

func TestDryRunStandsAside(t *testing.T) {
	for _, mode := range []string{"skip", "replace"} {
		t.Run(mode, func(t *testing.T) {
			h := newHarness(t)
			wf := h.save(yamlDef(t, strings.Replace(onGo, "name: Flow\n", "name: Flow\nif_running: "+mode+"\n", 1)+`cancel_on:
  stop: [{command: stop}]
steps:
  - {id: ask, uses: agent.run, with: {prompt: Look.}}
`))
			is := h.issue("maint", "Something", "")
			s := forge.IssueSubject(is.Number)
			start := func(dry bool) Run {
				t.Helper()
				r, err := h.e.Start(t.Context(), StartRequest{WorkflowID: wf.ID, RepositoryID: h.repo.ID, Subject: s, DryRun: dry, By: "admin"})
				if err != nil {
					t.Fatal(err)
				}
				return r
			}
			dry := start(true)
			h.handle(h.command(s, "maint", "/oak go"))
			h.wantRun(dry.ID, StateRunning, "")
			var command Run
			for _, r := range h.runs() {
				if r.ID != dry.ID {
					command = r
				}
			}
			if command.ID == "" {
				t.Fatal("the command started no run beside the dry run")
			}
			h.handle(h.command(s, "maint", "/oak stop"))
			h.wantRun(command.ID, StateCancelled, "stop")
			h.wantRun(dry.ID, StateRunning, "")

			// Nor does a real run block the retry of a dry run.
			if _, err := h.e.Cancel(t.Context(), dry.ID, ""); err != nil {
				t.Fatal(err)
			}
			byHand := start(false)
			if _, err := h.e.Retry(t.Context(), dry.ID); err != nil {
				t.Errorf("retry of the dry run: %v", err)
			}
			h.settle()
			h.wantRun(byHand.ID, StateDone, StateDone)
			h.wantRun(dry.ID, StateDone, StateDone)
		})
	}
}

func TestAutomaticEventBesideADryRun(t *testing.T) {
	h := newHarness(t)
	wf := h.save(yamlDef(t, `name: Flow
triggers:
  - repository: {repositories: [fake:oak/app], events: [{event: issue.opened}]}
steps:
  - {id: ask, uses: agent.run, with: {prompt: Look.}}
`))
	is := h.issue("maint", "Something", "")
	if _, err := h.e.Start(t.Context(), StartRequest{WorkflowID: wf.ID, RepositoryID: h.repo.ID, Subject: forge.IssueSubject(is.Number), DryRun: true, By: "admin"}); err != nil {
		t.Fatal(err)
	}
	h.handle(issueEvent(forge.EventIssueOpened, is))
	if n := len(h.runs()); n != 2 {
		t.Fatalf("%d runs, want the dry one and the real one", n)
	}
}

func TestNestedRepeatsKeepTheirRoundsApart(t *testing.T) {
	h := newHarness(t)
	tell := h.saveItemLess(`name: Tell
triggers: [{event: manual.started, with: {fields: {title: {type: text, required: true}}}}]
steps:
  - {id: stop, end: {state: done}}
`)
	h.save(yamlDef(t, onGo+`steps:
  - id: outer
    repeat:
      max: 2
      steps:
        - id: inner
          repeat:
            max: 2
            steps:
              - {id: tell, uses: workflow.call, with: {workflow: Tell, inputs: {title: Again}}}
              - {id: say, uses: forge.comment, with: {body: Again.}}
`))
	h.goCommand()
	if n := len(h.runsOf(tell.ID)); n != 4 {
		t.Errorf("%d called runs, want 4", n)
	}
	var paths []string
	for _, env := range h.ran {
		if env.Step.Uses == "forge.comment" {
			paths = append(paths, env.Step.IterationPath)
		}
	}
	if got := strings.Join(paths, " "); got != "0.0 0.1 1.0 1.1" {
		t.Errorf("iteration paths %q", got)
	}
	// Stored runs find their call by this scope, so it must not change.
	if got := callScope("r", "steps[0]", "1"); got != "call:edaeaf7a65febe4dcd03b39ad6e34f3242c9b1d7" {
		t.Errorf("scope %s", got)
	}
}

func TestEarlyCommandInABranchWithMoreArms(t *testing.T) {
	for name, src := range map[string]string{
		"another case": `
        - name: b
          if: {field: item.kind, is: pull}
          steps:
            - {id: other, uses: forge.comment, with: {body: No.}}
`,
		"else": `
      else:
        - {id: other, uses: forge.comment, with: {body: No.}}
        - {id: more, uses: forge.comment, with: {body: Never.}}
`,
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			h.save(yamlDef(t, onGo+`steps:
  - id: route
    branch:
      cases:
        - name: a
          if: {field: item.kind, is: issue}
          steps:
            - {id: plan, uses: agent.run, with: {prompt: Plan.}}
            - id: ok
              wait:
                for: {approved: [{command: approve, early: true}]}
                timeout: 1d`+src))
			is := h.issue("maint", "Something", "")
			h.handle(h.command(forge.IssueSubject(is.Number), "maint", "/oak go"))
			h.tickEngine(1)
			id := h.only().ID
			h.wantStep(id, "plan", StateRunning, "")
			h.handle(h.command(forge.IssueSubject(is.Number), "maint", "/oak approve"))
			h.settle()
			h.wantRun(id, StateDone, StateDone)
			h.wantStep(id, "ok", StateDone, "approved")
		})
	}
}

func TestUntakenArmInsideARepeat(t *testing.T) {
	def := yamlDef(t, onGo+`steps:
  - id: loop
    repeat:
      max: 2
      steps:
        - id: route
          branch:
            cases:
              - name: a
                if: {field: loop.index, is: 0}
                steps:
                  - {id: x, uses: forge.comment, with: {body: A.}}
            else:
              - {id: y, uses: forge.comment, with: {body: B.}}
`)
	const route = "steps[0].repeat.steps[0]"
	st := &state{def: def, list: []stepRow{
		{Path: route, Iteration: "0", Kind: kindBranch, Outcome: "a"}, {Path: route, Iteration: "1", Kind: kindBranch, Outcome: "else"}}}
	for iter, want := range map[string]bool{"0": false, "1": true} {
		x := def.StepByID("x")
		var path string
		eachStep(def, func(s *workflow.Step, p string) {
			if s == x {
				path = p
			}
		})
		if got := untaken(st, path, iter); got != want {
			t.Errorf("x in round %s untaken = %v", iter, got)
		}
	}
}

func TestSkippedContainerHidesTheLastRound(t *testing.T) {
	for name, box := range map[string]string{
		"parallel": `
          parallel:
            lanes:
              - name: one
                steps:
                  - {id: x, uses: forge.open_issue, with: {title: X}}
              - name: two
                steps:
                  - {id: z, uses: forge.add_labels, with: {labels: [z]}}
`,
		"repeat": `
          repeat:
            max: 1
            steps:
              - {id: x, uses: forge.open_issue, with: {title: X}}
`,
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			h.setBehave("forge.open_issue", func(context.Context, steps.Env, *steps.Claim) (steps.Result, error) {
				return steps.Result{Outputs: map[string]any{"url": "https://forge.test/1"}}, nil
			})
			h.save(yamlDef(t, onGo+`steps:
  - id: loop
    repeat:
      max: 2
      steps:
        - id: b
          if: {field: loop.index, is: 0}`+box+`        - id: y
          if: {field: steps.x.state, is: done}
          uses: forge.comment
          with: {body: 'See {{ steps.x.url }}'}
`))
			id := h.goCommand()
			h.wantRun(id, StateDone, StateDone)
			for _, y := range h.stepRows(id, "y") {
				if want := map[string]string{"0": StateDone, "1": StateSkipped}[y.Iteration]; y.State != want {
					t.Errorf("y in round %s is %s, want %s", y.Iteration, y.State, want)
				}
			}
		})
	}
}

func TestTwoPeopleApproveOneComment(t *testing.T) {
	h := newHarness(t)
	h.save(yamlDef(t, onGo+`steps:
  - {id: post, uses: forge.comment, with: {body: Two of you.}}
  - {id: first, wait: {for: {ok: [{event: comment.thumbs_up, of: post}]}, timeout: 1d}}
  - {id: second, wait: {for: {ok: [{event: comment.thumbs_up, of: post}]}, timeout: 1d}}
`))
	id := h.goCommand()
	comment, _ := h.wantStep(id, "post", StateDone, "").Outputs["comment"].(map[string]any)["id"].(int64)
	react := func(login string) {
		h.clock.Advance(time.Minute)
		h.forge.React(repoA, comment, login, forge.ReactionThumbsUp)
		for range 2 {
			h.polled()
			h.settle()
		}
	}
	react("maint")
	if at := h.waitingAt(id); at != "second" {
		t.Fatalf("waits at %q after the first thumbs-up", at)
	}
	react("maint2")
	h.wantRun(id, StateDone, StateDone)
	if by := h.wantStep(id, "second", StateDone, "ok").Event["author"]; by != "maint2" {
		t.Errorf("the second approval is from %v", by)
	}
}

func TestWorkflowUsersAndWarnings(t *testing.T) {
	h := newHarness(t)
	tell := h.saveItemLess(tellFlow)
	caller := h.save(yamlDef(t, strings.Replace(issueCaller, "workflow: Tell", "workflow: tell", 1)))
	users, err := h.e.WorkflowUsers(t.Context(), tell.ID)
	if err != nil || len(users) != 1 || users[0] != (WorkflowRef{ID: caller.ID, Name: "Go"}) {
		t.Fatalf("users = %v, %v", users, err)
	}
	if users, err := h.e.WorkflowUsers(t.Context(), caller.ID); err != nil || len(users) != 0 {
		t.Fatalf("users of the caller = %v, %v", users, err)
	}
	save := func(src string) []string {
		t.Helper()
		s, err := h.e.Save(t.Context(), SaveRequest{ID: tell.ID, Definition: yamlDef(t, src), By: "admin"})
		if err != nil {
			t.Fatal(err)
		}
		return s.Warnings
	}
	if w := save(tellFlow); len(w) != 0 {
		t.Errorf("an unchanged save warns: %q", w)
	}
	noForm := strings.Replace(strings.Replace(scheduleFlow, "name: Nightly", "name: Tell", 1), "id: nightly", "id: tell", 1)
	if w := strings.Join(save(noForm), "\n"); !strings.Contains(w, "no longer has") || !strings.Contains(w, `"Go"`) {
		t.Errorf("warnings without the form: %q", w)
	}
	save(tellFlow)
	if w := strings.Join(save(strings.Replace(tellFlow, "name: Tell", "name: Tell the team", 1)), "\n"); !strings.Contains(w, `old name "Tell"`) || !strings.Contains(w, `"Go"`) {
		t.Errorf("warnings of the rename: %q", w)
	}
}

func TestEndReason(t *testing.T) {
	h := newHarness(t)
	h.save(yamlDef(t, onGo+`steps:
  - id: loop
    repeat:
      max: 2
      steps:
        - {id: stop, if: {field: loop.index, is: 1}, end: {state: failed, reason: 'Gave up in round {{ loop.index }}.'}}
`))
	if r := h.wantRun(h.goCommand(), StateFailed, StateFailed); r.Reason != "Gave up in round 1." {
		t.Errorf("reason %q", r.Reason)
	}

	h = newHarness(t)
	h.save(yamlDef(t, onGo+`steps:
  - {id: ask, uses: agent.run, if: {field: item.kind, is: pull}, with: {prompt: Look., output: {answer: string}}}
  - {id: stop, end: {state: failed, reason: 'Because {{ steps.ask.output.answer }}.'}}
`))
	if r := h.wantRun(h.goCommand(), StateFailed, StateFailed); r.Reason != "The run ended at the step stop, whose reason could not be filled in." {
		t.Errorf("reason %q", r.Reason)
	}
}

// A workflow deleted just before the transaction that inserts the run starts
// nothing.
func TestStartRacesADelete(t *testing.T) {
	const flow = onGo + `steps:
  - {id: say, uses: forge.comment, with: {body: Hi.}}
`
	deleteAt := func(h *harness, point, id string) {
		h.e.hook = func(p string) {
			if p == point {
				h.e.hook = nil
				if err := h.e.Delete(h.t.Context(), id, "admin"); err != nil {
					h.t.Error(err)
				}
			}
		}
	}
	t.Run("command", func(t *testing.T) {
		h := newHarness(t)
		wf := h.save(yamlDef(t, flow))
		is := h.issue("maint", "Something", "")
		deleteAt(h, "db:start-run", wf.ID)
		h.handle(h.command(forge.IssueSubject(is.Number), "maint", "/oak go"))
		if n := len(h.runs()); n != 0 {
			t.Errorf("%d runs of a deleted workflow", n)
		}
	})
	for _, dry := range []bool{false, true} {
		t.Run(map[bool]string{false: "by hand", true: "dry"}[dry], func(t *testing.T) {
			h := newHarness(t)
			wf := h.save(yamlDef(t, flow))
			is := h.issue("maint", "Something", "")
			deleteAt(h, "db:start-run", wf.ID)
			_, err := h.e.Start(t.Context(), StartRequest{WorkflowID: wf.ID, RepositoryID: h.repo.ID, Subject: forge.IssueSubject(is.Number), DryRun: dry, By: "admin"})
			if !isStateError(err) || len(h.runs()) != 0 {
				t.Errorf("start = %v, %d runs", err, len(h.runs()))
			}
		})
	}
	t.Run("backfill", func(t *testing.T) {
		h := newHarness(t)
		wf := h.save(yamlDef(t, flow))
		is := h.issue("alice", "Something", "")
		deleteAt(h, "db:backfill-run", wf.ID)
		_, err := h.e.Backfill(t.Context(), BackfillRequest{WorkflowID: wf.ID, RepositoryID: h.repo.ID, Numbers: []int{is.Number}, By: "admin"})
		if !isStateError(err) || len(h.runs()) != 0 {
			t.Errorf("backfill = %v, %d runs", err, len(h.runs()))
		}
	})
	t.Run("workflow.start", func(t *testing.T) {
		h := newHarness(t)
		target := h.save(yamlDef(t, `name: Next
triggers:
  - repository: {repositories: [fake:oak/app], events: [{event: workflow.started}]}
steps:
  - {id: say, uses: forge.comment, with: {body: Hi.}}
`))
		h.save(yamlDef(t, onGo+`steps:
  - {id: next, uses: workflow.start, with: {workflow: Next}}
`))
		deleteAt(h, "db:start-workflow", target.ID)
		id := h.goCommand()
		h.wantStep(id, "next", StateSkipped, "")
		if n := len(h.runsOf(target.ID)); n != 0 {
			t.Errorf("%d runs of the deleted target", n)
		}
	})
}

func TestSkippedStartsLeaveANote(t *testing.T) {
	lastError := func(h *harness, wf Workflow) string {
		var s string
		if err := h.db.QueryRowContext(h.t.Context(), `SELECT last_error FROM workflow_triggers WHERE workflow_id = ?`, wf.ID).Scan(&s); err != nil {
			h.t.Fatal(err)
		}
		return s
	}
	t.Run("if_running", func(t *testing.T) {
		h := newHarness(t)
		wf := h.saveItemLess(strings.Replace(scheduleFlow, "name: Nightly\n", "name: Nightly\nif_running: skip\n", 1))
		for range 2 {
			h.clock.Advance(24 * time.Hour)
			if err := h.scheduler().Tick(t.Context()); err != nil {
				t.Fatal(err)
			}
		}
		if got := lastError(h, wf); !strings.HasPrefix(got, "Skipped: another run of the workflow was still in progress") {
			t.Errorf("note %q", got)
		}
		h.settle()
		h.clock.Advance(24 * time.Hour)
		if err := h.scheduler().Tick(t.Context()); err != nil {
			t.Fatal(err)
		}
		if got := lastError(h, wf); got != "" {
			t.Errorf("the note stayed after a start: %q", got)
		}
	})
	const never = "if: {field: event.name, is: other}\n"
	t.Run("schedule condition", func(t *testing.T) {
		h := newHarness(t)
		wf := h.saveItemLess(strings.Replace(scheduleFlow, "name: Nightly\n", "name: Nightly\n"+never, 1))
		h.clock.Advance(24 * time.Hour)
		if err := h.scheduler().Tick(t.Context()); err != nil {
			t.Fatal(err)
		}
		if got := lastError(h, wf); !strings.Contains(got, "condition did not hold") {
			t.Errorf("note %q", got)
		}
	})
	t.Run("webhook condition", func(t *testing.T) {
		h := newHarness(t)
		wf := h.saveItemLess(strings.Replace(hookFlow, "name: Alerts\n", "name: Alerts\n"+never, 1))
		if res, err := h.hookStart(wf, "d1"); err != nil || res.Status != triggers.StatusSkipped {
			t.Fatalf("start = %+v, %v", res, err)
		}
		if got := lastError(h, wf); got != "" {
			t.Errorf("a filtered call left the note %q", got)
		}
	})
}

func TestResolveInputsChecksValues(t *testing.T) {
	h := newHarness(t)
	low, high := 1.0, 100.0
	typ := workflow.StepType{ID: "x", Inputs: []workflow.Input{
		{Name: "kind", Type: workflow.TypeString, Enum: []string{"issues", "pulls"}, Default: "issues"},
		{Name: "must", Type: workflow.TypeString, Enum: []string{"a", "b"}, Required: true},
		{Name: "limit", Type: workflow.TypeInteger, Min: &low, Max: &high, Default: int64(20)},
		{Name: "text", Type: workflow.TypeString},
	}}
	data := map[string]any{"event": map[string]any{"bad": "banana", "ok": "pulls", "a": "a", "empty": "", "null": nil, "big": int64(5000),
		"n": int64(5), "body": map[string]any{"msg": "x"}, "list": []any{"x"}}}
	for _, tc := range []struct {
		name string
		with map[string]any
		want string // in the reason, "" when it resolves
		key  string
		val  any
	}{
		{name: "fits", with: map[string]any{"kind": "{{ event.ok }}"}, key: "kind", val: "pulls"},
		{name: "outside the list", with: map[string]any{"kind": "{{ event.bad }}"}, want: "takes one of issues, pulls"},
		{name: "outside the bounds", with: map[string]any{"limit": "{{ event.big }}"}, want: "between 1 and 100"},
		{name: "empty takes the default", with: map[string]any{"kind": "{{ event.empty }}"}, key: "kind", val: "issues"},
		{name: "null takes the default", with: map[string]any{"limit": "{{ event.null }}"}, key: "limit", val: int64(20)},
		{name: "empty number", with: map[string]any{"limit": "{{ event.empty }}"}, key: "limit", val: int64(20)},
		{name: "empty and required", with: map[string]any{"must": "{{ event.empty }}"}, want: "takes one of a, b"},
		{name: "empty text stays", with: map[string]any{"text": "{{ event.empty }}"}, key: "text", val: ""},
		{name: "object in text", with: map[string]any{"text": "got {{ event.body }}"}, want: "event.body inside text"},
		{name: "object as text", with: map[string]any{"text": "{{ event.body }}"}, want: "event.body inside text"},
		{name: "list in text", with: map[string]any{"text": "got {{ event.list }}"}, want: "event.list inside text"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, ok := tc.with["must"]; !ok {
				tc.with["must"] = "{{ event.a }}"
			}
			got, bad := h.e.resolveInputs(&state{}, &workflow.Step{ID: "s", With: tc.with}, typ, data)
			switch {
			case tc.want == "" && bad != nil:
				t.Fatal(bad)
			case tc.want == "":
				if got[tc.key] != tc.val {
					t.Errorf("%s = %v, want %v", tc.key, got[tc.key], tc.val)
				}
			case bad == nil || bad.skip || !strings.Contains(bad.reason, tc.want) || strings.Contains(bad.reason, "banana"):
				t.Errorf("reason %+v, want %q", bad, tc.want)
			}
		})
	}
}

func TestDryRunWording(t *testing.T) {
	h := newHarness(t)
	wf := h.save(yamlDef(t, onGo+`steps:
  - {id: issue, uses: forge.open_issue, with: {title: X}}
  - {id: say, uses: forge.comment, with: {body: 'See {{ steps.issue.url }}'}}
  - id: ask
    wait:
      for:
        approved: [{event: dashboard.answered}, {command: approve}]
        liked: [{event: comment.thumbs_up, of: say, from: [maint]}]
      timeout: 50h
`))
	is := h.issue("maint", "Something", "")
	r, err := h.e.Start(t.Context(), StartRequest{WorkflowID: wf.ID, RepositoryID: h.repo.ID, Subject: forge.IssueSubject(is.Number), DryRun: true, By: "admin"})
	if err != nil {
		t.Fatal(err)
	}
	h.settle()
	want := "This dry run ends at the wait ask. A real run would wait up to 2 days 2 hours for: approved (an answer on the run's page or the /oak approve command); " +
		"liked (a thumbs-up on the comment of the step say by maint)."
	if r = h.wantRun(r.ID, StateDone, "dry_run"); r.Reason != want {
		t.Errorf("reason %q\nwant   %q", r.Reason, want)
	}
	if got := h.wantStep(r.ID, "say", StateSkipped, "").Error; got != "A dry run only previews the step issue, so steps.issue.url has no value and this step was skipped." {
		t.Errorf("skipped with %q", got)
	}
}

// Agent steps run in a dry run too, so a value one left out is not blamed on
// the dry run.
func TestDryRunMissingValueOfARealStep(t *testing.T) {
	h := newHarness(t)
	h.codeAnswers(false)
	wf := h.save(yamlDef(t, codeThenPull))
	is := h.issue("maint", "Something", "")
	r, err := h.e.Start(t.Context(), StartRequest{WorkflowID: wf.ID, RepositoryID: h.repo.ID, Subject: forge.IssueSubject(is.Number), DryRun: true, By: "admin"})
	if err != nil {
		t.Fatal(err)
	}
	h.settle()
	if got := h.wantStep(r.ID, "pr", StateSkipped, "").Error; got != "It needs steps.code.changes, which has no value." {
		t.Errorf("skipped with %q", got)
	}
}

func TestDurationText(t *testing.T) {
	for d, want := range map[time.Duration]string{
		14 * 24 * time.Hour: "14 days", 24 * time.Hour: "1 day", 90 * time.Minute: "1 hour 30 minutes", 48*time.Hour + time.Minute: "2 days 1 minute",
		time.Second: "less than a minute",
	} {
		if got := durationText(d); got != want {
			t.Errorf("%v = %q, want %q", d, got, want)
		}
	}
}

func TestRunIDAndURLInEveryStep(t *testing.T) {
	h := newHarness(t)
	h.save(yamlDef(t, onGo+`steps:
  - {id: say, uses: forge.comment, with: {body: Hi.}}
`))
	id := h.goCommand()
	data := func() map[string]any {
		t.Helper()
		st, err := h.e.loadState(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		run, _ := newWalker(h.e, st).data(nil)["run"].(map[string]any)
		return run
	}
	if run := data(); run["id"] != id || len(run) != 1 {
		t.Errorf("run without a dashboard address = %v", run)
	}
	h.e.o.RunURL = func(id string) string { return "https://dash.test/runs/" + id }
	if run := data(); run["url"] != "https://dash.test/runs/"+id || len(run) != 2 {
		t.Errorf("run = %v", run)
	}
}

func TestPullDataHasAssignees(t *testing.T) {
	got := pullData(forge.PullRequest{Number: 3, Assignees: []string{"alice"}}, "demo:o/a", self{})["assignees"]
	if want := []any{"alice"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("assignees = %v, want %v", got, want)
	}
}
