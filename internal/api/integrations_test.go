package api

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/auth"
	"github.com/robertjndw/oakestra-oakassistant/internal/config"
	"github.com/robertjndw/oakestra-oakassistant/internal/integrations"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
)

const (
	integrationSecret = "tok-integration-secret-9137"
	integrationAnswer = "answer-body-that-must-not-leak"
)

type integrationEnv struct {
	*fullEnv
	logs    *bytes.Buffer
	users   map[string][]string
	service *httptest.Server
	gotAuth atomic.Value
	hits    atomic.Int32
}

func newIntegrationEnv(t *testing.T) *integrationEnv {
	t.Helper()
	e := &integrationEnv{fullEnv: newFullEnv(t, envConfig{}), logs: &bytes.Buffer{}, users: map[string][]string{}}
	box, err := store.NewSecretBox(bytes.Repeat([]byte{5}, store.SecretKeyLen))
	if err != nil {
		t.Fatal(err)
	}
	st := integrations.NewStore(e.db, box)
	e.service = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.hits.Add(1)
		e.gotAuth.Store(r.Header.Get("Authorization"))
		switch r.URL.Path {
		case "/ping", "/hook":
			_, _ = w.Write([]byte(integrationAnswer))
		default:
			http.Error(w, integrationAnswer, http.StatusNotFound)
		}
	}))
	t.Cleanup(e.service.Close)
	e.opts.Integrations, e.opts.IntegrationClient = st, integrations.NewClient(st)
	e.opts.IntegrationUsers = func(_ context.Context, name string) ([]string, error) { return e.users[name], nil }
	e.opts.Logger = slog.New(slog.NewTextHandler(e.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	e.h = New(e.opts).Handler()
	return e
}

func (e *integrationEnv) create(body string) integrationJSON {
	e.t.Helper()
	var out integrationJSON
	e.call(http.MethodPost, Prefix+"/integrations", body, http.StatusCreated, &out)
	return out
}

func (e *integrationEnv) httpBody(name string) string {
	b, _ := json.Marshal(map[string]any{"name": name, "kind": "http", "base_url": e.service.URL, "auth": "bearer",
		"secret": integrationSecret, "allow_private_network": true})
	return string(b)
}

func TestIntegrationCRUD(t *testing.T) {
	e := newIntegrationEnv(t)
	var list []integrationJSON
	e.call(http.MethodGet, Prefix+"/integrations", "", http.StatusOK, &list)
	if list == nil || len(list) != 0 {
		t.Fatalf("fresh list = %+v, want []", list)
	}
	a := e.create(e.httpBody("team-api"))
	if a.ID == "" || a.Kind != "http" || a.Auth != "bearer" || !a.HasSecret || !a.AllowPrivateNetwork || a.CreatedAt == 0 || a.BaseURL != e.service.URL {
		t.Fatalf("created = %+v", a)
	}
	chat := e.create(`{"name":"chat","kind":"slack","secret":"https://hooks.example.test/T0/B0/xyz"}`)
	if chat.Kind != "slack" || !chat.HasSecret || chat.BaseURL != "https://hooks.example.test" || strings.Contains(chat.BaseURL, "xyz") {
		t.Fatalf("chat = %+v", chat)
	}
	var got integrationJSON
	e.call(http.MethodGet, Prefix+"/integrations/"+a.ID, "", http.StatusOK, &got)
	if got != a {
		t.Fatalf("get = %+v, want %+v", got, a)
	}
	e.call(http.MethodPatch, Prefix+"/integrations/"+a.ID, `{"name":"team-api2","allow_private_network":false}`, http.StatusOK, &got)
	if got.Name != "team-api2" || got.AllowPrivateNetwork || !got.HasSecret {
		t.Fatalf("patched = %+v", got)
	}
	e.call(http.MethodGet, Prefix+"/integrations", "", http.StatusOK, &list)
	if len(list) != 2 {
		t.Fatalf("list = %+v", list)
	}
	e.call(http.MethodDelete, Prefix+"/integrations/"+a.ID, "", http.StatusNoContent, nil)
	e.call(http.MethodGet, Prefix+"/integrations/"+a.ID, "", http.StatusNotFound, nil)
	e.call(http.MethodDelete, Prefix+"/integrations/"+a.ID, "", http.StatusNotFound, nil)
	e.call(http.MethodPatch, Prefix+"/integrations/in_missing", `{"name":"x"}`, http.StatusNotFound, nil)
}

func TestIntegrationValidation(t *testing.T) {
	e := newIntegrationEnv(t)
	a := e.create(e.httpBody("team-api"))
	tests := []struct {
		name, method, path, body string
		want                     int
		field                    string
	}{
		{"bad name", "POST", "", `{"name":"a b","kind":"http","base_url":"http://x.example","auth":"none"}`, 422, "name"},
		{"unknown kind", "POST", "", `{"name":"n","kind":"ftp"}`, 422, "kind"},
		{"bad url", "POST", "", `{"name":"n","kind":"http","base_url":"ftp://x","auth":"none"}`, 422, "base_url"},
		{"bearer without secret", "POST", "", `{"name":"n","kind":"http","base_url":"http://x.example","auth":"bearer"}`, 422, "secret"},
		{"chat without webhook", "POST", "", `{"name":"n","kind":"slack"}`, 422, "secret"},
		{"unknown field", "POST", "", `{"name":"n","kind":"http","token":"x"}`, 400, ""},
		{"duplicate name, other case", "POST", "", `{"name":"TEAM-API","kind":"http","base_url":"http://x.example","auth":"none"}`, 409, ""},
		{"patch other host keeps no secret", "PATCH", "/" + a.ID, `{"base_url":"http://elsewhere.example"}`, 422, "secret"},
		{"patch kind", "PATCH", "/" + a.ID, `{"kind":"slack"}`, 400, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			code, raw := e.do(tc.method, Prefix+"/integrations"+tc.path, tc.body, "")
			if code != tc.want {
				t.Fatalf("status = %d, want %d: %s", code, tc.want, raw)
			}
			if tc.field != "" && !strings.Contains(string(raw), tc.field+":") {
				t.Fatalf("body %s does not name field %q", raw, tc.field)
			}
		})
	}
}

func TestIntegrationInUseIsNotDeletedOrRenamed(t *testing.T) {
	e := newIntegrationEnv(t)
	a := e.create(e.httpBody("team-api"))
	e.users["team-api"] = []string{"Weekly report", "Alerts"}
	for _, tc := range []struct{ method, body string }{
		{http.MethodDelete, ""},
		{http.MethodPatch, `{"name":"renamed"}`},
	} {
		code, raw := e.do(tc.method, Prefix+"/integrations/"+a.ID, tc.body, "")
		if code != http.StatusConflict || !strings.Contains(string(raw), "Weekly report") || !strings.Contains(string(raw), "Alerts") {
			t.Fatalf("%s = %d %s, want 409 naming the workflows", tc.method, code, raw)
		}
	}
	// Other fields stay editable, and the integration is still there.
	e.call(http.MethodPatch, Prefix+"/integrations/"+a.ID, `{"allow_private_network":false}`, http.StatusOK, nil)
	delete(e.users, "team-api")
	e.call(http.MethodDelete, Prefix+"/integrations/"+a.ID, "", http.StatusNoContent, nil)

	// Without a source of uses nothing blocks, and a missing store is a 503.
	e.opts.IntegrationUsers = nil
	e.h = New(e.opts).Handler()
	b := e.create(e.httpBody("other"))
	e.call(http.MethodDelete, Prefix+"/integrations/"+b.ID, "", http.StatusNoContent, nil)
	e.opts.Integrations = nil
	e.h = New(e.opts).Handler()
	e.call(http.MethodGet, Prefix+"/integrations", "", http.StatusServiceUnavailable, nil)
}

func TestIntegrationTest(t *testing.T) {
	e := newIntegrationEnv(t)
	a := e.create(e.httpBody("team-api"))
	var res integrationTestJSON
	e.call(http.MethodPost, Prefix+"/integrations/"+a.ID+"/test", `{"path":"/ping"}`, http.StatusOK, &res)
	if !res.OK || res.Status != 200 || res.Message == "" {
		t.Fatalf("test = %+v", res)
	}
	if got, _ := e.gotAuth.Load().(string); got != "Bearer "+integrationSecret {
		t.Errorf("service saw Authorization %q", got)
	}
	e.call(http.MethodPost, Prefix+"/integrations/"+a.ID+"/test", `{"path":"/nothing"}`, http.StatusOK, &res)
	if res.OK || res.Status != 404 || res.Message == "" {
		t.Fatalf("404 test = %+v", res)
	}
	res = integrationTestJSON{}
	e.call(http.MethodPost, Prefix+"/integrations/"+a.ID+"/test", `{"path":"/../x"}`, http.StatusOK, &res)
	if res.OK || res.Status != 0 {
		t.Fatalf("refused path test = %+v", res)
	}
	// An empty body tests the base URL itself.
	before := e.hits.Load()
	e.call(http.MethodPost, Prefix+"/integrations/"+a.ID+"/test", "", http.StatusOK, &res)
	if e.hits.Load() != before+1 {
		t.Errorf("an empty body sent %d requests", e.hits.Load()-before)
	}

	// Private networks stay refused unless the integration allows them.
	e.call(http.MethodPatch, Prefix+"/integrations/"+a.ID, `{"allow_private_network":false}`, http.StatusOK, nil)
	before = e.hits.Load()
	e.call(http.MethodPost, Prefix+"/integrations/"+a.ID+"/test", `{"path":"/ping"}`, http.StatusOK, &res)
	if res.OK || e.hits.Load() != before {
		t.Fatalf("private address test = %+v, %d requests", res, e.hits.Load()-before)
	}

	chatBody, _ := json.Marshal(map[string]any{"name": "chat", "kind": "mattermost", "secret": e.service.URL + "/hook", "allow_private_network": true})
	chat := e.create(string(chatBody))
	before = e.hits.Load()
	e.call(http.MethodPost, Prefix+"/integrations/"+chat.ID+"/test", "", http.StatusOK, &res)
	if !res.OK || e.hits.Load() != before+1 {
		t.Fatalf("chat test = %+v", res)
	}
	e.call(http.MethodPost, Prefix+"/integrations/in_missing/test", "", http.StatusNotFound, nil)
}

func TestIntegrationsNeverShowSecrets(t *testing.T) {
	e := newIntegrationEnv(t)
	hook := e.service.URL + "/hook-secret-path-7421"
	chatBody, _ := json.Marshal(map[string]any{"name": "chat", "kind": "slack", "secret": hook, "allow_private_network": true})
	a := e.create(e.httpBody("team-api"))
	chat := e.create(string(chatBody))
	for _, id := range []string{a.ID, chat.ID} {
		e.do(http.MethodPost, Prefix+"/integrations/"+id+"/test", `{"path":"/ping"}`, "")
		e.do(http.MethodGet, Prefix+"/integrations/"+id, "", "")
	}
	e.do(http.MethodGet, Prefix+"/integrations", "", "")
	e.do(http.MethodPatch, Prefix+"/integrations/"+a.ID, `{"secret":"`+integrationSecret+`","auth":"none"}`, "")
	e.do(http.MethodPatch, Prefix+"/integrations/"+a.ID, `{"base_url":"http://elsewhere.example"}`, "")
	e.do(http.MethodPost, Prefix+"/integrations", `{"name":"bad name","kind":"http","secret":"`+integrationSecret+`"}`, "")
	for _, s := range []string{integrationSecret, "hook-secret-path-7421", integrationAnswer} {
		for _, b := range e.bodies {
			if strings.Contains(b, s) {
				t.Errorf("a response contains %q: %s", s, b)
			}
		}
		if strings.Contains(e.logs.String(), s) {
			t.Errorf("the log contains %q", s)
		}
	}
	if len(e.bodies) < 8 {
		t.Fatalf("only %d responses collected", len(e.bodies))
	}
}

func TestIntegrationRouteAccess(t *testing.T) {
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
	e := newIntegrationEnv(t)
	a := e.create(e.httpBody("team-api"))
	e.opts.AuthMode, e.opts.Introspector = config.AdminAuthIntrospect, auth.NewIntrospector(sm.URL+"/api", sm.Client())
	e.h = New(e.opts).Handler()
	tests := []struct {
		method, path, body, token string
		want                      int
	}{
		{"GET", "/integrations", "", "", 401},
		{"GET", "/integrations", "", jwt("bob"), 200},
		{"GET", "/integrations/" + a.ID, "", jwt("bob"), 200},
		{"POST", "/integrations", `{"name":"x","kind":"http","base_url":"http://x.example","auth":"none"}`, jwt("bob"), 403},
		{"PATCH", "/integrations/" + a.ID, `{"name":"x"}`, jwt("bob"), 403},
		{"DELETE", "/integrations/" + a.ID, "", jwt("bob"), 403},
		{"POST", "/integrations/" + a.ID + "/test", "", jwt("bob"), 403},
		{"POST", "/integrations/" + a.ID + "/test", "", jwt("alice"), 200},
	}
	for _, tc := range tests {
		if code, raw := e.do(tc.method, Prefix+tc.path, tc.body, tc.token); code != tc.want {
			t.Errorf("%s %s = %d, want %d: %s", tc.method, tc.path, code, tc.want, raw)
		}
	}
}
