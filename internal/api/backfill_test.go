package api

import (
	"net/http"
	"strings"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/engine"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
)

func TestWorkflowBackfill(t *testing.T) {
	e := newFlowEnv(t)
	wf := e.createWorkflow(e.template("triage"))
	first := e.fake.AddIssue(e.repo.Repo, "carol", "Crash on start", "It crashes.")
	second := e.fake.AddIssue(e.repo.Repo, "dave", "Typo in README", "")
	e.fake.AddIssue(e.repo.Repo, "oak-bot[bot]", "Opened by the assistant", "")

	path := Prefix + "/workflows/" + wf.ID + "/backfill"
	code, raw := e.example("Plan a backfill", http.MethodGet, path+"?repository_id="+e.repo.ID, "")
	var plan backfillPlanJSON
	mustDecode(t, raw, &plan)
	if code != http.StatusOK || len(plan.Items) != 2 || plan.MaxBatch != engine.MaxBackfill {
		t.Fatalf("plan = %d %s", code, raw)
	}
	for _, it := range plan.Items {
		if it.Status != engine.BackfillNew || it.Labels == nil {
			t.Errorf("item = %+v", it)
		}
	}

	body := mustJSON(map[string]any{"repository_id": e.repo.ID, "numbers": []int{first.Number}})
	code, raw = e.example("Start a backfill", http.MethodPost, path, body)
	var res backfillResultJSON
	mustDecode(t, raw, &res)
	if code != http.StatusCreated || len(res.Started) != 1 || len(res.Skipped) != 0 || res.Started[0].Automatic {
		t.Fatalf("backfill = %d %s", code, raw)
	}

	// The same issue again is skipped with a reason; the other starts.
	body = mustJSON(map[string]any{"repository_id": e.repo.ID, "numbers": []int{first.Number, second.Number}})
	code, raw = e.example("Backfill an issue that already ran", http.MethodPost, path, body)
	res = backfillResultJSON{}
	mustDecode(t, raw, &res)
	if code != http.StatusCreated || len(res.Started) != 1 || len(res.Skipped) != 1 || res.Skipped[0].Number != first.Number ||
		res.Skipped[0].Reason == "" {
		t.Fatalf("second backfill = %d %s", code, raw)
	}

	plan = backfillPlanJSON{}
	e.call(http.MethodGet, path+"?repository_id="+e.repo.ID, "", http.StatusOK, &plan)
	for _, it := range plan.Items {
		if it.Status != engine.BackfillActive || it.RunID == "" {
			t.Errorf("after the backfill = %+v", it)
		}
	}

	pr := e.fake.AddPull(e.repo.Repo, forge.PullRequest{Title: "Change", Author: forge.User{Login: "carol"}, HeadRef: "change", Draft: true})
	plan = backfillPlanJSON{}
	e.call(http.MethodGet, path+"?kind=pull&repository_id="+e.repo.ID, "", http.StatusOK, &plan)
	if plan.Kind != "pull" || len(plan.Items) != 1 || plan.Items[0].Number != pr.Number || !plan.Items[0].Draft {
		t.Errorf("plan of pull requests = %+v", plan)
	}
	res = backfillResultJSON{}
	e.call(http.MethodPost, path, mustJSON(map[string]any{"repository_id": e.repo.ID, "kind": "pull", "numbers": []int{pr.Number}}), http.StatusCreated, &res)
	if len(res.Started) != 1 || res.Started[0].Item == nil || res.Started[0].Item.Kind != "pull" {
		t.Errorf("backfill of a pull request = %+v", res)
	}

	other := e.createRepo(e.conn.ID, "oak/other")
	tests := []struct {
		name, method, path, body, field string
		want                            int
	}{
		{"plan without repository", http.MethodGet, path, "", "repository_id", 422},
		{"plan on a repository the workflow does not run on", http.MethodGet, path + "?repository_id=" + other.ID, "", "", 409},
		{"plan of an unknown workflow", http.MethodGet, Prefix + "/workflows/w_missing/backfill?repository_id=" + e.repo.ID, "", "", 404},
		{"plan of an unknown kind", http.MethodGet, path + "?kind=commit&repository_id=" + e.repo.ID, "", "kind", 422},
		{"unknown kind", http.MethodPost, path, `{"repository_id":"` + e.repo.ID + `","kind":"commit","numbers":[1]}`, "kind", 422},
		{"no numbers", http.MethodPost, path, `{"repository_id":"` + e.repo.ID + `","numbers":[]}`, "numbers", 422},
		{"bad number", http.MethodPost, path, `{"repository_id":"` + e.repo.ID + `","numbers":[0]}`, "numbers", 422},
		{"too many", http.MethodPost, path, mustJSON(map[string]any{"repository_id": e.repo.ID, "numbers": make([]int, engine.MaxBackfill+1)}), "numbers", 422},
		{"no repository", http.MethodPost, path, `{"numbers":[1]}`, "repository_id", 422},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, raw := e.do(tt.method, tt.path, tt.body, "")
			if code != tt.want || !strings.Contains(string(raw), tt.field) {
				t.Fatalf("= %d %s, want %d naming %q", code, raw, tt.want, tt.field)
			}
		})
	}
}
