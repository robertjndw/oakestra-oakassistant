package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/config"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge/github"
)

const registrationRoute = Prefix + "/connections/registration"

// startRegistration starts a registration and returns the state the forge
// would echo back.
func (e *testEnv) startRegistration(body string) (state string, reg forge.RegistrationForm) {
	e.t.Helper()
	e.call(http.MethodPost, registrationRoute, body, http.StatusOK, &reg)
	u, err := url.Parse(reg.URL)
	if err != nil || u.Query().Get("state") == "" {
		e.t.Fatalf("registration URL %q carries no state", reg.URL)
	}
	return u.Query().Get("state"), reg
}

// setState replaces a connection's driver state.
func setState(raw string) func(json.RawMessage) (json.RawMessage, error) {
	return func(json.RawMessage) (json.RawMessage, error) { return json.RawMessage(raw), nil }
}

func completeBody(code, state string) string {
	b, _ := json.Marshal(map[string]string{"code": code, "state": state})
	return string(b)
}

func TestRegistrationCreatesConnection(t *testing.T) {
	e := newEnv(t, config.AdminAuthNone, nil)
	state, reg := e.startRegistration(`{"org":"acme","name":" acme-bot ","public":true,"redirect_url":"https://dash.example/addons/oas/setup","base_url":"https://ghe.example/api/v3/"}`)
	if !strings.HasPrefix(reg.URL, "https://ghe.example/api/v3/new?org=acme&state=") ||
		reg.Manifest != `{"name":"acme-bot","public":true,"redirect_url":"https://dash.example/addons/oas/setup"}` {
		t.Fatalf("registration = %+v", reg)
	}

	var c connectionJSON
	e.call(http.MethodPost, registrationRoute+"/complete", completeBody("4711", state), http.StatusCreated, &c)
	if c.Kind != github.Kind || c.Config["app_id"] != "4711" || c.Name != "OakAssistant" || c.BaseURL != "https://ghe.example/api/v3" || !c.HasSecret {
		t.Fatalf("connection = %+v", c)
	}
	if c.InstallURL == "" {
		t.Fatalf("the install link is unknown although the slug came with the App: %+v", c)
	}
	// The key works: the factory can open and use it.
	if _, err := e.factory.ForConnection(t.Context(), c.ID); err != nil {
		t.Fatalf("the stored App cannot be used: %v", err)
	}

	// A state is good for one App.
	code, raw := e.do(http.MethodPost, registrationRoute+"/complete", completeBody("4712", state), "")
	if code != http.StatusUnprocessableEntity || !strings.Contains(string(raw), "did not start") {
		t.Fatalf("second use of a state = %d %s", code, raw)
	}

	// A second App of the same name gets a name of its own.
	state, _ = e.startRegistration(`{"redirect_url":"https://dash.example/setup"}`)
	var second connectionJSON
	e.call(http.MethodPost, registrationRoute+"/complete", completeBody("4713", state), http.StatusCreated, &second)
	if second.Name != "OakAssistant 4713" || second.BaseURL != github.DefaultBaseURL {
		t.Fatalf("second connection = %+v", second)
	}

	for _, b := range e.bodies {
		if strings.Contains(b, "PRIVATE KEY") || strings.Contains(b, "SUPERSECRET") {
			t.Fatalf("a response carries the key: %s", b)
		}
	}
}

func TestRegistrationReplacesConnection(t *testing.T) {
	e := newEnv(t, config.AdminAuthNone, nil)
	old := e.createConnection("gh")
	if err := e.forges.UpdateState(t.Context(), old.ID, setState(`{"installations":{"acme":9}}`)); err != nil {
		t.Fatal(err)
	}
	// The connection decides the host, whatever the request says.
	state, reg := e.startRegistration(`{"connection_id":"` + old.ID + `","base_url":"https://elsewhere.example/api/v3","redirect_url":"https://dash.example/setup"}`)
	if !strings.HasPrefix(reg.URL, github.DefaultBaseURL+"/new") {
		t.Fatalf("registration URL = %q", reg.URL)
	}
	var c connectionJSON
	e.call(http.MethodPost, registrationRoute+"/complete", completeBody("900", state), http.StatusOK, &c)
	if c.ID != old.ID || c.Name != "gh" || c.Config["app_id"] != "900" || len(c.Accounts) != 0 ||
		c.InstallURL != "https://github.example/apps/oak-900/installations/new" {
		t.Fatalf("replaced connection = %+v", c)
	}

	// A connection deleted while GitHub was open is created again.
	state, _ = e.startRegistration(`{"connection_id":"` + old.ID + `","redirect_url":"https://dash.example/setup"}`)
	e.call(http.MethodDelete, Prefix+"/connections/"+old.ID, "", http.StatusNoContent, nil)
	e.call(http.MethodPost, registrationRoute+"/complete", completeBody("901", state), http.StatusCreated, &c)
	if c.ID == old.ID || c.Config["app_id"] != "901" {
		t.Fatalf("connection after delete = %+v", c)
	}

	e.call(http.MethodPost, registrationRoute, `{"connection_id":"conn_missing","redirect_url":"https://dash.example/setup"}`, http.StatusNotFound, nil)
}

func TestRegistrationHandle(t *testing.T) {
	e := newEnv(t, config.AdminAuthNone, nil)
	state, _ := e.startRegistration(`{"handle":"@OakAssistant","public":true,"redirect_url":"https://dash.example/setup"}`)
	var c connectionJSON
	e.call(http.MethodPost, registrationRoute+"/complete", completeBody("700", state), http.StatusCreated, &c)
	if c.Handle != "OakAssistant" {
		t.Fatalf("new connection = %+v", c)
	}
	// Replacing the App without a handle keeps the one the connection has.
	state, _ = e.startRegistration(`{"connection_id":"` + c.ID + `","redirect_url":"https://dash.example/setup"}`)
	e.call(http.MethodPost, registrationRoute+"/complete", completeBody("701", state), http.StatusOK, &c)
	if c.Config["app_id"] != "701" || c.Handle != "OakAssistant" {
		t.Fatalf("replaced = %+v", c)
	}
	state, _ = e.startRegistration(`{"connection_id":"` + c.ID + `","handle":"acme-oak","redirect_url":"https://dash.example/setup"}`)
	e.call(http.MethodPost, registrationRoute+"/complete", completeBody("702", state), http.StatusOK, &c)
	if c.Handle != "acme-oak" {
		t.Fatalf("replaced with a handle = %+v", c)
	}
	// An empty handle is an answer too: it removes the one that is there.
	state, _ = e.startRegistration(`{"connection_id":"` + c.ID + `","handle":"","redirect_url":"https://dash.example/setup"}`)
	e.call(http.MethodPost, registrationRoute+"/complete", completeBody("703", state), http.StatusOK, &c)
	if c.Handle != "" {
		t.Fatalf("replaced with an empty handle = %+v", c)
	}
	code, raw := e.do(http.MethodPost, registrationRoute, `{"handle":"two people","redirect_url":"https://dash.example/setup"}`, "")
	if code != http.StatusUnprocessableEntity || !strings.Contains(string(raw), "handle: ") {
		t.Fatalf("bad handle = %d %s", code, raw)
	}
}

func TestRegistrationRefusals(t *testing.T) {
	e := newEnv(t, config.AdminAuthNone, nil)
	for _, tt := range []struct{ name, body string }{
		{"no redirect", `{}`},
		{"redirect is not http", `{"redirect_url":"javascript:alert(1)"}`},
		{"redirect with credentials", `{"redirect_url":"https://u:p@dash.example/setup"}`},
		{"base url", `{"redirect_url":"https://dash.example/setup","base_url":"ftp://x"}`},
		{"driver refuses", `{"redirect_url":"https://dash.example/setup","org":"bad org"}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if code, raw := e.do(http.MethodPost, registrationRoute, tt.body, ""); code != http.StatusUnprocessableEntity {
				t.Fatalf("= %d %s", code, raw)
			}
		})
	}

	// A page may only send the code to its own origin.
	origin := func(o string) int {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, registrationRoute, strings.NewReader(`{"redirect_url":"https://dash.example/setup"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", o)
		rec := httptest.NewRecorder()
		e.h.ServeHTTP(rec, req)
		return rec.Code
	}
	if got := origin("https://evil.example"); got != http.StatusUnprocessableEntity {
		t.Fatalf("foreign origin = %d", got)
	}
	if got := origin("https://dash.example"); got != http.StatusOK {
		t.Fatalf("own origin = %d", got)
	}

	for _, body := range []string{`{}`, `{"code":"1"}`, completeBody("1", "never-started")} {
		if code, raw := e.do(http.MethodPost, registrationRoute+"/complete", body, ""); code != http.StatusUnprocessableEntity {
			t.Fatalf("complete %s = %d %s", body, code, raw)
		}
	}

	// A code the forge refuses ends the registration; a forge that cannot
	// be reached keeps it, so the same link works once the forge is back.
	state, _ := e.startRegistration(`{"redirect_url":"https://dash.example/setup"}`)
	if code, raw := e.do(http.MethodPost, registrationRoute+"/complete", completeBody("down", state), ""); code != http.StatusBadGateway || strings.Contains(string(raw), "dial tcp") {
		t.Fatalf("unreachable forge = %d %s", code, raw)
	}
	if code, raw := e.do(http.MethodPost, registrationRoute+"/complete", completeBody("spent", state), ""); code != http.StatusUnprocessableEntity || !strings.Contains(string(raw), "no longer accepts") {
		t.Fatalf("spent code = %d %s", code, raw)
	}
	if code, _ := e.do(http.MethodPost, registrationRoute+"/complete", completeBody("5", state), ""); code != http.StatusUnprocessableEntity {
		t.Fatalf("state after a refused code = %d", code)
	}
	var cs []connectionJSON
	e.call(http.MethodGet, Prefix+"/connections", "", http.StatusOK, &cs)
	if len(cs) != 0 {
		t.Fatalf("connections = %+v", cs)
	}
}

func TestRegistrationStates(t *testing.T) {
	var s registrationStates
	t0 := time.Unix(1_700_000_000, 0)
	s.put("old", pendingRegistration{baseURL: "a", expires: t0.Add(time.Minute)}, t0)
	if _, ok := s.take("old", t0.Add(2*time.Minute)); ok {
		t.Fatal("an expired state was accepted")
	}
	for i := range maxPendingRegistrations + 5 {
		at := t0.Add(time.Duration(i) * time.Second)
		s.put("s"+string(rune('A'+i)), pendingRegistration{expires: at.Add(registrationStateTTL)}, at)
	}
	if len(s.m) != maxPendingRegistrations {
		t.Fatalf("pending = %d, want the cap %d", len(s.m), maxPendingRegistrations)
	}
	if _, ok := s.take("sA", t0); ok {
		t.Fatal("the oldest state survived the cap")
	}
	newest := "s" + string(rune('A'+maxPendingRegistrations+4))
	p, ok := s.take(newest, t0)
	if !ok {
		t.Fatal("the newest state is gone")
	}
	if _, ok := s.take(newest, t0); ok {
		t.Fatal("a state was taken twice")
	}
	s.restore(newest, p)
	if _, ok := s.take(newest, t0); !ok {
		t.Fatal("a restored state is gone")
	}
}

// The registration routes take the kind, and a kind without a Registrar
// answers 503 instead of pretending.
func TestRegistrationKinds(t *testing.T) {
	e := newPlatformsEnv(t)
	tests := []struct {
		name, method, path, body string
		want                     int
	}{
		{"url for github", http.MethodGet, Prefix + "/connections/registration-url?kind=github&org=acme", "", http.StatusOK},
		{"url without kind among several", http.MethodGet, Prefix + "/connections/registration-url", "", http.StatusUnprocessableEntity},
		{"url for a token platform", http.MethodGet, Prefix + "/connections/registration-url?kind=fake", "", http.StatusServiceUnavailable},
		{"url for an unknown kind", http.MethodGet, Prefix + "/connections/registration-url?kind=nope", "", http.StatusUnprocessableEntity},
		{"start for a token platform", http.MethodPost, registrationRoute, `{"kind":"fake","redirect_url":"https://dash.example/setup"}`, http.StatusServiceUnavailable},
		{"start for github", http.MethodPost, registrationRoute, `{"kind":"github","redirect_url":"https://dash.example/setup"}`, http.StatusOK},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if code, raw := e.do(tt.method, tt.path, tt.body, ""); code != tt.want {
				t.Fatalf("= %d %s, want %d", code, raw, tt.want)
			}
		})
	}
}
