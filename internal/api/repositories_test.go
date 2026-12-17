package api

import (
	"net/http"
	"strings"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/config"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
)

func TestRepositoryCRUD(t *testing.T) {
	e := newEnv(t, config.AdminAuthNone, nil)
	c := e.createConnection("gh")

	var r repositoryJSON
	e.call(http.MethodPost, Prefix+"/repositories", `{"connection_id":"`+c.ID+`","full_name":"oakestra/oakestra",
		"poll_interval_seconds":120,"reproduction_enabled":true,"setup_command":"make deps","test_command":"make test",
		"placement_cluster":"cluster1","placement_node":"node-1","model":"qwen"}`,
		http.StatusCreated, &r)
	if r.FullName != "oakestra/oakestra" || r.Owner != "oakestra" || !r.Enabled || r.PollIntervalSeconds == nil ||
		*r.PollIntervalSeconds != 120 || !r.ReproductionEnabled || r.SetupCommand != "make deps" ||
		r.PlacementNode != "node-1" || r.Model != "qwen" || r.LastPolledAt != nil || r.CreatedAt == 0 {
		t.Fatalf("created = %+v", r)
	}
	// Without an engine nothing applies, and the list is still a list.
	if r.Workflows == nil || len(r.Workflows) != 0 {
		t.Fatalf("workflows = %#v", r.Workflows)
	}

	var got repositoryJSON
	e.call(http.MethodPatch, Prefix+"/repositories/"+r.ID, `{"enabled":false,"poll_interval_seconds":null,
		"placement_cluster":"","placement_node":""}`, http.StatusOK, &got)
	if got.Enabled || got.PollIntervalSeconds != nil || got.PlacementCluster != "" || got.TestCommand != "make test" {
		t.Fatalf("patched = %+v", got)
	}

	// An absent field keeps its value; only null clears.
	e.call(http.MethodPatch, Prefix+"/repositories/"+r.ID, `{"poll_interval_seconds":30}`, http.StatusOK, &got)
	e.call(http.MethodPatch, Prefix+"/repositories/"+r.ID, `{"model":"llama"}`, http.StatusOK, &got)
	if got.PollIntervalSeconds == nil || *got.PollIntervalSeconds != 30 || got.Model != "llama" {
		t.Fatalf("after two patches = %+v", got)
	}

	var list []repositoryJSON
	e.call(http.MethodGet, Prefix+"/repositories", "", http.StatusOK, &list)
	if len(list) != 1 || list[0].ID != r.ID {
		t.Fatalf("list = %+v", list)
	}

	e.call(http.MethodGet, Prefix+"/repositories/"+r.ID, "", http.StatusOK, &got)
	e.call(http.MethodDelete, Prefix+"/repositories/"+r.ID, "", http.StatusNoContent, nil)
	e.call(http.MethodGet, Prefix+"/repositories/"+r.ID, "", http.StatusNotFound, nil)
	e.call(http.MethodDelete, Prefix+"/repositories/"+r.ID, "", http.StatusNotFound, nil)
}

func TestRepositoryValidation(t *testing.T) {
	e := newEnv(t, config.AdminAuthNone, nil)
	c := e.createConnection("gh")
	existing := e.createRepo(c.ID, "o/taken")
	base := `"connection_id":"` + c.ID + `","full_name":"o/r"`
	tests := []struct {
		name, body string
		want       int
		field      string
	}{
		{"bad full name", `{"connection_id":"` + c.ID + `","full_name":"noslash"}`, 422, "full_name"},
		{"traversal", `{"connection_id":"` + c.ID + `","full_name":"o/.."}`, 422, "full_name"},
		{"missing connection", `{"full_name":"o/r"}`, 422, "connection_id"},
		{"unknown connection", `{"connection_id":"c_missing","full_name":"o/r"}`, 422, "connection_id"},
		{"interval too short", `{` + base + `,"poll_interval_seconds":5}`, 422, "poll_interval_seconds"},
		{"interval too long", `{` + base + `,"poll_interval_seconds":100000}`, 422, "poll_interval_seconds"},
		{"node without cluster", `{` + base + `,"placement_node":"n1"}`, 422, "placement_node"},
		{"bad cluster name", `{` + base + `,"placement_cluster":"a b"}`, 422, "placement_cluster"},
		{"long command", `{` + base + `,"setup_command":"` + strings.Repeat("x", maxCommandLen+1) + `"}`, 422, "setup_command"},
		{"long model", `{` + base + `,"model":"` + strings.Repeat("m", maxModelLen+1) + `"}`, 422, "model"},
		{"features are gone", `{` + base + `,"features":{"pr_review":{"mode":"apply"}}}`, 400, ""},
		{"unknown llm endpoint", `{` + base + `,"llm_endpoint_id":"l_missing"}`, 422, "llm_endpoint_id"},
		{"duplicate", `{"connection_id":"` + c.ID + `","full_name":"O/Taken"}`, 409, ""},
		{"unknown field", `{` + base + `,"owner":"o"}`, 400, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, raw := e.do(http.MethodPost, Prefix+"/repositories", tt.body, "")
			if code != tt.want {
				t.Fatalf("= %d %s, want %d", code, raw, tt.want)
			}
			errCode(t, raw)
			if tt.field != "" && !strings.Contains(string(raw), tt.field) {
				t.Fatalf("message does not name %s: %s", tt.field, raw)
			}
		})
	}
	// A failed create leaves nothing behind.
	var list []repositoryJSON
	e.call(http.MethodGet, Prefix+"/repositories", "", http.StatusOK, &list)
	if len(list) != 1 {
		t.Fatalf("repositories after failed creates = %d", len(list))
	}

	// A rejected patch changes nothing.
	code, raw := e.do(http.MethodPatch, Prefix+"/repositories/"+existing.ID,
		`{"enabled":false,"placement_node":"n1"}`, "")
	if code != 422 {
		t.Fatalf("patch = %d %s", code, raw)
	}
	var got repositoryJSON
	e.call(http.MethodGet, Prefix+"/repositories/"+existing.ID, "", http.StatusOK, &got)
	if !got.Enabled || got.PlacementNode != "" {
		t.Fatalf("after a rejected patch = %+v", got)
	}
	e.call(http.MethodPatch, Prefix+"/repositories/r_missing", `{"enabled":false}`, http.StatusNotFound, nil)
}

func TestRepositoryLLMEndpoint(t *testing.T) {
	e := newEnv(t, config.AdminAuthNone, nil)
	c := e.createConnection("gh")
	if _, err := e.db.ExecContext(t.Context(),
		`INSERT INTO llm_endpoints (id, name, base_url, default_model, created_at, updated_at) VALUES ('l_1', 'local', 'http://x/v1', 'm', 0, 0)`); err != nil {
		t.Fatal(err)
	}
	var r repositoryJSON
	e.call(http.MethodPost, Prefix+"/repositories", `{"connection_id":"`+c.ID+`","full_name":"o/r","llm_endpoint_id":"l_1"}`, http.StatusCreated, &r)
	if r.LLMEndpointID != "l_1" {
		t.Fatalf("created = %+v", r)
	}
	var cleared repositoryJSON
	e.call(http.MethodPatch, Prefix+"/repositories/"+r.ID, `{"llm_endpoint_id":null}`, http.StatusOK, &cleared)
	if cleared.LLMEndpointID != "" {
		t.Fatalf("after clearing = %+v", cleared)
	}
	code, raw := e.do(http.MethodPatch, Prefix+"/repositories/"+r.ID, `{"llm_endpoint_id":"l_2"}`, "")
	if code != 422 || !strings.Contains(string(raw), "llm_endpoint_id") {
		t.Fatalf("unknown endpoint = %d %s", code, raw)
	}
}

func TestRepositoryVerify(t *testing.T) {
	e := newEnv(t, config.AdminAuthNone, nil)
	c := e.createConnection("gh")
	e.fake.AddRepo(forge.Repo{Owner: "o", Name: "r"})
	known := e.createRepo(c.ID, "o/r")
	unknown := e.createRepo(c.ID, "o/missing")

	tests := []struct {
		name   string
		id     string
		setup  func()
		wantOK []bool
	}{
		{"passing", known.ID, func() {}, []bool{true, true}},
		{"not installed", unknown.ID, func() {}, []bool{false, false}},
		{"unreadable", known.ID, func() {
			e.fake.FailCheck(forge.CheckRepoReadable, "The App cannot read o/r.", "Grant Contents: Read-only.")
		}, []bool{true, false}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.setup()
			var got checksJSON
			e.call(http.MethodPost, Prefix+"/repositories/"+tt.id+"/verify", "", http.StatusOK, &got)
			if len(got.Checks) != len(tt.wantOK) {
				t.Fatalf("checks = %+v", got.Checks)
			}
			for i, ok := range tt.wantOK {
				if got.Checks[i].OK != ok || got.Checks[i].Message == "" {
					t.Errorf("check %d = %+v, want ok %v", i, got.Checks[i], ok)
				}
			}
		})
	}
	e.call(http.MethodPost, Prefix+"/repositories/r_missing/verify", "", http.StatusNotFound, nil)
}
