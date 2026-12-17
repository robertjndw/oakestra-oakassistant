package api

import (
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/engine"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/legacyimport"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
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
		got.Steps[0].Path != "steps[0]" || got.Steps[0].Uses != "review" || got.Steps[0].Outputs == nil {
		t.Fatalf("get = %d %s", code, raw)
	}

	// The step's job names its run, in the list and on its own page, and
	// shows no mode; a job no run queued names none.
	jobID := got.Steps[0].JobID
	old := e.enqueue("old", forge.PullSubject(9), "suggest")
	var jobList []jobJSON
	e.call(http.MethodGet, Prefix+"/jobs", "", http.StatusOK, &jobList)
	runOf := map[string]string{}
	for _, j := range jobList {
		runOf[j.ID] = j.RunID
		if j.ID == jobID && j.Mode != "" {
			t.Errorf("a workflow's job shows the mode %q", j.Mode)
		}
	}
	if jobID == "" || runOf[jobID] != manual.ID || runOf[old.ID] != "" {
		t.Errorf("runs of jobs = %v, want %s for %s only", runOf, manual.ID, jobID)
	}
	var one jobDetailJSON
	e.call(http.MethodGet, Prefix+"/jobs/"+jobID, "", http.StatusOK, &one)
	if one.RunID != manual.ID {
		t.Errorf("job detail names run %q", one.RunID)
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

func TestImportReport(t *testing.T) {
	e := newFlowEnv(t)
	var got importJSON
	code, raw := e.example("Import report before the import", http.MethodGet, Prefix+"/import", "")
	mustDecode(t, raw, &got)
	if code != http.StatusOK || got.Done || got.Report != nil || !strings.Contains(string(raw), `"report":null`) {
		t.Fatalf("before = %d %s", code, raw)
	}
	rep := legacyimport.Report{At: 1780315200000,
		Workflows: []legacyimport.ReportWorkflow{{ID: "w_1", Name: "Issue triage", Feature: "issue_triage", Mode: "apply",
			Repositories: []string{e.repo.ID}}},
		HandledItems: 3,
		Problems: []legacyimport.Problem{{RepositoryID: e.repo.ID, Repository: "oak/app", Feature: "pr_review",
			Message: "The review template could not be kept: it drops {{findings}}."}}}
	if err := store.PutSetting(t.Context(), e.db, store.SettingLegacyImport, rep); err != nil {
		t.Fatal(err)
	}
	code, raw = e.example("Import report", http.MethodGet, Prefix+"/import", "")
	got = importJSON{}
	mustDecode(t, raw, &got)
	if code != http.StatusOK || !got.Done || got.Report == nil || got.Report.HandledItems != 3 ||
		len(got.Report.Workflows) != 1 || len(got.Report.Problems) != 1 {
		t.Fatalf("after = %d %s", code, raw)
	}
}

func TestStepAt(t *testing.T) {
	tp, _ := workflow.LookupTemplate("fix-issue")
	d, err := tp.Definition()
	if err != nil {
		t.Fatal(err)
	}
	// Every step is found again under the path the engine stores for it.
	waits := 0
	var walk func(prefix, list string, steps []workflow.Step)
	walk = func(prefix, list string, steps []workflow.Step) {
		for i := range steps {
			p := prefix + list + "[" + strconv.Itoa(i) + "]"
			if got := stepAt(d, p); got != &steps[i] {
				t.Errorf("stepAt(%s) = %p, want %p", p, got, &steps[i])
			}
			if steps[i].Wait != nil {
				waits++
			}
			if steps[i].Repeat != nil {
				walk(p+".repeat.", "steps", steps[i].Repeat.Steps)
			}
		}
	}
	walk("", "steps", d.Steps)
	walk("", "finally", d.Finally)
	if waits == 0 {
		t.Fatal("the fix template has no wait")
	}
	for _, p := range []string{"steps[99]", "finally[99]", "nonsense", "steps[0].other", "steps[0].repeat.finally[0]"} {
		if st := stepAt(d, p); st != nil {
			t.Errorf("stepAt(%s) = %+v, want nil", p, st)
		}
	}
	if stepAt(nil, "steps[0]") != nil {
		t.Error("stepAt of no definition")
	}
}
