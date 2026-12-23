package api

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/auth"
	"github.com/robertjndw/oakestra-oakassistant/internal/config"
	"github.com/robertjndw/oakestra-oakassistant/internal/engine"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/poller"
)

// An open wait shows the values of the settings, not their templates.
func TestOpenWaitUsesSettings(t *testing.T) {
	e := newFlowEnv(t)
	wf := e.createWorkflow(`name: Ask
settings:
  days: {value: 3, type: integer, label: Days}
  approvers: {value: [alice, bob], type: logins, label: Approvers}
triggers: [{repository: {repositories: [fake:oak/app], events: [{event: issue.opened}]}}]
steps:
  - id: approve
    wait:
      timeout: '{{ settings.days }}d'
      for: {approved: [{command: approve, from: ['{{ settings.approvers }}']}]}
`)
	is := e.fake.AddIssue(e.repo.Repo, "carol", "Crash on start", "It crashes.")
	run := e.startAndTick(wf.ID, map[string]any{"repository_id": e.repo.ID, "kind": "issue", "number": is.Number})
	if len(run.Steps) != 1 || run.Steps[0].WaitsFor == nil {
		t.Fatalf("run = %+v", run)
	}
	w := run.Steps[0].WaitsFor
	if w.Timeout != "3d" || !slices.Equal(w.Cases["approved"][0].From, []string{"alice", "bob"}) {
		t.Errorf("waits_for = %+v", w)
	}
	// The definition itself stays as written.
	code, raw := e.do(http.MethodGet, Prefix+"/workflows/"+wf.ID, "", "")
	if code != http.StatusOK || !strings.Contains(string(raw), "{{ settings.days }}d") {
		t.Errorf("workflow = %d %s", code, raw)
	}
}

// startAndTick starts a real run, lets the engine advance it once and
// reads it back.
func (e *flowEnv) startAndTick(wfID string, body map[string]any) runDetailJSON {
	e.t.Helper()
	var run runDetailJSON
	e.call(http.MethodPost, Prefix+"/workflows/"+wfID+"/runs", mustJSON(body), http.StatusCreated, &run)
	if err := e.eng.Tick(e.t.Context()); err != nil {
		e.t.Fatal(err)
	}
	var out runDetailJSON
	e.call(http.MethodGet, Prefix+"/runs/"+run.ID, "", http.StatusOK, &out)
	return out
}

func TestRunListSaysWhatHoldsARun(t *testing.T) {
	e := newFlowEnv(t)
	hook := func(name, step string) string {
		return e.createWorkflow("name: " + name + "\ntriggers: [{id: alerts, event: webhook.received}]\nsteps:\n" + step).ID
	}
	body := map[string]any{"body": map[string]any{"level": "low"}}
	answer := e.startAndTick(hook("Answer", "  - {id: ask, wait: {timeout: 1d, for: {ok: [{event: dashboard.answered}]}}}\n"), body)
	delay := e.startAndTick(hook("Delay", "  - {id: pause, delay: 2h}\n"), body)
	is := e.fake.AddIssue(e.repo.Repo, "carol", "Crash on start", "It crashes.")
	event := e.startAndTick(e.createWorkflow(`name: Event
triggers: [{repository: {repositories: [fake:oak/app], events: [{event: issue.opened}]}}]
steps: [{id: closed, wait: {timeout: 1d, for: {closed: [{event: issue.closed}]}}}]
`).ID, map[string]any{"repository_id": e.repo.ID, "kind": "issue", "number": is.Number})
	idle := e.startAndTick(e.createWorkflow(`name: Idle
triggers: [{repository: {repositories: [fake:oak/app], events: [{event: issue.opened}]}}]
steps:
  - {id: say, if: {field: item.title, is: other}, uses: forge.comment, with: {marker: m, body: hi}}
`).ID, map[string]any{"repository_id": e.repo.ID, "kind": "issue", "number": is.Number})
	form := e.startAndTick(e.createWorkflow(`name: Release
triggers:
  - id: form
    event: manual.started
    with: {fields: {channel: {type: text}, version: {type: text, label: Version, required: true}, amount: {type: number}}}
steps: [{id: pause, delay: 2h}]
`).ID, map[string]any{"inputs": map[string]any{"channel": "beta", "version": "1.2", "amount": 1234567}})

	var list []runJSON
	e.call(http.MethodGet, Prefix+"/runs", "", http.StatusOK, &list)
	by := map[string]runJSON{}
	for _, r := range list {
		by[r.ID] = r
	}
	for id, want := range map[string]string{answer.ID: waitingDashboard, delay.ID: waitingDelay, event.ID: waitingEvent} {
		if w := by[id].Waiting; w == nil || w.Kind != want || w.Deadline == nil {
			t.Errorf("%s waiting = %+v, want %s", by[id].WorkflowName, w, want)
		}
	}
	if r := by[delay.ID]; r.State != engine.StateRunning {
		t.Errorf("a run in a delay is %s, want running", r.State)
	}
	if r := by[idle.ID]; r.State != engine.StateDone || !r.NothingDone || r.Waiting != nil {
		t.Errorf("a run with only skipped steps = %+v", r)
	}
	if by[answer.ID].NothingDone || by[form.ID].StartedWith != "Version: 1.2, amount: 1234567, channel: beta" || by[answer.ID].StartedWith != "" {
		t.Errorf("started with %q", by[form.ID].StartedWith)
	}
}

func TestRunListNothingDone(t *testing.T) {
	e := newFlowEnv(t)
	is := e.fake.AddIssue(e.repo.Repo, "carol", "Crash on start", "It crashes.")
	const skipped = "{if: {field: item.title, is: other}, uses: forge.comment, with: {marker: m, body: hi}}"
	const wait = "{id: ask, wait: {timeout: 1h, for: {ok: [{event: dashboard.answered}]}}}"
	start := func(name, more string, dry bool) string {
		wf := e.createWorkflow("name: " + name + "\ntriggers: [{repository: {repositories: [fake:oak/app], events: [{event: issue.opened}]}}]\nsteps:\n  - " +
			skipped + "\n" + more)
		return e.startAndTick(wf.ID, map[string]any{"repository_id": e.repo.ID, "kind": "issue", "number": is.Number, "dry_run": dry}).ID
	}
	want := map[string]bool{
		start("All skipped", "finally:\n  - "+skipped+"\n", false):                                            true,
		start("Finally wrote", "finally:\n  - {uses: forge.comment, with: {marker: f, body: done}}\n", false): false,
		start("Dry run at a wait", "  - "+wait+"\n", true):                                                    false,
	}
	for range 3 {
		if err := e.eng.Tick(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	var list []runJSON
	e.call(http.MethodGet, Prefix+"/runs", "", http.StatusOK, &list)
	if len(list) != len(want) {
		t.Fatalf("%d runs, want %d", len(list), len(want))
	}
	for _, r := range list {
		if r.State != engine.StateDone || r.FinallyState == "pending" || r.NothingDone != want[r.ID] {
			t.Errorf("%s: state %s, finally %s, nothing_done %v, want %v", r.WorkflowName, r.State, r.FinallyState, r.NothingDone, want[r.ID])
		}
	}
}

func TestRunEventIsForAdmins(t *testing.T) {
	sm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		role := "Application_Provider"
		if r.URL.Path == "/api/user/alice" {
			role = "Admin"
		}
		_, _ = w.Write([]byte(`{"name":"` + strings.TrimPrefix(r.URL.Path, "/api/user/") + `","roles":["` + role + `"]}`))
	}))
	t.Cleanup(sm.Close)
	e := newFlowEnvAuth(t, config.AdminAuthIntrospect, auth.NewIntrospector(sm.URL+"/api", sm.Client()))
	as := func(who, method, path, body string, want int, out any) string {
		t.Helper()
		code, raw := e.do(method, Prefix+path, body, jwt(who))
		if code != want {
			t.Fatalf("%s %s as %s = %d %s", method, path, who, code, raw)
		}
		if out != nil {
			mustDecode(t, raw, out)
		}
		return string(raw)
	}
	var wf savedJSON
	as("alice", http.MethodPost, "/workflows", mustJSON(map[string]any{"yaml": `name: Release
triggers: [{id: form, event: manual.started, with: {fields: {version: {type: text}, notes: {type: longtext}}}}]
steps: [{id: pause, delay: 2h}]
`}), http.StatusCreated, &wf)
	var run, got runDetailJSON
	as("alice", http.MethodPost, "/workflows/"+wf.ID+"/runs", `{"inputs":{"version":"v-secret"}}`, http.StatusCreated, &run)
	as("alice", http.MethodGet, "/runs/"+run.ID, "", http.StatusOK, &got)
	in, _ := got.Event.Data["inputs"].(map[string]any)
	if got.Event.Name != "manual.started" || in["version"] != "v-secret" || got.Event.Truncated || got.Event.Data["name"] != nil {
		t.Fatalf("event = %+v", got.Event)
	}
	if raw := as("bob", http.MethodGet, "/runs/"+run.ID, "", http.StatusOK, nil); strings.Contains(raw, "v-secret") {
		t.Errorf("a user reads the form's values: %s", raw)
	}
	if raw := as("bob", http.MethodGet, "/runs", "", http.StatusOK, nil); strings.Contains(raw, "v-secret") {
		t.Errorf("a user reads the form's values in the list: %s", raw)
	}
	if raw := as("alice", http.MethodGet, "/runs", "", http.StatusOK, nil); !strings.Contains(raw, "v-secret") {
		t.Errorf("the list lacks the form's values for an admin: %s", raw)
	}
}

func TestRunEventIsCapped(t *testing.T) {
	long := strings.Repeat("x", maxRunEvent)
	ev := runEvent(engine.Run{Data: map[string]any{"event": map[string]any{"name": "webhook.received",
		"body": map[string]any{"level": "low", "text": long}}}})
	body, _ := ev.Data["body"].(map[string]any)
	if text, _ := body["text"].(string); !ev.Truncated || body["level"] != "low" || len(text) != maxRunEventText {
		t.Errorf("clipped event = %v, truncated %v", body["level"], ev.Truncated)
	}
	many := make([]any, maxRunEvent)
	for i := range many {
		many[i] = "abc"
	}
	if ev = runEvent(engine.Run{Data: map[string]any{"event": map[string]any{"body": many}}}); !ev.Truncated || len(ev.Data) != 0 {
		t.Errorf("an event of many values keeps %d fields", len(ev.Data))
	}
	if runEvent(engine.Run{}) != nil {
		t.Error("a run without an event has one")
	}
}

func TestRunStepShowsItsJob(t *testing.T) {
	e := newFlowEnv(t)
	review := e.createWorkflow(e.template("review"))
	pull := e.fake.AddPull(e.repo.Repo, forge.PullRequest{Title: "Add things", Author: forge.User{Login: "dave"}})
	run := e.startAndTick(review.ID, map[string]any{"repository_id": e.repo.ID, "kind": "pull", "number": pull.Number})
	id := run.ID
	if j := run.Steps[0].Job; j == nil || j.State != "queued" || j.Attempt != 0 || j.Error != "" {
		t.Fatalf("job of a new step = %+v", j)
	}
	if _, err := e.db.ExecContext(t.Context(), `UPDATE jobs SET attempt = 1, error = 'The model server kept failing. It will be retried.' WHERE id = ?`,
		run.Steps[0].JobID); err != nil {
		t.Fatal(err)
	}
	e.call(http.MethodGet, Prefix+"/runs/"+run.ID, "", http.StatusOK, &run)
	if j := run.Steps[0].Job; j == nil || j.Attempt != 1 || !strings.Contains(j.Error, "will be retried") {
		t.Fatalf("job to be tried again = %+v", j)
	}
	e.call(http.MethodPost, Prefix+"/runs/"+run.ID+"/cancel", "", http.StatusOK, nil)
	if err := e.eng.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	run = runDetailJSON{}
	e.call(http.MethodGet, Prefix+"/runs/"+id, "", http.StatusOK, &run)
	if run.Steps[0].Job != nil {
		t.Errorf("an ended step still shows its job %+v", run.Steps[0].Job)
	}
}

func TestRepositoryCapSkips(t *testing.T) {
	e := newFlowEnv(t)
	var r repositoryJSON
	path := Prefix + "/repositories/" + e.repo.ID
	e.call(http.MethodGet, path, "", http.StatusOK, &r)
	if r.CapSkips != nil {
		t.Fatalf("cap_skips = %+v", r.CapSkips)
	}
	if _, err := e.db.ExecContext(t.Context(), `UPDATE repositories SET cap_skips = '{"at":5,"count":2,"text":"Two were skipped."}'`); err != nil {
		t.Fatal(err)
	}
	want := poller.CapSkips{At: 5, Count: 2, Text: "Two were skipped."}
	e.call(http.MethodGet, path, "", http.StatusOK, &r)
	var list []repositoryJSON
	e.call(http.MethodGet, Prefix+"/repositories", "", http.StatusOK, &list)
	if r.CapSkips == nil || *r.CapSkips != want || list[0].CapSkips == nil || *list[0].CapSkips != want {
		t.Errorf("cap_skips = %+v and %+v", r.CapSkips, list[0].CapSkips)
	}
}

func TestWorkflowUsedBy(t *testing.T) {
	e := newFlowEnv(t)
	target := e.createWorkflow(`name: Tell
triggers: [{id: form, event: manual.started, with: {fields: {text: {type: text}}}}]
steps: [{id: pause, delay: 2h}]
`)
	caller := e.createWorkflow(`name: Go
triggers: [{id: alerts, event: webhook.received}]
steps: [{id: call, uses: workflow.call, with: {workflow: Tell, inputs: {text: hi}}}]
`)
	var v workflowJSON
	e.call(http.MethodGet, Prefix+"/workflows/"+target.ID, "", http.StatusOK, &v)
	if len(v.UsedBy) != 1 || v.UsedBy[0] != (workflowRefJSON{ID: caller.ID, Name: "Go"}) {
		t.Errorf("used_by = %+v", v.UsedBy)
	}
	code, raw := e.do(http.MethodGet, Prefix+"/workflows/"+caller.ID, "", "")
	if code != http.StatusOK || !strings.Contains(string(raw), `"used_by":[]`) {
		t.Errorf("a workflow nothing starts = %d %s", code, raw)
	}
}
