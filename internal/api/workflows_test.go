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

func TestWorkflowRepositoryRoutesAreGone(t *testing.T) {
	e := newFlowEnv(t)
	review := e.createWorkflow(e.template("review"))
	path := Prefix + "/workflows/" + review.ID + "/repositories/" + e.repo.ID
	for _, method := range []string{http.MethodPost, http.MethodDelete, http.MethodPut} {
		code, raw := e.do(method, path, "", "")
		if code < 400 {
			t.Fatalf("%s %s = %d %s", method, path, code, raw)
		}
	}
	var wf workflowJSON
	e.call(http.MethodGet, Prefix+"/workflows/"+review.ID, "", http.StatusOK, &wf)
	if wf.Version != 1 || len(wf.RepositoryIDs) != 1 {
		t.Fatalf("a removed route changed the workflow: %+v", wf)
	}
}

// The trigger is the only place that says where a workflow listens, so
// POST /repositories takes no list of workflows.
func TestRepositoryCreateTakesNoWorkflows(t *testing.T) {
	e := newFlowEnv(t)
	review := e.createWorkflow(e.template("review"))
	e.fake.AddRepo(repoOf("oak/third"))
	code, raw := e.do(http.MethodPost, Prefix+"/repositories",
		mustJSON(map[string]any{"connection_id": e.conn.ID, "full_name": "oak/third", "workflows": []string{review.ID}}), "")
	if code != http.StatusBadRequest || !strings.Contains(string(raw), "workflows") {
		t.Fatalf("with workflows = %d %s", code, raw)
	}
	var repos []repositoryJSON
	e.call(http.MethodGet, Prefix+"/repositories", "", http.StatusOK, &repos)
	if len(repos) != 1 {
		t.Fatalf("a refused create left a repository: %+v", repos)
	}
	var created repositoryJSON
	e.call(http.MethodPost, Prefix+"/repositories",
		mustJSON(map[string]any{"connection_id": e.conn.ID, "full_name": "oak/third"}), http.StatusCreated, &created)
	if created.FullName != "oak/third" || len(created.Workflows) != 0 {
		t.Fatalf("created = %+v", created)
	}
}

// otherRepo is the env's review template listening to oak/other instead.
func (e *flowEnv) otherRepo(id string) string {
	return strings.Replace(e.template(id), "fake:oak/app", "fake:oak/other", 1)
}

func (e *flowEnv) repositoryNamed(full string) (repositoryJSON, bool) {
	e.t.Helper()
	var repos []repositoryJSON
	e.call(http.MethodGet, Prefix+"/repositories", "", http.StatusOK, &repos)
	for _, r := range repos {
		if r.FullName == full {
			return r, true
		}
	}
	return repositoryJSON{}, false
}

func TestWorkflowSaveAddsRepository(t *testing.T) {
	e := newFlowEnv(t)
	e.fake.AddRepo(repoOf("oak/other"))
	if _, ok := e.repositoryNamed("oak/other"); ok {
		t.Fatal("the repository exists before the save")
	}

	// Validate says it is fine and stores nothing.
	var vr validateJSON
	e.call(http.MethodPost, Prefix+"/workflows/validate", mustJSON(map[string]any{"yaml": e.otherRepo("review")}), http.StatusOK, &vr)
	if len(vr.Problems) != 0 {
		t.Fatalf("validate = %+v", vr)
	}
	if _, ok := e.repositoryNamed("oak/other"); ok {
		t.Fatal("validate added the repository")
	}

	var s savedJSON
	e.call(http.MethodPost, Prefix+"/workflows", mustJSON(map[string]any{"yaml": e.otherRepo("review")}), http.StatusCreated, &s)
	r, ok := e.repositoryNamed("oak/other")
	if !ok || !r.Enabled {
		t.Fatalf("repository after the save = %+v, %v", r, ok)
	}
	if !slices.Equal(s.Repositories, []string{"fake:oak/other"}) || !slices.Equal(s.RepositoryIDs, []string{r.ID}) {
		t.Fatalf("saved = %+v", s)
	}
	var wf workflowJSON
	e.call(http.MethodGet, Prefix+"/workflows/"+s.ID, "", http.StatusOK, &wf)
	if !slices.Equal(wf.RepositoryIDs, []string{r.ID}) || !slices.Equal(wf.Repositories, []string{"fake:oak/other"}) {
		t.Fatalf("workflow = %+v", wf)
	}
}

func TestWorkflowSaveRefusesUnseenRepository(t *testing.T) {
	e := newFlowEnv(t)
	def := e.otherRepo("review")
	code, raw := e.do(http.MethodPost, Prefix+"/workflows", mustJSON(map[string]any{"yaml": def}), "")
	if code != http.StatusUnprocessableEntity || !strings.Contains(string(raw), `"path":"triggers[0].repository.repositories[0]"`) ||
		!strings.Contains(string(raw), "cannot see the repository oak/other") {
		t.Fatalf("create = %d %s", code, raw)
	}
	var vr validateJSON
	e.call(http.MethodPost, Prefix+"/workflows/validate", mustJSON(map[string]any{"yaml": def}), http.StatusOK, &vr)
	if len(vr.Problems) != 1 || vr.Problems[0].Path != "triggers[0].repository.repositories[0]" {
		t.Fatalf("validate = %+v", vr)
	}
	if _, ok := e.repositoryNamed("oak/other"); ok {
		t.Fatal("a refused save added the repository")
	}
}

func TestWorkflowEnabledNeedsRepositories(t *testing.T) {
	e := newFlowEnv(t)
	tp, _ := workflow.LookupTemplate("review")
	empty := string(tp.YAML)

	code, raw := e.do(http.MethodPost, Prefix+"/workflows", mustJSON(map[string]any{"yaml": empty}), "")
	if code != http.StatusUnprocessableEntity || !strings.Contains(string(raw), `"path":"triggers[0].repository.repositories"`) {
		t.Fatalf("enabled create = %d %s", code, raw)
	}
	var s savedJSON
	e.call(http.MethodPost, Prefix+"/workflows", mustJSON(map[string]any{"yaml": empty, "enabled": false}), http.StatusCreated, &s)
	if s.Enabled || len(s.Repositories) != 0 {
		t.Fatalf("disabled create = %+v", s)
	}
	code, raw = e.do(http.MethodPost, Prefix+"/workflows/"+s.ID+"/enable", "", "")
	if code != http.StatusUnprocessableEntity || !strings.Contains(string(raw), "triggers[0].repository.repositories") {
		t.Fatalf("enable = %d %s", code, raw)
	}
	var wf workflowJSON
	e.call(http.MethodGet, Prefix+"/workflows/"+s.ID, "", http.StatusOK, &wf)
	if wf.Enabled {
		t.Fatalf("a refused enable switched it on: %+v", wf)
	}
}

// Deleting a repository takes it out of the workflows that name it, unless
// that would leave an enabled workflow without any repository.
func TestRepositoryDeleteDetaches(t *testing.T) {
	e := newFlowEnv(t)
	e.fake.AddRepo(repoOf("oak/other"))
	both := strings.Replace(e.template("review"), "repositories: [fake:oak/app]", "repositories: [fake:oak/app, fake:oak/other]", 1)
	review := e.createWorkflow(both)
	other, ok := e.repositoryNamed("oak/other")
	if !ok {
		t.Fatal("the save did not add oak/other")
	}

	e.call(http.MethodDelete, Prefix+"/repositories/"+other.ID, "", http.StatusNoContent, nil)
	var wf workflowJSON
	e.call(http.MethodGet, Prefix+"/workflows/"+review.ID, "", http.StatusOK, &wf)
	if wf.Version != 2 || !slices.Equal(wf.Repositories, []string{"fake:oak/app"}) || slices.Contains(wf.RepositoryIDs, other.ID) {
		t.Fatalf("workflow after the delete = %+v", wf)
	}

	// The last repository of an enabled workflow stays.
	code, raw := e.do(http.MethodDelete, Prefix+"/repositories/"+e.repo.ID, "", "")
	if code < 400 || code == http.StatusNotFound || !strings.Contains(string(raw), review.Name) {
		t.Fatalf("delete of the last repository = %d %s", code, raw)
	}
	if _, ok := e.repositoryNamed("oak/app"); !ok {
		t.Fatal("the refused delete removed the repository")
	}

	// A disabled workflow may be left without one.
	e.call(http.MethodPost, Prefix+"/workflows/"+review.ID+"/disable", "", http.StatusOK, nil)
	e.call(http.MethodDelete, Prefix+"/repositories/"+e.repo.ID, "", http.StatusNoContent, nil)
	e.call(http.MethodGet, Prefix+"/workflows/"+review.ID, "", http.StatusOK, &wf)
	if len(wf.Repositories) != 0 {
		t.Fatalf("workflow = %+v", wf)
	}
}

// A refused repository delete changes no workflow, not even one saved
// before the workflow that refused it was looked at.
func TestRepositoryDeleteIsAllOrNothing(t *testing.T) {
	e := newFlowEnv(t)
	e.fake.AddRepo(repoOf("oak/other"))
	both := strings.Replace(e.template("review"), "repositories: [fake:oak/app]", "repositories: [fake:oak/app, fake:oak/other]", 1)
	a := e.createWorkflow(strings.Replace(both, "name: ", "name: A both ", 1))
	b := e.createWorkflow(strings.Replace(e.template("review"), "name: ", "name: B only ", 1))

	code, raw := e.do(http.MethodDelete, Prefix+"/repositories/"+e.repo.ID, "", "")
	if code != http.StatusConflict || !strings.Contains(string(raw), b.Name) {
		t.Fatalf("delete = %d %s", code, raw)
	}
	var wf workflowJSON
	e.call(http.MethodGet, Prefix+"/workflows/"+a.ID, "", http.StatusOK, &wf)
	if wf.Version != 1 || !slices.Equal(wf.Repositories, []string{"fake:oak/app", "fake:oak/other"}) || !slices.Contains(wf.RepositoryIDs, e.repo.ID) {
		t.Fatalf("A after the refused delete = %+v", wf)
	}
	if _, ok := e.repositoryNamed("oak/app"); !ok {
		t.Fatal("the refused delete removed the repository")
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
		{"user creates", http.MethodPost, Prefix + "/workflows", body, http.StatusForbidden},
		{"user validates", http.MethodPost, Prefix + "/workflows/validate", body, http.StatusForbidden},
		{"user updates", http.MethodPut, w, body, http.StatusForbidden},
		{"user disables", http.MethodPost, w + "/disable", "", http.StatusForbidden},
		{"user enables", http.MethodPost, w + "/enable", "", http.StatusForbidden},
		{"user deletes", http.MethodDelete, w, "", http.StatusForbidden},
		{"user starts a run", http.MethodPost, w + "/runs", `{"repository_id":"r","kind":"issue","number":1}`, http.StatusForbidden},
		{"user plans a backfill", http.MethodGet, w + "/backfill?repository_id=" + e.repo.ID, "", http.StatusForbidden},
		{"user backfills", http.MethodPost, w + "/backfill", `{"repository_id":"r","numbers":[1]}`, http.StatusForbidden},
		{"user retries a run", http.MethodPost, Prefix + "/runs/u_x/retry", "", http.StatusForbidden},
		{"user cancels a run", http.MethodPost, Prefix + "/runs/u_x/cancel", "", http.StatusForbidden},
		{"user answers a run's wait", http.MethodPost, Prefix + "/runs/u_x/answer", `{"step":"approve","case":"approved"}`, http.StatusForbidden},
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
