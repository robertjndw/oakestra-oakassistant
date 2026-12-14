package api

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/auth"
	"github.com/robertjndw/oakestra-oakassistant/internal/config"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge/forgetest"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge/github"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
)

func TestConnectionInstallURLAndAccounts(t *testing.T) {
	e := newEnv(t, config.AdminAuthNone, nil)
	e.app.setSlug("oak")

	// Both fields are always present, empty while nothing is known.
	c := e.createConnection("gh")
	_, raw := e.do(http.MethodGet, Prefix+"/connections/"+c.ID, "", "")
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	if v, ok := fields["install_url"]; !ok || v != "" {
		t.Fatalf("install_url = %v (present %v) before the slug is known: %s", v, ok, raw)
	}
	if v, ok := fields["accounts"].([]any); !ok || len(v) != 0 {
		t.Fatalf("accounts = %v before anything is known: %s", fields["accounts"], raw)
	}
	if v, ok := fields["config"].(map[string]any); !ok || v["app_id"] != "12345" {
		t.Fatalf("config = %v: %s", fields["config"], raw)
	}
	for _, gone := range []string{"app_id", "app_slug", "has_private_key", "installations"} {
		if _, ok := fields[gone]; ok {
			t.Fatalf("connection still has %s: %s", gone, raw)
		}
	}

	tests := []struct {
		name string
		act  func()
	}{
		{"verify", func() { e.call(http.MethodPost, Prefix+"/connections/"+c.ID+"/verify", "", http.StatusOK, nil) }},
		{"sync", func() { e.call(http.MethodPost, Prefix+"/connections/"+c.ID+"/sync", "", http.StatusOK, nil) }},
	}
	const wantURL = "https://github.example/apps/oak/installations/new"
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Start from an unknown slug again, as after changing the App ID.
			if err := e.forges.UpdateState(t.Context(), c.ID, setState(`{"installations":{"zeta":2,"acme":1}}`)); err != nil {
				t.Fatal(err)
			}
			e.factory.Forget(c.ID)
			tt.act()
			var got connectionJSON
			e.call(http.MethodGet, Prefix+"/connections/"+c.ID, "", http.StatusOK, &got)
			if got.InstallURL != wantURL || strings.Join(got.Accounts, ",") != "acme,zeta" {
				t.Fatalf("after %s: install_url %q, accounts %v", tt.name, got.InstallURL, got.Accounts)
			}
			var list []connectionJSON
			e.call(http.MethodGet, Prefix+"/connections", "", http.StatusOK, &list)
			if list[0].InstallURL != wantURL {
				t.Fatalf("list: %+v", list[0])
			}
		})
	}

	// The state survives a restart: it is read from the table.
	var patched connectionJSON
	e.call(http.MethodPatch, Prefix+"/connections/"+c.ID, `{"name":"renamed"}`, http.StatusOK, &patched)
	if patched.InstallURL != wantURL {
		t.Fatalf("patch answer: %+v", patched)
	}
	// The same config again changes nothing; another App has another slug.
	e.call(http.MethodPatch, Prefix+"/connections/"+c.ID, `{"config":{"app_id":"12345"}}`, http.StatusOK, &patched)
	if patched.InstallURL != wantURL {
		t.Fatalf("an unchanged config dropped the state: %+v", patched)
	}
	e.call(http.MethodPatch, Prefix+"/connections/"+c.ID, `{"config":{"app_id":"999"}}`, http.StatusOK, &patched)
	if patched.InstallURL != "" || len(patched.Accounts) != 0 || patched.Config["app_id"] != "999" {
		t.Fatalf("state kept for another App: %+v", patched)
	}
}

func TestSetupInstallStepActionCarriesInstallURL(t *testing.T) {
	tests := []struct {
		name string
		slug string
		want *actionJSON
	}{
		{"slug known", "oak", &actionJSON{Kind: "install", Platform: "github", Label: "Install the App on GitHub", URL: "https://github.example/apps/oak/installations/new"}},
		{"slug unknown", "", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newFullEnv(t, envConfig{publicURL: "http://" + publicHost})
			e.app.setSlug(tt.slug)
			e.readyUntil(StepAccess)
			st := e.verifyStep(StepAccess)
			switch {
			case tt.want == nil && st.Action != nil:
				t.Fatalf("action = %+v, want none", st.Action)
			case tt.want != nil && (st.Action == nil || *st.Action != *tt.want):
				t.Fatalf("action = %+v, want %+v", st.Action, tt.want)
			}
			if tt.want != nil {
				b, _ := json.Marshal(st.Action)
				if string(b) != `{"kind":"install","platform":"github","label":"Install the App on GitHub","url":"https://github.example/apps/oak/installations/new"}` {
					t.Fatalf("action JSON = %s", b)
				}
			}
		})
	}
}

// A connection that cannot even be built shows why on the connections page,
// in words, and the stored key never appears.
func TestConnectionLastErrorFromBuildFailure(t *testing.T) {
	e := newEnv(t, config.AdminAuthNone, nil)
	c := e.createConnection("gh")
	if _, err := e.db.ExecContext(t.Context(), `UPDATE connections SET private_key = 'v1:AAAA' WHERE id = ?`, c.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.factory.ForConnection(t.Context(), c.ID); err == nil {
		t.Fatal("a key that does not open built a forge")
	}
	var got connectionJSON
	e.call(http.MethodGet, Prefix+"/connections/"+c.ID, "", http.StatusOK, &got)
	if !strings.Contains(got.LastError, "cannot be decrypted") || strings.Contains(got.LastError, "v1:") || strings.Contains(got.LastError, "forge:") {
		t.Fatalf("last_error = %q", got.LastError)
	}
}

func TestProbeModels(t *testing.T) {
	e := newFullEnv(t, envConfig{})
	stored := e.createEndpoint("good")
	base := e.model.BaseURL()
	type probeResp struct {
		Models []string `json:"models"`
	}
	body := func(m map[string]string) string { b, _ := json.Marshal(m); return string(b) }
	path := Prefix + "/llm-endpoints/probe-models"

	t.Run("typed key", func(t *testing.T) {
		var got probeResp
		e.call(http.MethodPost, path, body(map[string]string{"base_url": base + "/", "api_key": llmTestKey}), http.StatusOK, &got)
		if strings.Join(got.Models, ",") != "good,other" {
			t.Fatalf("models = %v", got.Models)
		}
	})
	t.Run("stored key of the endpoint", func(t *testing.T) {
		var got probeResp
		e.call(http.MethodPost, path, body(map[string]string{"base_url": base, "endpoint_id": stored.ID}), http.StatusOK, &got)
		if strings.Join(got.Models, ",") != "good,other" {
			t.Fatalf("models = %v", got.Models)
		}
	})
	t.Run("typed key wins over the stored one", func(t *testing.T) {
		code, raw := e.do(http.MethodPost, path, body(map[string]string{"base_url": base, "api_key": "wrong-key", "endpoint_id": stored.ID}), "")
		if code != http.StatusBadGateway || !strings.Contains(string(raw), "rejected the API key") {
			t.Fatalf("= %d %s", code, raw)
		}
	})

	failures := []struct {
		name string
		body map[string]string
		want int
		text string
	}{
		{"rejected key", map[string]string{"base_url": base, "api_key": "wrong-key-SECRETVALUE"}, http.StatusBadGateway, "rejected the API key"},
		{"no key at all", map[string]string{"base_url": base}, http.StatusBadGateway, "rejected the API key"},
		{"wrong path", map[string]string{"base_url": strings.TrimSuffix(base, "/v1"), "api_key": llmTestKey}, http.StatusBadGateway, "/v1"},
		{"unreachable", map[string]string{"base_url": "http://127.0.0.1:1/v1", "api_key": llmTestKey}, http.StatusBadGateway, "cannot be reached"},
		{"bad url", map[string]string{"base_url": "ftp://x"}, http.StatusUnprocessableEntity, "base_url"},
		{"missing url", map[string]string{"api_key": "k"}, http.StatusUnprocessableEntity, "base_url"},
		{"unknown endpoint", map[string]string{"base_url": base, "endpoint_id": "l_missing"}, http.StatusNotFound, "not found"},
	}
	for _, tt := range failures {
		t.Run(tt.name, func(t *testing.T) {
			code, raw := e.do(http.MethodPost, path, body(tt.body), "")
			if code != tt.want || !strings.Contains(string(raw), tt.text) {
				t.Fatalf("= %d %s, want %d containing %q", code, raw, tt.want, tt.text)
			}
			errCode(t, raw)
			for _, key := range []string{llmTestKey, "wrong-key-SECRETVALUE"} {
				if strings.Contains(string(raw), key) {
					t.Fatalf("error carries the key: %s", raw)
				}
			}
		})
	}

	t.Run("stored key that does not open", func(t *testing.T) {
		if _, err := e.db.ExecContext(t.Context(), `UPDATE llm_endpoints SET api_key = 'v1:AAAA' WHERE id = ?`, stored.ID); err != nil {
			t.Fatal(err)
		}
		code, raw := e.do(http.MethodPost, path, body(map[string]string{"base_url": base, "endpoint_id": stored.ID}), "")
		if code != http.StatusUnprocessableEntity || !strings.Contains(string(raw), "cannot be decrypted") || strings.Contains(string(raw), "v1:") {
			t.Fatalf("= %d %s", code, raw)
		}
	})

	// Creating an endpoint still names the model.
	code, raw := e.do(http.MethodPost, Prefix+"/llm-endpoints", body(map[string]string{"name": "x", "base_url": base}), "")
	if code != http.StatusUnprocessableEntity || !strings.Contains(string(raw), "default_model") {
		t.Fatalf("create without model = %d %s", code, raw)
	}
	for _, b := range e.bodies {
		if strings.Contains(b, llmTestKey) {
			t.Fatalf("a response carries the key: %s", b)
		}
	}
}

func TestProbeModelsIsAdminOnly(t *testing.T) {
	sm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/user/bob" {
			_, _ = w.Write([]byte(`{"name":"bob","roles":["Application_Provider"]}`))
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(sm.Close)
	e := newEnv(t, config.AdminAuthIntrospect, auth.NewIntrospector(sm.URL+"/api", sm.Client()))
	code, raw := e.do(http.MethodPost, Prefix+"/llm-endpoints/probe-models", `{"base_url":"http://x/v1"}`, jwt("bob"))
	if code != http.StatusForbidden {
		t.Fatalf("user = %d %s", code, raw)
	}
}

// With the real GitHub driver, every message about a field starts with the
// field's name, so the UI can show it there.
func TestConnectionValidationNamesTheField(t *testing.T) {
	db, err := store.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	box, err := store.NewSecretBox(bytes.Repeat([]byte{7}, store.SecretKeyLen))
	if err != nil {
		t.Fatal(err)
	}
	forges := forge.NewStore(db, box)
	factory := forge.NewFactory(forges, nil, nil, github.Driver)
	h := New(Options{DB: db, Forges: forges, Factory: factory, AuthMode: config.AdminAuthNone}).Handler()
	e := &testEnv{t: t, h: h, db: db, fake: forgetest.New("x"), forges: forges, factory: factory}

	rk, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	good := string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(rk)}))
	tests := []struct {
		name string
		body map[string]any
		want string
	}{
		{"key not a pem", map[string]any{"name": "a", "config": appID("42"), "secret": "not a key"}, "private_key: "},
		{"app id not numeric", map[string]any{"name": "a", "config": appID("Iv1.abc"), "secret": good}, "app_id: "},
		{"base url", map[string]any{"name": "a", "config": appID("42"), "base_url": "ftp://x", "secret": good}, "base_url: "},
		{"missing key", map[string]any{"name": "a", "config": appID("42")}, "private_key: "},
		{"missing app id", map[string]any{"name": "a", "secret": good}, "app_id: "},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b, _ := json.Marshal(tt.body)
			code, raw := e.do(http.MethodPost, Prefix+"/connections", string(b), "")
			var env struct {
				Error struct{ Message string } `json:"error"`
			}
			if err := json.Unmarshal(raw, &env); err != nil || code != http.StatusUnprocessableEntity || !strings.HasPrefix(env.Error.Message, tt.want) {
				t.Fatalf("= %d %s, want a message starting %q", code, raw, tt.want)
			}
			if strings.Contains(string(raw), "not a key") && tt.want == "private_key: " {
				t.Fatalf("message echoes the key: %s", raw)
			}
		})
	}
	// Patching with a new key goes through the same check.
	b, _ := json.Marshal(map[string]any{"name": "ok", "config": appID("42"), "secret": good})
	var c connectionJSON
	e.call(http.MethodPost, Prefix+"/connections", string(b), http.StatusCreated, &c)
	code, raw := e.do(http.MethodPatch, Prefix+"/connections/"+c.ID, `{"secret":"garbage"}`, "")
	if code != http.StatusUnprocessableEntity || !strings.Contains(string(raw), "private_key: ") {
		t.Fatalf("patch = %d %s", code, raw)
	}
}

func appID(id string) map[string]string { return map[string]string{"app_id": id} }
