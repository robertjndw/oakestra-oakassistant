package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/config"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge/forgetest"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge/github"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
)

// newPlatformsEnv serves two platforms: the App-style one of newEnv under
// GitHub's kind and the Fake's token-style driver, which has no config
// fields, a one-line secret, no handle and none of the optional
// interfaces.
func newPlatformsEnv(t *testing.T) *testEnv {
	t.Helper()
	db, err := store.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	box, err := store.NewSecretBox(bytes.Repeat([]byte{7}, store.SecretKeyLen))
	if err != nil {
		t.Fatal(err)
	}
	fake := forgetest.New("oak-bot")
	forges := forge.NewStore(db, box)
	app := &appDriver{f: fake}
	factory := forge.NewFactory(forges, nil, nil, forgetest.Driver(fake), app)
	h := New(Options{DB: db, Forges: forges, Factory: factory, AuthMode: config.AdminAuthNone}).Handler()
	return &testEnv{t: t, h: h, db: db, fake: fake, app: app, forges: forges, factory: factory}
}

func TestPlatforms(t *testing.T) {
	e := newPlatformsEnv(t)
	_, raw := e.do(http.MethodGet, Prefix+"/platforms", "", "")
	// Every member of the contract is present, also when it is empty or
	// false.
	var members []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &members); err != nil || len(members) != 2 {
		t.Fatalf("platforms = %s (%v)", raw, err)
	}
	for _, p := range members {
		for _, k := range []string{"kind", "name", "identity", "default_base_url", "base_url_help", "fields", "secret", "handle", "registration"} {
			if _, ok := p[k]; !ok {
				t.Fatalf("a platform misses %s: %s", k, raw)
			}
		}
		var sec map[string]json.RawMessage
		if err := json.Unmarshal(p["secret"], &sec); err != nil {
			t.Fatal(err)
		}
		for _, k := range []string{"key", "label", "help", "required", "max_len", "multiline"} {
			if _, ok := sec[k]; !ok {
				t.Fatalf("a secret misses %s: %s", k, raw)
			}
		}
	}
	if !strings.Contains(string(raw), `"fields":[]`) {
		t.Fatalf("a platform without fields does not list an empty array: %s", raw)
	}

	var ps []platformJSON
	if err := json.Unmarshal(raw, &ps); err != nil {
		t.Fatal(err)
	}
	// Sorted by kind.
	tok, gh := ps[0], ps[1]
	if tok.Kind != forgetest.Kind || gh.Kind != github.Kind {
		t.Fatalf("order = %s, %s", tok.Kind, gh.Kind)
	}
	if len(tok.Fields) != 0 || tok.Registration || tok.Handle || tok.Secret.Multiline || tok.Secret.Key != "token" || !tok.Secret.Required {
		t.Fatalf("token platform = %+v", tok)
	}
	if len(gh.Fields) != 1 || gh.Fields[0].Key != "app_id" || gh.Fields[0].MaxLen != 100 || !gh.Fields[0].Required ||
		!gh.Registration || !gh.Handle || gh.DefaultBaseURL != github.DefaultBaseURL || gh.Name != "GitHub" ||
		gh.Identity != "GitHub App" || gh.Secret.Key != "private_key" || !gh.Secret.Multiline || gh.Secret.MaxLen != 64<<10 {
		t.Fatalf("github platform = %+v", gh)
	}
}

// A token-style platform needs no GitHub field: a connection of that kind
// is created, listed, patched and verified through the neutral routes.
func TestTokenPlatformConnection(t *testing.T) {
	e := newPlatformsEnv(t)

	// With several platforms the kind is required.
	code, raw := e.do(http.MethodPost, Prefix+"/connections", `{"name":"x","secret":"tok"}`, "")
	if code != http.StatusUnprocessableEntity || !strings.Contains(string(raw), `"message":"kind: `) {
		t.Fatalf("no kind = %d %s", code, raw)
	}
	refusals := []struct{ name, body, field string }{
		{"missing token", `{"kind":"fake","name":"x"}`, "token: "},
		{"token on two lines", `{"kind":"fake","name":"x","secret":"a\nb c"}`, "token: "},
		{"github field", `{"kind":"fake","name":"x","config":{"app_id":"1"},"secret":"tok"}`, "app_id: "},
		{"handle", `{"kind":"fake","name":"x","secret":"tok","handle":"oak"}`, "handle: "},
	}
	for _, tt := range refusals {
		t.Run(tt.name, func(t *testing.T) {
			code, raw := e.do(http.MethodPost, Prefix+"/connections", tt.body, "")
			if code != http.StatusUnprocessableEntity || !strings.Contains(string(raw), `"message":"`+tt.field) {
				t.Fatalf("= %d %s, want a message starting %q", code, raw, tt.field)
			}
		})
	}

	var c connectionJSON
	e.call(http.MethodPost, Prefix+"/connections", `{"kind":"fake","name":"tokens","secret":" tok-SECRET "}`, http.StatusCreated, &c)
	if c.Kind != forgetest.Kind || c.BaseURL != "https://forge.example/api" || !c.HasSecret || len(c.Config) != 0 ||
		c.InstallURL != "" || c.Accounts == nil || len(c.Accounts) != 0 || c.Handle != "" {
		t.Fatalf("created = %+v", c)
	}
	// A GitHub connection lives beside it.
	gh := e.createConnection("gh")
	if gh.Kind != github.Kind {
		t.Fatalf("github connection = %+v", gh)
	}

	var list []connectionJSON
	e.call(http.MethodGet, Prefix+"/connections", "", http.StatusOK, &list)
	kinds := map[forge.Kind]string{}
	for _, l := range list {
		kinds[l.Kind] = l.ID
	}
	if len(list) != 2 || kinds[forgetest.Kind] != c.ID || kinds[github.Kind] != gh.ID {
		t.Fatalf("list = %+v", list)
	}

	e.call(http.MethodPatch, Prefix+"/connections/"+c.ID, `{"name":"renamed","base_url":"https://forge.example/api/v2"}`, http.StatusOK, &c)
	if c.Name != "renamed" || c.BaseURL != "https://forge.example/api/v2" || !c.HasSecret {
		t.Fatalf("patched = %+v", c)
	}
	code, raw = e.do(http.MethodPatch, Prefix+"/connections/"+c.ID, `{"base_url":"https://elsewhere.example/api"}`, "")
	if code != http.StatusUnprocessableEntity || !strings.Contains(string(raw), `"message":"token: `) {
		t.Fatalf("moving the token to another host = %d %s", code, raw)
	}
	e.call(http.MethodPatch, Prefix+"/connections/"+c.ID, `{"base_url":"https://elsewhere.example/api","secret":"tok2"}`, http.StatusOK, &c)

	var checks checksJSON
	e.call(http.MethodPost, Prefix+"/connections/"+c.ID+"/verify", "", http.StatusOK, &checks)
	if len(checks.Checks) != 3 || !checks.Checks[0].OK {
		t.Fatalf("checks = %+v", checks.Checks)
	}
	for _, b := range e.bodies {
		if strings.Contains(b, "tok-SECRET") || strings.Contains(b, "tok2") {
			t.Fatalf("a response carries the token: %s", b)
		}
	}
}
