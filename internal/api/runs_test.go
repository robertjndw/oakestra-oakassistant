package api

import (
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/engine"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
)

func TestRunRoutes(t *testing.T) {
	e := newFlowEnv(t)
	triage := e.createWorkflow(e.template("triage"))
	review := e.createWorkflow(e.template("review"))
	issue := e.fake.AddIssue(e.repo.Repo, "carol", "Crash on start", "It crashes.")
	pull := e.fake.AddPull(e.repo.Repo, forge.PullRequest{Title: "Add things", Author: forge.User{Login: "dave"}})

	start := func(wf string, kind string, n int, dry bool) (int, []byte) {
		return e.example("Start a run", http.MethodPost, Prefix+"/workflows/"+wf+"/runs",
			mustJSON(map[string]any{"repository_id": e.repo.ID, "kind": kind, "number": n, "dry_run": dry}))
	}
	code, raw := start(triage.ID, "issue", issue.Number, true)
	if code != http.StatusCreated {
		t.Fatalf("dry run = %d %s", code, raw)
	}
	var dry runDetailJSON
	mustDecode(t, raw, &dry)
	if dry.ID == "" || !dry.DryRun || dry.Automatic || dry.WorkflowName != "Issue triage" || dry.Version != 1 ||
		dry.Item.Kind != "issue" || dry.Item.Number != issue.Number || dry.Item.Title != "Crash on start" ||
		dry.Decisions == nil || dry.Steps == nil {
		t.Fatalf("dry run = %+v", dry)
	}

	e.advance(time.Second)
	code, raw = start(review.ID, "pull", pull.Number, false)
	if code != http.StatusCreated {
		t.Fatalf("review run = %d %s", code, raw)
	}
	var manual runDetailJSON
	mustDecode(t, raw, &manual)

	list := func(q string) []runJSON {
		t.Helper()
		var out []runJSON
		e.call(http.MethodGet, Prefix+"/runs"+q, "", http.StatusOK, &out)
		return out
	}
	if got := list(""); len(got) != 2 || got[0].ID != manual.ID {
		t.Fatalf("all runs (newest first) = %+v", got)
	}
	if got := list("?workflow_id=" + triage.ID); len(got) != 1 || got[0].ID != dry.ID {
		t.Fatalf("by workflow = %+v", got)
	}
	if got := list("?kind=pull&number=" + strconv.Itoa(pull.Number)); len(got) != 1 || got[0].ID != manual.ID {
		t.Fatalf("by item = %+v", got)
	}
	if got := list("?kind=issue&number=" + strconv.Itoa(pull.Number)); len(got) != 0 {
		t.Fatalf("the pull request's number as an issue = %+v", got)
	}
	if got := list("?repository_id=r_other"); len(got) != 0 {
		t.Fatalf("another repository = %+v", got)
	}
	if got := list("?state=cancelled"); len(got) != 0 {
		t.Fatalf("cancelled before any cancel = %+v", got)
	}
	e.example("List runs", http.MethodGet, Prefix+"/runs?workflow_id="+triage.ID, "")

	// One pass of the engine queues the review step's job.
	if err := e.eng.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	code, raw = e.example("Read a run", http.MethodGet, Prefix+"/runs/"+manual.ID, "")
	var got runDetailJSON
	mustDecode(t, raw, &got)
	if code != http.StatusOK || got.ID != manual.ID || got.State != engine.StateRunning || len(got.Steps) == 0 ||
		got.Steps[0].Path != "steps[0]" || got.Steps[0].Uses != "review.run" || got.Steps[0].Outputs == nil {
		t.Fatalf("get = %d %s", code, raw)
	}

	// The step's job names its run, in the list and on its own page; a job
	// no run queued names none.
	jobID := got.Steps[0].JobID
	old := e.enqueue("old", forge.PullSubject(9))
	var jobList []jobJSON
	e.call(http.MethodGet, Prefix+"/jobs", "", http.StatusOK, &jobList)
	runOf := map[string]string{}
	for _, j := range jobList {
		runOf[j.ID] = j.RunID
	}
	if jobID == "" || runOf[jobID] != manual.ID || runOf[old.ID] != "" {
		t.Errorf("runs of jobs = %v, want %s for %s only", runOf, manual.ID, jobID)
	}
	var one jobDetailJSON
	e.call(http.MethodGet, Prefix+"/jobs/"+jobID, "", http.StatusOK, &one)
	if one.RunID != manual.ID {
		t.Errorf("job detail names run %q", one.RunID)
	}
	// The agent step's row sums up its job.
	if _, err := e.db.ExecContext(t.Context(), `UPDATE jobs SET model = 'm1', llm_prompt_tokens = 30, llm_completion_tokens = 12,
		limits = '{"max_steps":80,"token_ceiling":5000,"request_ceiling":176,"context_tokens":64000,"max_completion_tokens":8192}',
		transcript = '{"steps":7}', started_at = 1000, finished_at = 4500 WHERE id = ?`, jobID); err != nil {
		t.Fatal(err)
	}
	var withUsage runDetailJSON
	e.call(http.MethodGet, Prefix+"/runs/"+manual.ID, "", http.StatusOK, &withUsage)
	want := stepUsageJSON{Model: "m1", TokensUsed: 42, TokenCeiling: 5000, TurnsUsed: 7, MaxTurns: 80, DurationMS: 3500}
	if u := withUsage.Steps[0].Usage; u == nil || *u != want {
		t.Errorf("step usage = %+v, want %+v", u, want)
	}

	// A live run cannot be retried; a cancelled one cannot be cancelled again.
	code, raw = e.example("Retry a live run", http.MethodPost, Prefix+"/runs/"+manual.ID+"/retry", "")
	if code != http.StatusConflict || errCode(t, raw) != "invalid_state" {
		t.Fatalf("retry of a live run = %d %s", code, raw)
	}
	code, raw = e.example("Cancel a run", http.MethodPost, Prefix+"/runs/"+manual.ID+"/cancel", "")
	mustDecode(t, raw, &got)
	if code != http.StatusOK || got.State != engine.StateCancelled {
		t.Fatalf("cancel = %d %s", code, raw)
	}
	code, raw = e.do(http.MethodPost, Prefix+"/runs/"+manual.ID+"/cancel", "", "")
	if code != http.StatusConflict || errCode(t, raw) != "invalid_state" {
		t.Fatalf("second cancel = %d %s", code, raw)
	}
	if got := list("?state=cancelled"); len(got) != 1 || got[0].ID != manual.ID {
		t.Fatalf("cancelled runs = %+v", got)
	}
	code, raw = e.example("Retry a cancelled run", http.MethodPost, Prefix+"/runs/"+manual.ID+"/retry", "")
	mustDecode(t, raw, &got)
	if code != http.StatusOK || got.State != engine.StateRunning {
		t.Fatalf("retry = %d %s", code, raw)
	}

	tests := []struct {
		name, method, path, body, field string
		want                            int
	}{
		{"unknown run", http.MethodGet, "/runs/u_missing", "", "", 404},
		{"retry an unknown run", http.MethodPost, "/runs/u_missing/retry", "", "", 404},
		{"cancel an unknown run", http.MethodPost, "/runs/u_missing/cancel", "", "", 404},
		{"limit too large", http.MethodGet, "/runs?limit=201", "", "limit", 422},
		{"limit not a number", http.MethodGet, "/runs?limit=ten", "", "limit", 422},
		{"bad state", http.MethodGet, "/runs?state=sleeping", "", "state", 422},
		{"kind without number", http.MethodGet, "/runs?kind=issue", "", "number", 422},
		{"number without kind", http.MethodGet, "/runs?number=3", "", "kind", 422},
		{"start without kind", http.MethodPost, "/workflows/" + triage.ID + "/runs", `{"repository_id":"` + e.repo.ID + `","number":1}`, "kind", 422},
		{"start without number", http.MethodPost, "/workflows/" + triage.ID + "/runs", `{"repository_id":"` + e.repo.ID + `","kind":"issue"}`, "number", 422},
		{"start without repository", http.MethodPost, "/workflows/" + triage.ID + "/runs", `{"kind":"issue","number":1}`, "repository_id", 422},
		{"start on an unknown repository", http.MethodPost, "/workflows/" + triage.ID + "/runs", `{"repository_id":"r_missing","kind":"issue","number":1}`, "", 404},
		{"start an unknown workflow", http.MethodPost, "/workflows/w_missing/runs", `{"repository_id":"` + e.repo.ID + `","kind":"issue","number":1}`, "", 404},
		{"start on a missing issue", http.MethodPost, "/workflows/" + triage.ID + "/runs", `{"repository_id":"` + e.repo.ID + `","kind":"issue","number":99}`, "", 404},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, raw := e.do(tt.method, Prefix+tt.path, tt.body, "")
			if code != tt.want || !strings.Contains(string(raw), tt.field) {
				t.Fatalf("= %d %s, want %d naming %q", code, raw, tt.want, tt.field)
			}
			errCode(t, raw)
		})
	}
}

func TestAnswerRoute(t *testing.T) {
	e := newFlowEnv(t)
	wf := e.createWorkflow(`name: Approve
triggers: [{id: alerts, event: webhook.received}]
steps:
  - id: approve
    wait:
      message: 'Open an issue for {{ event.body.msg }}?'
      timeout: 2d
      for: {approved: [{event: dashboard.answered}], rejected: [{event: dashboard.answered}]}
`)
	var run runDetailJSON
	e.call(http.MethodPost, Prefix+"/workflows/"+wf.ID+"/runs", `{"body":{"msg":"disk full"}}`, http.StatusCreated, &run)
	if err := e.eng.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	code, raw := e.example("Read a run waiting for an answer", http.MethodGet, Prefix+"/runs/"+run.ID, "")
	mustDecode(t, raw, &run)
	if code != http.StatusOK || run.State != engine.StateWaiting || len(run.Steps) != 1 || run.Steps[0].WaitsFor == nil {
		t.Fatalf("waiting run = %d %s", code, raw)
	}
	w := run.Steps[0].WaitsFor
	if w.Message != "Open an issue for disk full?" || strings.Join(w.Answers, ",") != "approved,rejected" || run.Steps[0].Deadline == nil {
		t.Fatalf("waits_for = %+v", w)
	}
	answer := Prefix + "/runs/" + run.ID + "/answer"
	tests := []struct {
		name, path, body, field string
		want                    int
	}{
		{"unknown run", Prefix + "/runs/u_missing/answer", `{"step":"approve","case":"approved"}`, "", 404},
		{"no step", answer, `{"case":"approved"}`, "step", 422},
		{"no case", answer, `{"step":"approve"}`, "case", 422},
		{"a case the dashboard does not answer", answer, `{"step":"approve","case":"maybe"}`, "approved, rejected", 422},
		{"not a wait", answer, `{"step":"nothing","case":"approved"}`, "no wait", 422},
		{"a note too long", answer, mustJSON(map[string]any{"step": "approve", "case": "approved", "note": strings.Repeat("x", engine.MaxAnswerNote+1)}), "note", 422},
		{"a note with control characters", answer, `{"step":"approve","case":"approved","note":"a\u0007b"}`, "note", 422},
		{"an unknown field", answer, `{"step":"approve","case":"approved","by":"mallory"}`, "", 400},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, raw := e.do(http.MethodPost, tt.path, tt.body, "")
			if code != tt.want || !strings.Contains(string(raw), tt.field) {
				t.Fatalf("= %d %s, want %d naming %q", code, raw, tt.want, tt.field)
			}
			errCode(t, raw)
		})
	}
	code, raw = e.example("Answer a run's wait", http.MethodPost, answer, `{"step":"approve","case":"approved","note":"Looks real.\nGo ahead."}`)
	mustDecode(t, raw, &run)
	if code != http.StatusOK || run.State != engine.StateRunning || run.Steps[0].Outcome != "approved" ||
		run.Steps[0].Event["note"] != "Looks real.\nGo ahead." || run.Steps[0].Event["by"] != "dev" {
		t.Fatalf("answer = %d %s", code, raw)
	}
	code, raw = e.do(http.MethodPost, answer, `{"step":"approve","case":"rejected"}`, "")
	if code != http.StatusConflict || errCode(t, raw) != "invalid_state" {
		t.Fatalf("second answer = %d %s", code, raw)
	}
}
