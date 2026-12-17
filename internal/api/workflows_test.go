package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/auth"
	"github.com/robertjndw/oakestra-oakassistant/internal/config"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

func TestWorkflowCRUD(t *testing.T) {
	e := newFlowEnv(t)

	code, raw := e.example("Create a workflow from YAML", http.MethodPost, Prefix+"/workflows",
		mustJSON(map[string]any{"yaml": e.template("review")}))
	if code != http.StatusCreated {
		t.Fatalf("create = %d %s", code, raw)
	}
	var s savedJSON
	mustDecode(t, raw, &s)
	if s.ID == "" || s.Name != "Pull request review" || s.Version != 1 || !s.Enabled || s.Warnings == nil ||
		len(s.RepositoryIDs) != 1 || s.RepositoryIDs[0] != e.repo.ID || s.Repositories[0] != "fake:oak/app" || s.CreatedAt == 0 {
		t.Fatalf("created = %+v", s)
	}

	var list []workflowJSON
	e.call(http.MethodGet, Prefix+"/workflows", "", http.StatusOK, &list)
	if len(list) != 1 || list[0].ID != s.ID {
		t.Fatalf("list = %+v", list)
	}
	e.call(http.MethodGet, Prefix+"/workflows?repository_id="+e.repo.ID, "", http.StatusOK, &list)
	if len(list) != 1 {
		t.Fatalf("list for the repository = %+v", list)
	}
	e.call(http.MethodGet, Prefix+"/workflows?repository_id=r_other", "", http.StatusOK, &list)
	if len(list) != 0 {
		t.Fatalf("list for another repository = %+v", list)
	}

	code, raw = e.example("Read a workflow", http.MethodGet, Prefix+"/workflows/"+s.ID, "")
	var got workflowJSON
	mustDecode(t, raw, &got)
	if code != http.StatusOK || got.Version != 1 || len(got.Definition) == 0 {
		t.Fatalf("get = %d %+v", code, got)
	}

	// An update is a new version on top of the one it was made on.
	var d map[string]any
	if err := json.Unmarshal(got.Definition, &d); err != nil {
		t.Fatal(err)
	}
	d["description"] = "Reviews when asked."
	code, raw = e.example("Update a workflow", http.MethodPut, Prefix+"/workflows/"+s.ID,
		mustJSON(map[string]any{"definition": d, "base_version": 1}))
	if code != http.StatusOK {
		t.Fatalf("update = %d %s", code, raw)
	}
	mustDecode(t, raw, &s)
	if s.Version != 2 || s.Description != "Reviews when asked." {
		t.Fatalf("updated = %+v", s)
	}

	// A second change made on version 1 lost the race.
	code, raw = e.example("Update on a stale version", http.MethodPut, Prefix+"/workflows/"+s.ID,
		mustJSON(map[string]any{"definition": d, "base_version": 1}))
	if code != http.StatusConflict || errCode(t, raw) != "conflict" || !strings.Contains(string(raw), "2") {
		t.Fatalf("stale update = %d %s", code, raw)
	}

	var versions []versionJSON
	e.call(http.MethodGet, Prefix+"/workflows/"+s.ID+"/versions", "", http.StatusOK, &versions)
	if len(versions) != 2 {
		t.Fatalf("versions = %+v", versions)
	}
	var v1 versionJSON
	e.call(http.MethodGet, Prefix+"/workflows/"+s.ID+"/versions/1", "", http.StatusOK, &v1)
	if v1.Version != 1 || strings.Contains(string(v1.Definition), "Reviews when asked.") || v1.CreatedBy != "dev" {
		t.Fatalf("version 1 = %+v", v1)
	}
	e.call(http.MethodGet, Prefix+"/workflows/"+s.ID+"/versions/9", "", http.StatusNotFound, nil)
	e.call(http.MethodGet, Prefix+"/workflows/"+s.ID+"/versions/x", "", http.StatusNotFound, nil)

	code, raw = e.example("Disable a workflow", http.MethodPost, Prefix+"/workflows/"+s.ID+"/disable", "")
	mustDecode(t, raw, &got)
	if code != http.StatusOK || got.Enabled || got.Version != 2 {
		t.Fatalf("disabled = %d %+v", code, got)
	}
	e.call(http.MethodPost, Prefix+"/workflows/"+s.ID+"/enable", "", http.StatusOK, &got)
	if !got.Enabled {
		t.Fatalf("enabled = %+v", got)
	}

	// The repository shows the workflows that listen there.
	var repo repositoryJSON
	e.call(http.MethodGet, Prefix+"/repositories/"+e.repo.ID, "", http.StatusOK, &repo)
	if len(repo.Workflows) != 1 || repo.Workflows[0].ID != s.ID || !repo.Workflows[0].Enabled {
		t.Fatalf("repository workflows = %+v", repo.Workflows)
	}

	code, raw = e.example("Delete a workflow", http.MethodDelete, Prefix+"/workflows/"+s.ID, "")
	if code != http.StatusNoContent {
		t.Fatalf("delete = %d %s", code, raw)
	}
	e.call(http.MethodGet, Prefix+"/workflows/"+s.ID, "", http.StatusNotFound, nil)
	e.call(http.MethodDelete, Prefix+"/workflows/"+s.ID, "", http.StatusNotFound, nil)
	// A deleted workflow's versions stay readable for its runs.
	e.call(http.MethodGet, Prefix+"/workflows/"+s.ID+"/versions/2", "", http.StatusOK, &v1)
}

func TestWorkflowProblems(t *testing.T) {
	e := newFlowEnv(t)
	bad := strings.Replace(e.template("review"), "uses: review.post", "uses: review.publish", 1)
	bad = strings.Replace(bad, "name: Pull request review", "name: \"\"", 1)
	code, raw := e.example("Create a workflow that does not validate", http.MethodPost, Prefix+"/workflows",
		mustJSON(map[string]any{"yaml": bad}))
	if code != http.StatusUnprocessableEntity || errCode(t, raw) != "unprocessable" {
		t.Fatalf("create = %d %s", code, raw)
	}
	var env struct {
		Error struct {
			Details problemsJSON `json:"details"`
		} `json:"error"`
	}
	mustDecode(t, raw, &env)
	paths := map[string]bool{}
	for _, p := range env.Error.Details.Problems {
		paths[p.Path] = true
		if p.Message == "" {
			t.Errorf("problem without a message: %+v", p)
		}
	}
	if !paths["name"] || len(env.Error.Details.Problems) < 2 {
		t.Fatalf("problems = %+v", env.Error.Details.Problems)
	}

	// Validate answers the same problems with 200 and saves nothing.
	code, raw = e.example("Validate a definition", http.MethodPost, Prefix+"/workflows/validate", mustJSON(map[string]any{"yaml": bad}))
	var vr validateJSON
	mustDecode(t, raw, &vr)
	if code != http.StatusOK || len(vr.Problems) != len(env.Error.Details.Problems) || vr.Warnings == nil {
		t.Fatalf("validate = %d %s", code, raw)
	}
	code, raw = e.example("Validate a good definition", http.MethodPost, Prefix+"/workflows/validate",
		mustJSON(map[string]any{"yaml": e.template("triage")}))
	vr = validateJSON{}
	mustDecode(t, raw, &vr)
	if code != http.StatusOK || len(vr.Problems) != 0 {
		t.Fatalf("validate good = %d %s", code, raw)
	}
	var list []workflowJSON
	e.call(http.MethodGet, Prefix+"/workflows", "", http.StatusOK, &list)
	if len(list) != 0 {
		t.Fatalf("validate saved something: %+v", list)
	}

	// A YAML syntax error is a problem with a path too.
	code, raw = e.do(http.MethodPost, Prefix+"/workflows/validate", mustJSON(map[string]any{"yaml": "name: [unclosed"}), "")
	vr = validateJSON{}
	mustDecode(t, raw, &vr)
	if code != http.StatusOK || len(vr.Problems) == 0 {
		t.Fatalf("validate broken yaml = %d %s", code, raw)
	}

	// The server's own checks: an unknown repository, and a name that is
	// taken.
	e.createWorkflow(e.template("review"))
	unknown := strings.Replace(e.template("triage"), "fake:oak/app", "fake:oak/missing", 1)
	code, raw = e.do(http.MethodPost, Prefix+"/workflows", mustJSON(map[string]any{"yaml": unknown}), "")
	if code != http.StatusUnprocessableEntity || !strings.Contains(string(raw), "repositories") {
		t.Fatalf("unknown repository = %d %s", code, raw)
	}
	code, raw = e.example("Create a workflow whose name is taken", http.MethodPost, Prefix+"/workflows",
		mustJSON(map[string]any{"yaml": e.template("review")}))
	if code != http.StatusUnprocessableEntity || !strings.Contains(string(raw), `"path":"name"`) {
		t.Fatalf("name clash = %d %s", code, raw)
	}

	tests := []struct {
		name, method, path, body, field string
		want                            int
	}{
		{"both definition and yaml", http.MethodPost, "/workflows", `{"definition":{"name":"x"},"yaml":"name: x"}`, "definition", 422},
		{"neither", http.MethodPost, "/workflows", `{}`, "definition", 422},
		{"base version on create", http.MethodPost, "/workflows", `{"yaml":"name: x","base_version":3}`, "base_version", 422},
		{"update without base version", http.MethodPut, "/workflows/w_x", `{"yaml":"name: x"}`, "base_version", 422},
		{"unknown field", http.MethodPost, "/workflows", `{"yaml":"name: x","mode":"apply"}`, "", 400},
		{"update of an unknown workflow", http.MethodPut, "/workflows/w_missing", mustJSON(map[string]any{"yaml": e.template("enrichment"), "base_version": 1}), "", 404},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, raw := e.do(tt.method, Prefix+tt.path, tt.body, "")
			if code != tt.want || !strings.Contains(string(raw), tt.field) {
				t.Fatalf("= %d %s, want %d naming %q", code, raw, tt.want, tt.field)
			}
		})
	}
}

func TestWorkflowYAMLRoundTrip(t *testing.T) {
	e := newFlowEnv(t)
	s := e.createWorkflow(e.template("triage"))

	rec := e.raw(http.MethodGet, Prefix+"/workflows/"+s.ID+"/export", "", "")
	if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Type"), "application/yaml") {
		t.Fatalf("export = %d %s", rec.Code, rec.Header().Get("Content-Type"))
	}
	exported := rec.Body.String()
	if !strings.Contains(exported, "name: Issue triage") {
		t.Fatalf("export = %s", exported)
	}

	// Saving the exported text again gives the same definition.
	var got workflowJSON
	e.call(http.MethodGet, Prefix+"/workflows/"+s.ID, "", http.StatusOK, &got)
	var again savedJSON
	e.call(http.MethodPut, Prefix+"/workflows/"+s.ID, mustJSON(map[string]any{"yaml": exported, "base_version": 1}),
		http.StatusOK, &again)
	if string(again.Definition) != string(got.Definition) {
		t.Fatalf("round trip changed the definition:\n%s\n%s", got.Definition, again.Definition)
	}
	d, err := workflow.DecodeYAML([]byte(exported))
	if err != nil {
		t.Fatal(err)
	}
	if d.Name != "Issue triage" {
		t.Fatalf("decoded = %+v", d)
	}

	rec = e.raw(http.MethodGet, Prefix+"/workflows/"+s.ID+"/export?version=1", "", "")
	if rec.Code != http.StatusOK || rec.Body.String() != exported {
		t.Fatalf("export of version 1 = %d %s", rec.Code, rec.Body.String())
	}
	if rec := e.raw(http.MethodGet, Prefix+"/workflows/"+s.ID+"/export?version=7", "", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("export of a missing version = %d", rec.Code)
	}
	if rec := e.raw(http.MethodGet, Prefix+"/workflows/w_missing/export", "", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("export of a missing workflow = %d", rec.Code)
	}
}

func TestWorkflowTemplatesAndCatalog(t *testing.T) {
	e := newFlowEnv(t)
	var ts []templateJSON
	e.call(http.MethodGet, Prefix+"/workflow-templates", "", http.StatusOK, &ts)
	if len(ts) != len(workflow.Templates()) || len(ts) == 0 {
		t.Fatalf("templates = %d", len(ts))
	}
	for _, tp := range ts {
		if tp.ID == "" || tp.Name == "" || tp.YAML == "" || len(tp.Definition) == 0 {
			t.Errorf("template = %+v", tp)
		}
	}
	var c struct {
		Events []json.RawMessage `json:"events"`
		Steps  []json.RawMessage `json:"steps"`
		Types  []json.RawMessage `json:"types"`
	}
	e.call(http.MethodGet, Prefix+"/workflow-catalog", "", http.StatusOK, &c)
	if len(c.Events) == 0 || len(c.Steps) == 0 || len(c.Types) == 0 {
		t.Fatalf("catalog = %+v", c)
	}
}

func TestWorkflowRepositories(t *testing.T) {
	e := newFlowEnv(t)
	review := e.createWorkflow(e.template("review"))
	other := e.createRepo(e.conn.ID, "oak/other")
	e.fake.AddRepo(repoOf("oak/other"))

	path := Prefix + "/workflows/" + review.ID + "/repositories/" + other.ID
	code, raw := e.example("Attach a repository to a workflow", http.MethodPost, path, "")
	var s savedJSON
	mustDecode(t, raw, &s)
	if code != http.StatusOK || s.Version != 2 || len(s.RepositoryIDs) != 2 || !slices.Contains(s.Repositories, "fake:oak/other") {
		t.Fatalf("attach = %d %s", code, raw)
	}
	// Attaching again changes nothing.
	e.call(http.MethodPost, path, "", http.StatusOK, &s)
	if s.Version != 2 {
		t.Fatalf("second attach made version %d", s.Version)
	}
	code, raw = e.do(http.MethodDelete, path+"?base_version=1", "", "")
	if code != http.StatusConflict {
		t.Fatalf("stale detach = %d %s", code, raw)
	}
	e.call(http.MethodDelete, path+"?base_version=2", "", http.StatusOK, &s)
	if s.Version != 3 || len(s.RepositoryIDs) != 1 {
		t.Fatalf("detach = %+v", s)
	}
	e.call(http.MethodPost, Prefix+"/workflows/"+review.ID+"/repositories/r_missing", "", http.StatusNotFound, nil)
	e.call(http.MethodPost, Prefix+"/workflows/w_missing/repositories/"+other.ID, "", http.StatusNotFound, nil)

	// A new repository can be attached in the same request that adds it.
	triage := e.createWorkflow(e.template("triage"))
	e.fake.AddRepo(repoOf("oak/third"))
	body := mustJSON(map[string]any{"connection_id": e.conn.ID, "full_name": "oak/third", "workflows": []string{review.ID, triage.ID}})
	code, raw = e.example("Add a repository and attach it to workflows", http.MethodPost, Prefix+"/repositories", body)
	var created repositoryJSON
	mustDecode(t, raw, &created)
	if code != http.StatusCreated || len(created.Workflows) != 2 {
		t.Fatalf("create with workflows = %d %s", code, raw)
	}
	var wf workflowJSON
	e.call(http.MethodGet, Prefix+"/workflows/"+triage.ID, "", http.StatusOK, &wf)
	if !slices.Contains(wf.RepositoryIDs, created.ID) || wf.Version != 2 {
		t.Fatalf("triage after the attach = %+v", wf)
	}

	// An unknown workflow refuses the create before anything is written.
	e.fake.AddRepo(repoOf("oak/fourth"))
	code, raw = e.do(http.MethodPost, Prefix+"/repositories",
		mustJSON(map[string]any{"connection_id": e.conn.ID, "full_name": "oak/fourth", "workflows": []string{"w_missing"}}), "")
	if code != http.StatusUnprocessableEntity || !strings.Contains(string(raw), "workflows[0]") {
		t.Fatalf("unknown workflow = %d %s", code, raw)
	}

	// A workflow that refuses the repository undoes the whole create: a
	// second enabled workflow listening to assignments of the assistant on
	// the same repository is refused.
	fix1 := e.createWorkflow(strings.Replace(e.template("fix-issue"), "repositories: [fake:oak/app]", "repositories: []", 1))
	fix2Def := strings.Replace(e.template("fix-issue"), "repositories: [fake:oak/app]", "repositories: [fake:oak/other]", 1)
	fix2Def = strings.Replace(fix2Def, "name: Fix issue", "name: Fix issue too", 1)
	fix2 := e.createWorkflow(fix2Def)
	code, raw = e.example("Add a repository a workflow refuses", http.MethodPost, Prefix+"/repositories",
		mustJSON(map[string]any{"connection_id": e.conn.ID, "full_name": "oak/fourth", "workflows": []string{fix1.ID, fix2.ID}}))
	if code != http.StatusUnprocessableEntity || !strings.Contains(string(raw), "workflows[1]") {
		t.Fatalf("refused attach = %d %s", code, raw)
	}
	e.call(http.MethodGet, Prefix+"/workflows/"+fix1.ID, "", http.StatusOK, &wf)
	if len(wf.RepositoryIDs) != 0 {
		t.Fatalf("the first attach was not taken back: %+v", wf)
	}
	var repos []repositoryJSON
	e.call(http.MethodGet, Prefix+"/repositories", "", http.StatusOK, &repos)
	for _, r := range repos {
		if r.FullName == "oak/fourth" {
			t.Fatalf("the repository was left behind: %+v", r)
		}
	}

	// Deleting a repository takes it out of every workflow first.
	e.call(http.MethodDelete, Prefix+"/repositories/"+created.ID, "", http.StatusNoContent, nil)
	for _, id := range []string{review.ID, triage.ID} {
		e.call(http.MethodGet, Prefix+"/workflows/"+id, "", http.StatusOK, &wf)
		if slices.Contains(wf.RepositoryIDs, created.ID) || slices.Contains(wf.Repositories, "fake:oak/third") {
			t.Fatalf("workflow %s still names the deleted repository: %+v", id, wf)
		}
	}
}

func TestWorkflowAuth(t *testing.T) {
	sm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/user/alice":
			_, _ = w.Write([]byte(`{"name":"alice","roles":["Admin"]}`))
		case "/api/user/bob":
			_, _ = w.Write([]byte(`{"name":"bob","roles":["Application_Provider"]}`))
		default:
			w.WriteHeader(http.StatusUnauthorized)
		}
	}))
	t.Cleanup(sm.Close)
	e := newFlowEnvAuth(t, config.AdminAuthIntrospect, auth.NewIntrospector(sm.URL+"/api", sm.Client()))
	code, raw := e.do(http.MethodPost, Prefix+"/workflows", mustJSON(map[string]any{"yaml": e.template("triage")}), jwt("alice"))
	if code != http.StatusCreated {
		t.Fatalf("admin create = %d %s", code, raw)
	}
	var s savedJSON
	mustDecode(t, raw, &s)
	w := Prefix + "/workflows/" + s.ID
	body := mustJSON(map[string]any{"yaml": e.template("triage"), "base_version": 1})

	tests := []struct {
		name, method, path, body string
		want                     int
	}{
		{"user lists workflows", http.MethodGet, Prefix + "/workflows", "", http.StatusOK},
		{"user reads a workflow", http.MethodGet, w, "", http.StatusOK},
		{"user reads versions", http.MethodGet, w + "/versions", "", http.StatusOK},
		{"user reads a version", http.MethodGet, w + "/versions/1", "", http.StatusOK},
		{"user exports", http.MethodGet, w + "/export", "", http.StatusOK},
		{"user reads templates", http.MethodGet, Prefix + "/workflow-templates", "", http.StatusOK},
		{"user reads the catalog", http.MethodGet, Prefix + "/workflow-catalog", "", http.StatusOK},
		{"user reads outcomes", http.MethodGet, w + "/outcomes?repository_id=" + e.repo.ID, "", http.StatusOK},
		{"user lists runs", http.MethodGet, Prefix + "/runs", "", http.StatusOK},
		{"user reads the import", http.MethodGet, Prefix + "/import", "", http.StatusOK},
		{"user creates", http.MethodPost, Prefix + "/workflows", body, http.StatusForbidden},
		{"user validates", http.MethodPost, Prefix + "/workflows/validate", body, http.StatusForbidden},
		{"user updates", http.MethodPut, w, body, http.StatusForbidden},
		{"user disables", http.MethodPost, w + "/disable", "", http.StatusForbidden},
		{"user enables", http.MethodPost, w + "/enable", "", http.StatusForbidden},
		{"user deletes", http.MethodDelete, w, "", http.StatusForbidden},
		{"user attaches", http.MethodPost, w + "/repositories/" + e.repo.ID, "", http.StatusForbidden},
		{"user detaches", http.MethodDelete, w + "/repositories/" + e.repo.ID, "", http.StatusForbidden},
		{"user starts a run", http.MethodPost, w + "/runs", `{"repository_id":"r","kind":"issue","number":1}`, http.StatusForbidden},
		{"user plans a backfill", http.MethodGet, w + "/backfill?repository_id=" + e.repo.ID, "", http.StatusForbidden},
		{"user backfills", http.MethodPost, w + "/backfill", `{"repository_id":"r","numbers":[1]}`, http.StatusForbidden},
		{"user retries a run", http.MethodPost, Prefix + "/runs/u_x/retry", "", http.StatusForbidden},
		{"user cancels a run", http.MethodPost, Prefix + "/runs/u_x/cancel", "", http.StatusForbidden},
		{"admin disables", http.MethodPost, w + "/disable", "", http.StatusOK},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			token := jwt("bob")
			if strings.HasPrefix(tt.name, "admin") {
				token = jwt("alice")
			}
			code, raw := e.do(tt.method, tt.path, tt.body, token)
			if code != tt.want {
				t.Fatalf("= %d %s, want %d", code, raw, tt.want)
			}
		})
	}
}

func mustDecode(t *testing.T, raw []byte, v any) {
	t.Helper()
	if err := json.Unmarshal(raw, v); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
}

func repoOf(full string) forge.Repo {
	owner, name, _ := strings.Cut(full, "/")
	return forge.Repo{Owner: owner, Name: name}
}
