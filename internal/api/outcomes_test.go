package api

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/legacyimport"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
	"github.com/robertjndw/oakestra-oakassistant/internal/triageplan"
)

// legacyTriageJob stores a published issue_triage job of the fixed
// features with its checked outcome, as the features left them.
func (e *flowEnv) legacyTriageJob(id string, n int, o triageplan.Outcome, finished time.Time) {
	e.t.Helper()
	raw, err := json.Marshal(o)
	if err != nil {
		e.t.Fatal(err)
	}
	ms := store.Millis(finished)
	if _, err := e.db.ExecContext(e.t.Context(), `INSERT INTO jobs (id, repository_id, feature, dedupe_key, number, state,
		published_mode, outcome_check, outcome_checked_at, state_since, created_at, finished_at, updated_at)
		VALUES (?, ?, 'issue_triage', ?, ?, 'done', 'apply', ?, ?, ?, ?, ?, ?)`,
		id, e.repo.ID, "legacy|"+id, n, string(raw), ms, ms, ms, ms, ms); err != nil {
		e.t.Fatal(err)
	}
}

func TestWorkflowOutcomes(t *testing.T) {
	e := newFlowEnv(t)
	wf := e.createWorkflow(e.template("triage"))
	path := Prefix + "/workflows/" + wf.ID + "/outcomes?repository_id=" + e.repo.ID

	kept := triageplan.Outcome{Depth: "fast", Mode: "apply", Labels: []triageplan.LabelOutcome{{Name: "bug", State: triageplan.LabelKept}},
		Missed: []string{}}
	removed := triageplan.Outcome{Depth: "thorough", Mode: "apply", Labels: []triageplan.LabelOutcome{{Name: "bug", State: triageplan.LabelRemoved}},
		Missed: []string{}}
	e.legacyTriageJob("j_1", 1, kept, e.now.Add(-48*time.Hour))
	e.legacyTriageJob("j_2", 2, removed, e.now.Add(-24*time.Hour))
	e.legacyTriageJob("j_old", 3, kept, e.now.Add(-60*24*time.Hour))

	// Without the import the feature's outcomes are not the workflow's.
	var out outcomesJSON
	e.call(http.MethodGet, path, "", http.StatusOK, &out)
	if out.Days != 30 || len(out.Windows) != 0 {
		t.Fatalf("before the import = %+v", out)
	}

	rep := legacyimport.Report{At: store.Millis(e.now), Workflows: []legacyimport.ReportWorkflow{{ID: wf.ID, Name: wf.Name,
		Feature: "issue_triage", Mode: "apply", Repositories: []string{e.repo.ID}}}}
	if err := store.PutSetting(t.Context(), e.db, store.SettingLegacyImport, rep); err != nil {
		t.Fatal(err)
	}
	code, raw := e.example("Outcomes of a workflow", http.MethodGet, path, "")
	out = outcomesJSON{}
	mustDecode(t, raw, &out)
	if code != http.StatusOK || len(out.Windows) != 1 {
		t.Fatalf("outcomes = %d %s", code, raw)
	}
	w := out.Windows[0]
	if w.StepID != "triage" || w.Uses != "triage" || w.Checked != 2 || w.BeforeWorkflows != 2 || string(w.Summary) == "null" {
		t.Fatalf("window = %+v", w)
	}
	var sum triageplan.Summary
	mustDecode(t, w.Summary, &sum)
	if sum.Jobs != 2 {
		t.Fatalf("summary = %s", w.Summary)
	}

	// The window reaches back as far as asked.
	e.call(http.MethodGet, path+"&days=90", "", http.StatusOK, &out)
	if out.Windows[0].BeforeWorkflows != 3 {
		t.Fatalf("90 days = %+v", out.Windows[0])
	}

	// Another workflow on the same repository does not get them.
	other := e.createWorkflow(e.template("review"))
	e.call(http.MethodGet, Prefix+"/workflows/"+other.ID+"/outcomes?repository_id="+e.repo.ID, "", http.StatusOK, &out)
	if len(out.Windows) != 0 {
		t.Fatalf("review outcomes = %+v", out)
	}

	for _, q := range []string{"", "?repository_id=" + e.repo.ID + "&days=0", "?repository_id=" + e.repo.ID + "&days=400"} {
		if code, raw := e.do(http.MethodGet, Prefix+"/workflows/"+wf.ID+"/outcomes"+q, "", ""); code != http.StatusUnprocessableEntity {
			t.Errorf("%q = %d %s", q, code, raw)
		}
	}
	e.call(http.MethodGet, Prefix+"/workflows/"+wf.ID+"/outcomes?repository_id=r_missing", "", http.StatusNotFound, nil)
	e.call(http.MethodGet, Prefix+"/workflows/w_missing/outcomes?repository_id="+e.repo.ID, "", http.StatusNotFound, nil)
}
