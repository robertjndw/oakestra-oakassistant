package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/auth"
	"github.com/robertjndw/oakestra-oakassistant/internal/config"
	"github.com/robertjndw/oakestra-oakassistant/internal/features"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge/forgetest"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge/github"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
)

const testKey = "-----BEGIN RSA PRIVATE KEY-----\nSUPERSECRETKEYMATERIAL\n-----END RSA PRIVATE KEY-----\n"

// appDriver is the platform most api tests run against: GitHub's
// descriptor, Guide and wording around the in-memory Fake, with a fake
// Registrar and an Installer that learns the slug the way the GitHub
// adapter does, so the App-style flows run without a GitHub fake.
type appDriver struct {
	f *forgetest.Fake
	// slug is what the forge reports as its App's slug once Self,
	// Discover or VerifyConnection ran; "" reports none.
	slug atomic.Pointer[string]
}

var (
	_ forge.Registrar = (*appDriver)(nil)
	_ forge.Installer = (*appDriver)(nil)
	_ forge.Guide     = (*appDriver)(nil)
)

func (d *appDriver) setSlug(s string) { d.slug.Store(&s) }

func (d *appDriver) Platform() forge.Platform { return github.Driver.Platform() }

// Validate only checks the key's shape, so validation errors can be
// exercised; the fake itself accepts any key.
func (d *appDriver) Validate(_ forge.Connection, key []byte) error {
	if !bytes.Contains(key, []byte("BEGIN RSA PRIVATE KEY")) {
		return errors.New("private_key: not a PEM encoded RSA private key")
	}
	return nil
}

func (d *appDriver) New(_ forge.Connection, _ []byte, s forge.Settings) (forge.Forge, error) {
	return slugForge{Fake: d.f, d: d, update: s.UpdateState}, nil
}

type appState struct {
	Slug          string           `json:"slug,omitempty"`
	Installations map[string]int64 `json:"installations,omitempty"`
}

func readAppState(raw json.RawMessage) appState {
	var st appState
	_ = json.Unmarshal(raw, &st)
	return st
}

// InstallURL has the shape of the GitHub driver's, on a fixed host.
func (d *appDriver) InstallURL(c forge.Connection) string {
	if st := readAppState(c.State); st.Slug != "" {
		return "https://github.example/apps/" + st.Slug + "/installations/new"
	}
	return ""
}

func (d *appDriver) Accounts(c forge.Connection) []string {
	return slices.Sorted(maps.Keys(readAppState(c.State).Installations))
}

func (d *appDriver) RegistrationURL(base string, in forge.RegistrationInput) (string, error) {
	if in.Org == "bad org" {
		return "", errors.New("org must be a GitHub organization login")
	}
	return base + "/register?org=" + in.Org + "&name=" + in.Name + "&public=" + strconv.FormatBool(in.Public), nil
}

func (d *appDriver) StartRegistration(base string, in forge.RegistrationInput, redirect, state string) (forge.RegistrationForm, error) {
	if in.Org == "bad org" {
		return forge.RegistrationForm{}, errors.New("org must be a GitHub organization login")
	}
	return forge.RegistrationForm{URL: base + "/new?org=" + in.Org + "&state=" + state,
		Manifest: `{"name":"` + in.Name + `","public":` + strconv.FormatBool(in.Public) + `,"redirect_url":"` + redirect + `"}`}, nil
}

// CompleteRegistration: the code names the answer. "spent" is one the
// forge refuses, "down" a forge that cannot be reached, anything else an
// App whose id is the code.
func (d *appDriver) CompleteRegistration(_ context.Context, _ *http.Client, _, code string) (forge.Registered, error) {
	switch code {
	case "spent":
		return forge.Registered{}, fmt.Errorf("convert: %w", forge.ErrNotFound)
	case "down":
		return forge.Registered{}, errors.New("dial tcp: connection refused")
	}
	return forge.Registered{Config: map[string]string{"app_id": code}, State: json.RawMessage(`{"slug":"oak-` + code + `"}`),
		Name: "OakAssistant", Secret: []byte(testKey)}, nil
}

// githubGuide is the GitHub adapter's prose, which appDriver shows.
var githubGuide, _ = github.Driver.(forge.Guide)

func (d *appDriver) SetupText() forge.SetupText { return githubGuide.SetupText() }

func (d *appDriver) Hint(err error) string { return githubGuide.Hint(err) }

// slugForge reports the driver's slug the way the GitHub adapter does
// after it fetched the App's identity.
type slugForge struct {
	*forgetest.Fake
	d      *appDriver
	update func(context.Context, func(json.RawMessage) (json.RawMessage, error)) error
}

func (g slugForge) learn(ctx context.Context) {
	s := g.d.slug.Load()
	if s == nil || *s == "" || g.update == nil {
		return
	}
	_ = g.update(ctx, func(old json.RawMessage) (json.RawMessage, error) {
		st := readAppState(old)
		st.Slug = *s
		return json.Marshal(st)
	})
}

func (g slugForge) Self(ctx context.Context) (forge.User, error) {
	g.learn(ctx)
	return g.Fake.Self(ctx)
}

func (g slugForge) Discover(ctx context.Context) (forge.Discovery, error) {
	g.learn(ctx)
	return g.Fake.Discover(ctx)
}

func (g slugForge) VerifyConnection(ctx context.Context) ([]forge.Check, error) {
	g.learn(ctx)
	return g.Fake.VerifyConnection(ctx)
}

type testEnv struct {
	t       *testing.T
	h       http.Handler
	db      *store.DB
	fake    *forgetest.Fake
	app     *appDriver
	forges  *forge.Store
	factory *forge.Factory
	// bodies collects every response body, for the secrets check.
	bodies []string
}

func newEnv(t *testing.T, mode config.AdminAuthMode, in *auth.Introspector) *testEnv {
	t.Helper()
	return newEnvWith(t, mode, in, nil)
}

// newEnvWith is newEnv with a feature registry (features.Builtin when nil).
func newEnvWith(t *testing.T, mode config.AdminAuthMode, in *auth.Introspector, reg *features.Registry) *testEnv {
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
	fake := forgetest.New("oak-bot[bot]")
	forges := forge.NewStore(db, box)
	app := &appDriver{f: fake}
	factory := forge.NewFactory(forges, nil, nil, app)
	a := New(Options{DB: db, Forges: forges, Factory: factory, AuthMode: mode, Introspector: in, Features: reg})
	return &testEnv{t: t, h: a.Handler(), db: db, fake: fake, app: app, forges: forges, factory: factory}
}

func (e *testEnv) do(method, path, body, token string) (status int, raw []byte) {
	e.t.Helper()
	var rd io.Reader = http.NoBody
	if body != "" {
		rd = strings.NewReader(body)
	}
	req := httptest.NewRequestWithContext(e.t.Context(), method, path, rd)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	e.bodies = append(e.bodies, rec.Body.String())
	return rec.Code, rec.Body.Bytes()
}

// call is do in none mode that fails the test on an unexpected status and
// decodes the body into out.
func (e *testEnv) call(method, path, body string, want int, out any) {
	e.t.Helper()
	code, raw := e.do(method, path, body, "")
	if code != want {
		e.t.Fatalf("%s %s = %d, want %d: %s", method, path, code, want, raw)
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			e.t.Fatalf("%s %s: decode %s: %v", method, path, raw, err)
		}
	}
}

func errCode(t *testing.T, raw []byte) string {
	t.Helper()
	var env struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &env); err != nil || env.Error.Code == "" {
		t.Fatalf("not an error envelope: %s", raw)
	}
	return env.Error.Code
}

func (e *testEnv) createConnection(name string) connectionJSON {
	e.t.Helper()
	body, _ := json.Marshal(map[string]any{"kind": "github", "name": name, "config": map[string]string{"app_id": "12345"}, "secret": testKey})
	var c connectionJSON
	e.call(http.MethodPost, Prefix+"/connections", string(body), http.StatusCreated, &c)
	return c
}

func (e *testEnv) createRepo(connID, fullName string) repositoryJSON {
	e.t.Helper()
	var r repositoryJSON
	e.call(http.MethodPost, Prefix+"/repositories", `{"connection_id":"`+connID+`","full_name":"`+fullName+`"}`, http.StatusCreated, &r)
	return r
}

func TestMeAndFeatures(t *testing.T) {
	e := newEnv(t, config.AdminAuthNone, nil)
	var me meJSON
	e.call(http.MethodGet, Prefix+"/me", "", http.StatusOK, &me)
	if me.Username != "dev" || !me.Admin {
		t.Fatalf("me = %+v", me)
	}
	var fs []struct {
		ID          string   `json:"id"`
		Label       string   `json:"label"`
		Description string   `json:"description"`
		Modes       []string `json:"modes"`
		Steps       int      `json:"default_max_steps"`
	}
	e.call(http.MethodGet, Prefix+"/features", "", http.StatusOK, &fs)
	if len(fs) != 4 || fs[0].ID != "pr_review" || fs[0].Label == "" || strings.Join(fs[0].Modes, ",") != "off,suggest,apply" {
		t.Fatalf("features = %+v", fs)
	}
	for _, f := range fs {
		// fix_issue's steps depend on the phase; the list shows its kit's
		// default, which its own tests pin.
		if want, ok := map[string]int{"pr_review": 80, "issue_triage": 25, "bug_enrichment": 60}[f.ID]; ok && f.Steps != want {
			t.Errorf("%s default_max_steps = %d, want %d", f.ID, f.Steps, want)
		}
	}
}

func jwt(sub string) string {
	p, _ := json.Marshal(map[string]any{"sub": sub})
	enc := base64.RawURLEncoding.EncodeToString
	return enc([]byte(`{"alg":"none"}`)) + "." + enc(p) + ".sig"
}

func TestAuth(t *testing.T) {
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
	e := newEnv(t, config.AdminAuthIntrospect, auth.NewIntrospector(sm.URL+"/api", sm.Client()))

	conn := `{"name":"gh","config":{"app_id":"1"},"secret":` + mustJSON(testKey) + `}`
	tests := []struct {
		name, method, path, body, token string
		want                            int
	}{
		{"no token", http.MethodGet, Prefix + "/me", "", "", http.StatusUnauthorized},
		{"bad token", http.MethodGet, Prefix + "/me", "", jwt("mallory"), http.StatusUnauthorized},
		{"user reads me", http.MethodGet, Prefix + "/me", "", jwt("bob"), http.StatusOK},
		{"user reads connections", http.MethodGet, Prefix + "/connections", "", jwt("bob"), http.StatusOK},
		{"user reads repositories", http.MethodGet, Prefix + "/repositories", "", jwt("bob"), http.StatusOK},
		{"user creates connection", http.MethodPost, Prefix + "/connections", conn, jwt("bob"), http.StatusForbidden},
		{"user reads platforms", http.MethodGet, Prefix + "/platforms", "", jwt("bob"), http.StatusOK},
		{"user asks for a registration url", http.MethodGet, Prefix + "/connections/registration-url", "", jwt("bob"), http.StatusForbidden},
		{"user starts a registration", http.MethodPost, Prefix + "/connections/registration", `{"redirect_url":"https://dash.example/setup"}`, jwt("bob"), http.StatusForbidden},
		{"user completes a registration", http.MethodPost, Prefix + "/connections/registration/complete", `{"code":"1","state":"x"}`, jwt("bob"), http.StatusForbidden},
		{"user syncs", http.MethodPost, Prefix + "/connections/c_x/sync", "", jwt("bob"), http.StatusForbidden},
		{"user deletes repository", http.MethodDelete, Prefix + "/repositories/r_x", "", jwt("bob"), http.StatusForbidden},
		{"user lists a repository's labels", http.MethodGet, Prefix + "/repositories/r_x/labels", "", jwt("bob"), http.StatusForbidden},
		{"admin creates connection", http.MethodPost, Prefix + "/connections", conn, jwt("alice"), http.StatusCreated},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, raw := e.do(tt.method, tt.path, tt.body, tt.token)
			if code != tt.want {
				t.Fatalf("status = %d, want %d: %s", code, tt.want, raw)
			}
			if code >= 400 {
				errCode(t, raw)
			}
		})
	}
	var me meJSON
	_, raw := e.do(http.MethodGet, Prefix+"/me", "", jwt("bob"))
	if err := json.Unmarshal(raw, &me); err != nil || me.Username != "bob" || me.Admin {
		t.Fatalf("me = %s", raw)
	}
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestNotFound(t *testing.T) {
	e := newEnv(t, config.AdminAuthNone, nil)
	for _, p := range []string{"/nope", Prefix + "/connections/c_missing", Prefix + "/repositories/r_missing"} {
		code, raw := e.do(http.MethodGet, p, "", "")
		if code != http.StatusNotFound || errCode(t, raw) != "not_found" {
			t.Errorf("GET %s = %d %s", p, code, raw)
		}
	}
	if code, raw := e.do(http.MethodPut, Prefix+"/me", "", ""); code != http.StatusNotFound {
		t.Errorf("wrong method = %d %s", code, raw)
	}
}
