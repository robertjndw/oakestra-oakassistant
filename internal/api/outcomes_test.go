package api

import (
	"net/http"
	"testing"
)

func TestWorkflowOutcomes(t *testing.T) {
	e := newFlowEnv(t)
	wf := e.createWorkflow(e.template("triage"))
	path := Prefix + "/workflows/" + wf.ID + "/outcomes?repository_id=" + e.repo.ID

	var out outcomesJSON
	e.call(http.MethodGet, path, "", http.StatusOK, &out)
	if out.Days != 30 || len(out.Windows) != 0 {
		t.Fatalf("a workflow without runs = %+v", out)
	}
	for _, q := range []string{"", "?repository_id=" + e.repo.ID + "&days=0", "?repository_id=" + e.repo.ID + "&days=400"} {
		if code, raw := e.do(http.MethodGet, Prefix+"/workflows/"+wf.ID+"/outcomes"+q, "", ""); code != http.StatusUnprocessableEntity {
			t.Errorf("%q = %d %s", q, code, raw)
		}
	}
	e.call(http.MethodGet, Prefix+"/workflows/"+wf.ID+"/outcomes?repository_id=r_missing", "", http.StatusNotFound, nil)
	e.call(http.MethodGet, Prefix+"/workflows/w_missing/outcomes?repository_id="+e.repo.ID, "", http.StatusNotFound, nil)
}
