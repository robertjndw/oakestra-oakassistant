package api

import (
	"net/http"
	"strings"
	"testing"
)

func (e *fullEnv) listEndpoints() []llmEndpointJSON {
	e.t.Helper()
	var out []llmEndpointJSON
	e.call(http.MethodGet, Prefix+"/llm-endpoints", "", http.StatusOK, &out)
	return out
}

func TestLLMEndpointCRUD(t *testing.T) {
	e := newFullEnv(t, envConfig{})
	if got := e.listEndpoints(); len(got) != 0 {
		t.Fatalf("fresh list = %+v", got)
	}
	a := e.createEndpoint("good")
	if !a.HasAPIKey || !a.IsDefault || a.DefaultModel != "good" || a.FeatureModels == nil || a.CreatedAt == 0 {
		t.Fatalf("created = %+v", a)
	}
	var b llmEndpointJSON
	e.call(http.MethodPost, Prefix+"/llm-endpoints", `{"name":"second","base_url":"http://x:8000/v1/","default_model":"m","feature_models":{"pr_review":"big"}}`, http.StatusCreated, &b)
	if b.IsDefault || b.HasAPIKey || b.BaseURL != "http://x:8000/v1" || b.FeatureModels["pr_review"] != "big" {
		t.Fatalf("second = %+v", b)
	}

	var got llmEndpointJSON
	e.call(http.MethodPatch, Prefix+"/llm-endpoints/"+b.ID, `{"is_default":true,"default_model":"m2","feature_models":{}}`, http.StatusOK, &got)
	if !got.IsDefault || got.DefaultModel != "m2" || len(got.FeatureModels) != 0 {
		t.Fatalf("patched = %+v", got)
	}
	defaults := 0
	for _, x := range e.listEndpoints() {
		if x.IsDefault {
			defaults++
		}
	}
	if defaults != 1 {
		t.Fatalf("%d defaults", defaults)
	}
	e.call(http.MethodPatch, Prefix+"/llm-endpoints/"+b.ID, `{"api_key":""}`, http.StatusOK, &got)
	e.call(http.MethodGet, Prefix+"/llm-endpoints/"+a.ID, "", http.StatusOK, &got)
	if !got.HasAPIKey {
		t.Fatalf("get = %+v", got)
	}
	e.call(http.MethodDelete, Prefix+"/llm-endpoints/"+b.ID, "", http.StatusNoContent, nil)
	e.call(http.MethodGet, Prefix+"/llm-endpoints/"+b.ID, "", http.StatusNotFound, nil)
	e.call(http.MethodDelete, Prefix+"/llm-endpoints/"+b.ID, "", http.StatusNotFound, nil)
}

func TestLLMEndpointValidation(t *testing.T) {
	e := newFullEnv(t, envConfig{})
	a := e.createEndpoint("good")
	tests := []struct {
		name, method, path, body string
		want                     int
		field                    string
	}{
		{"no name", "POST", "", `{"base_url":"http://x/v1","default_model":"m"}`, 422, "name"},
		{"bad url", "POST", "", `{"name":"n","base_url":"ftp://x","default_model":"m"}`, 422, "base_url"},
		{"url with credentials", "POST", "", `{"name":"n","base_url":"http://u:p@x/v1","default_model":"m"}`, 422, "base_url"},
		{"no model", "POST", "", `{"name":"n","base_url":"http://x/v1"}`, 422, "default_model"},
		{"unknown feature", "POST", "", `{"name":"n","base_url":"http://x/v1","default_model":"m","feature_models":{"Not A Feature":"m"}}`, 422, "feature_models"},
		{"unknown field", "POST", "", `{"name":"n","base_url":"http://x/v1","default_model":"m","key":"x"}`, 400, ""},
		{"duplicate name", "POST", "", `{"name":"local","base_url":"http://x/v1","default_model":"m"}`, 409, ""},
		{"patch bad url", "PATCH", "/" + a.ID, `{"base_url":"nope"}`, 422, "base_url"},
		{"patch empty model", "PATCH", "/" + a.ID, `{"default_model":" "}`, 422, "default_model"},
		{"patch unset default", "PATCH", "/" + a.ID, `{"is_default":false}`, 422, "is_default"},
		{"patch missing", "PATCH", "/l_missing", `{"name":"x"}`, 404, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			code, raw := e.do(tc.method, Prefix+"/llm-endpoints"+tc.path, tc.body, "")
			if code != tc.want {
				t.Fatalf("status = %d, want %d: %s", code, tc.want, raw)
			}
			errCode(t, raw)
			if tc.field != "" && !strings.Contains(string(raw), tc.field) {
				t.Fatalf("error does not name %q: %s", tc.field, raw)
			}
		})
	}
}

func TestLLMEndpointDeleteInUse(t *testing.T) {
	e := newFullEnv(t, envConfig{})
	a := e.createEndpoint("good")
	c := e.createConnection("gh")
	var r repositoryJSON
	e.call(http.MethodPost, Prefix+"/repositories", `{"connection_id":"`+c.ID+`","full_name":"o/r","llm_endpoint_id":"`+a.ID+`"}`, http.StatusCreated, &r)
	code, raw := e.do(http.MethodDelete, Prefix+"/llm-endpoints/"+a.ID, "", "")
	if code != http.StatusConflict {
		t.Fatalf("delete in use = %d %s", code, raw)
	}
	e.call(http.MethodPatch, Prefix+"/repositories/"+r.ID, `{"llm_endpoint_id":null}`, http.StatusOK, nil)
	e.call(http.MethodDelete, Prefix+"/llm-endpoints/"+a.ID, "", http.StatusNoContent, nil)
}

func TestLLMEndpointVerifyAndModels(t *testing.T) {
	e := newFullEnv(t, envConfig{})
	a := e.createEndpoint("good")
	var v verifyChecksJSON
	e.call(http.MethodPost, Prefix+"/llm-endpoints/"+a.ID+"/verify", "", http.StatusOK, &v)
	if len(v.Checks) != 4 {
		t.Fatalf("checks = %+v", v)
	}
	for _, c := range v.Checks {
		if !c.OK {
			t.Fatalf("check failed: %+v", c)
		}
	}
	var m struct {
		Models []string `json:"models"`
	}
	e.call(http.MethodGet, Prefix+"/llm-endpoints/"+a.ID+"/models", "", http.StatusOK, &m)
	if strings.Join(m.Models, ",") != "good,other" {
		t.Fatalf("models = %v", m.Models)
	}
	// A wrong key turns into plain-language guidance, not the raw error.
	e.model.RequireKey = "another-key"
	code, raw := e.do(http.MethodGet, Prefix+"/llm-endpoints/"+a.ID+"/models", "", "")
	if code != http.StatusBadGateway || !strings.Contains(string(raw), "rejected the API key") {
		t.Fatalf("models with wrong key = %d %s", code, raw)
	}
	e.call(http.MethodPost, Prefix+"/llm-endpoints/"+a.ID+"/verify", "", http.StatusOK, &v)
	if v.Checks[0].OK || v.Checks[0].Hint == "" {
		t.Fatalf("checks = %+v", v.Checks)
	}
	e.call(http.MethodPost, Prefix+"/llm-endpoints/l_missing/verify", "", http.StatusNotFound, nil)
}

// No response about an endpoint may carry the key, in plain or sealed form.
func TestLLMEndpointSecretsNeverReturned(t *testing.T) {
	e := newFullEnv(t, envConfig{})
	a := e.createEndpoint("good")
	var sealed string
	if err := e.db.QueryRowContext(t.Context(), `SELECT api_key FROM llm_endpoints WHERE id = ?`, a.ID).Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	if sealed == "" || strings.Contains(sealed, llmTestKey) {
		t.Fatalf("stored key is not sealed: %q", sealed)
	}
	e.call(http.MethodGet, Prefix+"/llm-endpoints", "", http.StatusOK, nil)
	e.call(http.MethodGet, Prefix+"/llm-endpoints/"+a.ID, "", http.StatusOK, nil)
	e.call(http.MethodPatch, Prefix+"/llm-endpoints/"+a.ID, `{"api_key":"`+llmTestKey+`","name":"renamed"}`, http.StatusOK, nil)
	e.call(http.MethodPost, Prefix+"/llm-endpoints/"+a.ID+"/verify", "", http.StatusOK, nil)
	e.call(http.MethodGet, Prefix+"/llm-endpoints/"+a.ID+"/models", "", http.StatusOK, nil)
	e.readyUntil("done")
	e.setup()
	e.model.RequireKey = "another-key"
	e.do(http.MethodGet, Prefix+"/llm-endpoints/"+a.ID+"/models", "", "")
	e.do(http.MethodPost, Prefix+"/llm-endpoints/"+a.ID+"/verify", "", "")
	e.verifyStep(StepLLMEndpoint)
	// A key that no longer opens (OAS_SECRET_KEY changed).
	if _, err := e.db.ExecContext(t.Context(), `UPDATE llm_endpoints SET api_key = 'v1:AAAA' WHERE id = ?`, a.ID); err != nil {
		t.Fatal(err)
	}
	e.do(http.MethodPost, Prefix+"/llm-endpoints/"+a.ID+"/verify", "", "")
	e.do(http.MethodGet, Prefix+"/llm-endpoints/"+a.ID+"/models", "", "")
	e.verifyStep(StepLLMEndpoint)

	for _, b := range e.bodies {
		for _, secret := range []string{llmTestKey, sealed, "v1:", `"api_key"`} {
			if strings.Contains(b, secret) {
				t.Fatalf("response contains %q: %s", secret, b)
			}
		}
	}
}
