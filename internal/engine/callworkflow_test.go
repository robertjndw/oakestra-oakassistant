package engine

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
	"github.com/robertjndw/oakestra-oakassistant/internal/triggers"
)

const tellFlow = `name: Tell
triggers:
  - event: manual.started
    with:
      fields:
        title: {type: text, required: true}
        level: {type: choice, enum: [low, high], default: low}
        count: {type: integer}
steps:
  - {id: say, uses: agent.run, with: {workspace: none, prompt: 'Tell the team: {{ event.inputs.title }}'}}
`

const alertsCaller = `name: Alerts
triggers: [{id: alerts, event: webhook.received}]
steps:
  - {id: tell, uses: workflow.call, with: {workflow: Tell, inputs: {title: '{{ event.body.msg }}'}}}
`

const issueCaller = `name: Go
triggers:
  - repository: {repositories: [fake:oak/app], events: [{command: go, on: issue}]}
steps:
  - {id: tell, uses: workflow.call, with: {workflow: Tell, inputs: {title: 'Issue {{ item.title }}', level: high, count: 2}}}
`

// runsOf lists the runs of the workflow with id.
func (h *harness) runsOf(id string) []Run {
	var out []Run
	for _, r := range h.runs() {
		if r.WorkflowID == id {
			out = append(out, r)
		}
	}
	return out
}

func (h *harness) callerStep(runID string) RunStep {
	h.t.Helper()
	for _, s := range h.steps(runID) {
		if s.Uses == callWorkflowStep {
			return s
		}
	}
	h.t.Fatalf("run %s has no workflow.call row", runID)
	return RunStep{}
}

// A webhook run hands a value of its body to the form of another
// workflow, whose run reads it as event.inputs, is automatic like its
// caller and has no by: nobody vouched for the value.
func TestCallFromARunWithoutItem(t *testing.T) {
	h := newHarness(t)
	tell := h.saveItemLess(tellFlow)
	alerts := h.saveItemLess(alertsCaller)
	res, err := h.hookStart(alerts, "d1")
	if err != nil || res.Status != triggers.StatusStarted {
		t.Fatalf("start = %+v, %v", res, err)
	}
	h.settle()
	h.wantRun(res.RunID, StateDone, StateDone)
	child := h.runsOf(tell.ID)
	if len(child) != 1 {
		t.Fatalf("%d runs of Tell, want 1", len(child))
	}
	c := child[0]
	ev, _ := c.Data["event"].(map[string]any)
	in, _ := ev["inputs"].(map[string]any)
	if c.ParentRunID != res.RunID || !c.Automatic || !c.ItemLess || in["title"] != "disk full" || in["level"] != "low" {
		t.Errorf("child = parent %q automatic %v item-less %v event %v", c.ParentRunID, c.Automatic, c.ItemLess, ev)
	}
	if _, ok := ev["by"]; ok {
		t.Errorf("event has by: %v", ev)
	}
	if sb := StartedByOf(c); sb.Kind != StartedByWorkflow || sb.Name != callWorkflowStep {
		t.Errorf("started by = %+v", sb)
	}
	st := h.callerStep(res.RunID)
	if st.State != StateDone || st.Outputs["run_id"] != c.ID || st.Outputs["started"] != true {
		t.Errorf("call step = %s %v %q", st.State, st.Outputs, st.Error)
	}
	h.wantRun(c.ID, StateDone, StateDone)
}

// A command's run on an issue calls the same workflow; it was started by a
// person, so the started run is manual too.
func TestCallFromARunWithItem(t *testing.T) {
	h := newHarness(t)
	tell := h.saveItemLess(tellFlow)
	h.saveAs(yamlDef(t, issueCaller))
	is := h.issue("alice", "Broken build", "")
	h.handle(h.command(forge.IssueSubject(is.Number), "maint", "/oak go"))
	h.settle()
	child := h.runsOf(tell.ID)
	if len(child) != 1 {
		t.Fatalf("%d runs of Tell", len(child))
	}
	in, _ := child[0].Data["event"].(map[string]any)["inputs"].(map[string]any)
	if child[0].Automatic || in["title"] != "Issue Broken build" || in["level"] != "high" || in["count"] != int64(2) {
		t.Errorf("child automatic %v, inputs %v", child[0].Automatic, in)
	}
}

func TestCallSaveChecks(t *testing.T) {
	h := newHarness(t)
	h.saveItemLess(tellFlow)
	h.saveItemLess(hookFlow)
	for _, tc := range []struct {
		name, with string
		path, text string
	}{
		{"no such workflow", `{workflow: Nobody, inputs: {title: x}}`, "steps[0].with.workflow", "No workflow is named"},
		{"target without a form", `{workflow: Alerts, inputs: {}}`, "steps[0].with.workflow", "has no form"},
		{"unknown field", `{workflow: Tell, inputs: {title: x, titel: y}}`, "steps[0].with.inputs.titel", "Did you mean title?"},
		{"missing required field", `{workflow: Tell, inputs: {level: high}}`, "steps[0].with.inputs", "needs title"},
		{"literal of the wrong type", `{workflow: Tell, inputs: {title: x, count: many}}`, "steps[0].with.inputs.count", "must be a number"},
		{"literal outside the choice", `{workflow: Tell, inputs: {title: x, level: medium}}`, "steps[0].with.inputs.level", "must be one of low, high"},
		{"data into a choice", `{workflow: Tell, inputs: {title: x, level: '{{ event.body.level }}'}}`, "steps[0].with.inputs.level", "data from outside"},
		{"data inside text into a choice", `{workflow: Tell, inputs: {title: x, level: 'l{{ event.body.level }}'}}`, "steps[0].with.inputs.level", "data from outside"},
		{"templated text into a number", `{workflow: Tell, inputs: {title: x, count: 'n{{ event.body.n }}'}}`, "steps[0].with.inputs.count", "only text"},
		{"a field name that is none", `{workflow: Tell, inputs: {title: x, Bad-Key: y}}`, "steps[0].with.inputs.Bad-Key", "not a field name"},
	} {
		src := "name: Caller\ntriggers: [{id: hook, event: webhook.received}]\nsteps:\n  - {id: c, uses: workflow.call, with: " + tc.with + "}\n"
		_, err := h.e.Save(t.Context(), SaveRequest{Definition: yamlDef(t, src), By: "admin"})
		if !slices.Contains(problemPaths(err), tc.path) || !hasProblem(err, tc.text) {
			t.Errorf("%s: %v, want a problem at %s saying %q", tc.name, err, tc.path, tc.text)
		}
	}
	// A step whose workflow is not chosen yet has that one problem.
	for _, with := range []string{"{}", "{workflow: ''}"} {
		src := "name: Caller\ntriggers: [{id: hook, event: webhook.received}]\nsteps:\n  - {id: c, uses: workflow.call, with: " + with + "}\n"
		_, err := h.e.Save(t.Context(), SaveRequest{Definition: yamlDef(t, src), By: "admin"})
		if got := problemPaths(err); !slices.Equal(got, []string{"steps[0].with.workflow"}) {
			t.Errorf("with %s: %v", with, err)
		}
	}
	// Data into a text field and a number field is fine, as for an input.
	ok := "name: Caller\ntriggers: [{id: hook, event: webhook.received}]\nsteps:\n  - {id: c, uses: workflow.call, with: {workflow: Tell, inputs: {title: '{{ event.body.msg }}'}}}\n"
	if _, err := h.e.Save(t.Context(), SaveRequest{Definition: yamlDef(t, ok), By: "admin"}); err != nil {
		t.Errorf("data into text: %v", err)
	}
	self := "name: Self\ntriggers: [{event: manual.started}]\nsteps:\n  - {uses: workflow.call, with: {workflow: self}}\n"
	if _, err := h.e.Save(t.Context(), SaveRequest{Definition: yamlDef(t, self), By: "admin"}); !hasProblem(err, "cannot start itself") {
		t.Errorf("self: %v", err)
	}
}

// A target changed after the caller was saved fails the step with a
// sentence; one switched off or deleted skips it.
func TestCallTargetChangedSinceSave(t *testing.T) {
	h := newHarness(t)
	tell := h.saveItemLess(tellFlow)
	alerts := h.saveItemLess(alertsCaller)
	changed := strings.Replace(tellFlow, "count: {type: integer}", "count: {type: integer, required: true}", 1)
	if _, err := h.e.Save(t.Context(), SaveRequest{ID: tell.ID, Definition: yamlDef(t, changed), By: "admin", BaseVersion: tell.Version}); err != nil {
		t.Fatal(err)
	}
	res, err := h.hookStart(alerts, "d1")
	if err != nil {
		t.Fatal(err)
	}
	h.settle()
	h.wantRun(res.RunID, StateFailed, "failed")
	if st := h.callerStep(res.RunID); st.State != StateFailed || !strings.Contains(st.Error, "do not fit the form") {
		t.Errorf("call step = %s %q", st.State, st.Error)
	}
	if n := len(h.runsOf(tell.ID)); n != 0 {
		t.Errorf("%d runs of Tell", n)
	}

	if err := h.e.SetEnabled(t.Context(), tell.ID, false); err != nil {
		t.Fatal(err)
	}
	res, err = h.hookStart(alerts, "d2")
	if err != nil {
		t.Fatal(err)
	}
	h.settle()
	if st := h.callerStep(res.RunID); st.State != StateSkipped || !strings.Contains(st.Error, "switched off") {
		t.Errorf("disabled target: call step = %s %q", st.State, st.Error)
	}
}

// A run another workflow started cannot start one itself, so A calling B
// calling A ends after B.
func TestCallCannotChain(t *testing.T) {
	h := newHarness(t)
	b := h.saveItemLess("name: B\ntriggers: [{event: manual.started}]\nsteps:\n  - {id: x, uses: agent.run, with: {workspace: none, prompt: Go.}}\n")
	a := h.saveItemLess("name: A\ntriggers: [{event: manual.started}]\nsteps:\n  - {id: call, uses: workflow.call, with: {workflow: B}}\n")
	s, err := h.e.Save(t.Context(), SaveRequest{ID: b.ID, BaseVersion: b.Version, By: "admin", Definition: yamlDef(t,
		"name: B\ntriggers: [{event: manual.started}]\nsteps:\n  - {id: call, uses: workflow.call, with: {workflow: A}}\n")})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(s.Warnings, func(w string) bool { return strings.Contains(w, "starts other workflows itself") }) {
		t.Errorf("warnings = %v", s.Warnings)
	}
	run, err := h.e.StartItemLess(t.Context(), ManualTriggerStart{WorkflowID: a.ID, By: "admin"})
	if err != nil {
		t.Fatal(err)
	}
	h.settle()
	if n := len(h.runs()); n != 2 {
		t.Fatalf("%d runs, want 2", n)
	}
	child := h.runsOf(b.ID)
	if len(child) != 1 || child[0].ParentRunID != run.ID || child[0].Automatic {
		t.Fatalf("B runs = %+v", child)
	}
	if st := h.callerStep(child[0].ID); st.State != StateSkipped || !strings.Contains(st.Error, "cannot start one itself") {
		t.Errorf("B's call = %s %q", st.State, st.Error)
	}
}

// A crash anywhere around the start, and a retry of the calling run, never
// give a second run.
func TestCallStartsOnce(t *testing.T) {
	for _, point := range []string{"db:trigger-start", "trigger-start:insert", "step:workflow.call:ran", "db:complete-step"} {
		t.Run(point, func(t *testing.T) {
			h := newHarness(t)
			tell := h.saveItemLess(tellFlow)
			alerts := h.saveItemLess(alertsCaller)
			res, err := h.hookStart(alerts, "d1")
			if err != nil {
				t.Fatal(err)
			}
			h.crashAt(point)
			h.settle()
			if n := len(h.runsOf(tell.ID)); n != 1 {
				t.Fatalf("%d runs of Tell, want 1", n)
			}
			st := h.callerStep(res.RunID)
			if st.State != StateDone || st.Outputs["run_id"] != h.runsOf(tell.ID)[0].ID {
				t.Errorf("call step = %s %v %q", st.State, st.Outputs, st.Error)
			}
		})
	}
	t.Run("retry", func(t *testing.T) {
		h := newHarness(t)
		tell := h.saveItemLess(tellFlow)
		h.saveItemLess(`name: Alerts
triggers: [{id: alerts, event: webhook.received}]
steps:
  - {id: tell, uses: workflow.call, with: {workflow: Tell, inputs: {title: '{{ event.body.msg }}'}}}
  - {id: after, uses: forge.open_issue, with: {repository: 'fake:oak/app', title: Done}}
`)
		h.behave["forge.open_issue"] = failAction
		alerts := h.runsWorkflow("Alerts")
		res, err := h.hookStart(alerts, "d1")
		if err != nil {
			t.Fatal(err)
		}
		h.settle()
		h.wantRun(res.RunID, StateFailed, "failed")
		delete(h.behave, "forge.open_issue")
		if _, err := h.e.Retry(t.Context(), res.RunID); err != nil {
			t.Fatal(err)
		}
		h.settle()
		if n := len(h.runsOf(tell.ID)); n != 1 {
			t.Errorf("%d runs of Tell after a retry, want 1", n)
		}
	})
}

// runsWorkflow is the workflow named name.
func (h *harness) runsWorkflow(name string) Workflow {
	h.t.Helper()
	w, err := h.e.workflowByName(h.t.Context(), name)
	if err != nil || w == nil {
		h.t.Fatalf("workflow %s: %v", name, err)
	}
	return *w
}

// Calls from automatic runs count against the target's
// max_auto_runs_per_workflow; a run a person started calls uncapped.
func TestCallIsCappedLikeItsCaller(t *testing.T) {
	h := newHarness(t)
	if err := store.PutSetting(t.Context(), h.db, store.SettingMaxAutoRunsPerWorkflow, 1); err != nil {
		t.Fatal(err)
	}
	tell := h.saveItemLess(tellFlow)
	alerts := h.saveItemLess(alertsCaller)
	first, err := h.hookStart(alerts, "d1")
	if err != nil {
		t.Fatal(err)
	}
	// Tell's run stays running: its job is not finished.
	h.tickEngine(4)
	second, err := h.hookStart(alerts, "d2")
	if err != nil {
		t.Fatal(err)
	}
	h.tickEngine(4)
	if n := len(h.runsOf(tell.ID)); n != 1 {
		t.Fatalf("%d runs of Tell, want 1", n)
	}
	if st := h.callerStep(second.RunID); st.State != StateRunning || !strings.Contains(st.Error, "max_auto_runs_per_workflow") {
		t.Errorf("capped call = %s %q", st.State, st.Error)
	}
	_ = first
	form := h.saveItemLess("name: ByHand\ntriggers: [{event: manual.started}]\nsteps:\n  - {id: call, uses: workflow.call, with: {workflow: Tell, inputs: {title: hi}}}\n")
	if _, err := h.e.StartItemLess(t.Context(), ManualTriggerStart{WorkflowID: form.ID, By: "admin"}); err != nil {
		t.Fatal(err)
	}
	h.tickEngine(4)
	if n := len(h.runsOf(tell.ID)); n != 2 {
		t.Errorf("%d runs of Tell after a manual call, want 2", n)
	}
}

func TestCallDryRunStartsNothing(t *testing.T) {
	h := newHarness(t)
	tell := h.saveItemLess(tellFlow)
	alerts := h.saveItemLess(alertsCaller)
	run, err := h.e.StartItemLess(t.Context(), ManualTriggerStart{WorkflowID: alerts.ID, Body: map[string]any{"msg": "x"}, DryRun: true, By: "admin"})
	if err != nil {
		t.Fatal(err)
	}
	h.settle()
	if n := len(h.runsOf(tell.ID)); n != 0 {
		t.Errorf("%d runs of Tell", n)
	}
	if st := h.callerStep(run.ID); st.State != StateDone || !strings.Contains(st.Note, "Dry run") {
		t.Errorf("dry call = %s %q %q", st.State, st.Note, st.Error)
	}
}

// A caller that reads a private repository may not hand values to a
// workflow that writes to a public one, neither when saved nor, with
// today's visibility, when the step runs.
func TestCallVisibility(t *testing.T) {
	h := newHarness(t)
	public := forge.Repo{Owner: "oak", Name: "public"}
	h.forge.AddRepo(public)
	if _, err := h.repos.CreateRepository(t.Context(), forge.Repository{ConnectionID: h.repo.ConnectionID, Repo: public, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	h.saveItemLess(`name: Tell
triggers: [{event: manual.started, with: {fields: {title: {type: text, required: true}}}}]
steps:
  - {id: open, uses: forge.open_issue, with: {repository: 'fake:oak/public', title: '{{ event.inputs.title }}'}}
`)
	caller := "name: Go\ntriggers:\n  - repository: {repositories: [fake:oak/app], events: [{command: go, on: issue}]}\nsteps:\n" +
		"  - {id: tell, uses: workflow.call, with: {workflow: Tell, inputs: {title: '{{ item.title }}'}}}\n"
	h.forge.SetPrivate(repoA, true)
	_, err := h.e.Save(t.Context(), SaveRequest{Definition: yamlDef(t, caller), By: "admin"})
	if !hasProblem(err, "hands values to the workflow \"Tell\"") || !slices.Contains(problemPaths(err), "steps[0].with.workflow") {
		t.Fatalf("private to public: %v", err)
	}
	if _, err := h.e.Save(t.Context(), SaveRequest{Definition: yamlDef(t, "allow_private_to_public: true\n"+caller), By: "admin"}); err != nil {
		t.Fatalf("allowed: %v", err)
	}
	// Saved while public, run once private.
	h.forge.SetPrivate(repoA, false)
	other := h.saveAs(yamlDef(t, strings.Replace(caller, "name: Go", "name: Go2", 1)))
	h.forge.SetPrivate(repoA, true)
	is := h.issue("alice", "Secret", "")
	if _, err := h.e.Start(t.Context(), StartRequest{WorkflowID: other.ID, RepositoryID: h.repo.ID, Subject: forge.IssueSubject(is.Number), By: "admin"}); err != nil {
		t.Fatal(err)
	}
	h.settle()
	var run Run
	for _, r := range h.runsOf(other.ID) {
		run = r
	}
	if run.State != StateFailed || !strings.Contains(fmt.Sprint(run.Reason, h.describe(run.ID)), "private content out") {
		t.Errorf("run = %s %q: %s", run.State, run.Reason, h.describe(run.ID))
	}
}
