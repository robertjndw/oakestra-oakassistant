package github

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge/forgetest"
)

func TestAppManifest(t *testing.T) {
	const redirect = "https://dash.example/addons/oas/setup"
	const state = "abcdefghijklmnop0123"
	reg, err := AppManifest("https://ghe.example.com/api/v3", "acme", "", true, redirect, state)
	if err != nil {
		t.Fatal(err)
	}
	if want := "https://ghe.example.com/organizations/acme/settings/apps/new?state=" + state; reg.URL != want {
		t.Errorf("URL = %q, want %q", reg.URL, want)
	}
	var m struct {
		Name           string `json:"name"`
		URL            string `json:"url"`
		RedirectURL    string `json:"redirect_url"`
		Public         bool   `json:"public"`
		HookAttributes struct {
			URL    string `json:"url"`
			Active *bool  `json:"active"`
		} `json:"hook_attributes"`
		DefaultPermissions map[string]string `json:"default_permissions"`
		DefaultEvents      []string          `json:"default_events"`
	}
	if err := json.Unmarshal([]byte(reg.Manifest), &m); err != nil {
		t.Fatal(err)
	}
	if m.Name != "acme-oakassistant" || m.URL == "" || m.RedirectURL != redirect || !m.Public {
		t.Errorf("manifest = %s", reg.Manifest)
	}
	if m.HookAttributes.Active == nil || *m.HookAttributes.Active || m.HookAttributes.URL == "" || m.DefaultEvents == nil || len(m.DefaultEvents) != 0 {
		t.Errorf("the webhook is not switched off: %s", reg.Manifest)
	}
	if len(m.DefaultPermissions) != len(required) {
		t.Errorf("permissions = %v", m.DefaultPermissions)
	}
	for _, r := range required {
		if m.DefaultPermissions[r.name] != r.level {
			t.Errorf("permission %s = %q, want %q", r.name, m.DefaultPermissions[r.name], r.level)
		}
	}

	if reg, err = AppManifest("", "", " Acme Review Bot ", false, redirect, state); err != nil || !strings.Contains(reg.Manifest, `"name":"Acme Review Bot"`) || !strings.HasPrefix(reg.URL, "https://github.com/settings/apps/new?state=") ||
		!strings.Contains(reg.Manifest, `"public":false`) {
		t.Errorf("github.com registration = %+v, %v", reg, err)
	}

	for _, tt := range []struct{ name, base, org, app, redirect, state string }{
		{"org", "", "acme/../x", "", redirect, state},
		{"base", "ftp://x", "", "", redirect, state},
		{"long name", "", "", strings.Repeat("n", 35), redirect, state},
		{"name with a line break", "", "", "oak\nassistant", redirect, state},
		{"redirect scheme", "", "", "", "javascript:alert(1)", state},
		{"redirect query", "", "", "", redirect + "?a=b", state},
		{"redirect fragment", "", "", "", redirect + "#x", state},
		{"redirect credentials", "", "", "", "https://u:p@dash.example/", state},
		{"short state", "", "", "", redirect, "abc"},
		{"state with query characters", "", "", "", redirect, "abcdefghijklmnop&x=y"},
	} {
		if _, err := AppManifest(tt.base, tt.org, tt.app, false, tt.redirect, tt.state); err == nil {
			t.Errorf("%s: accepted", tt.name)
		}
	}
}

func TestAppName(t *testing.T) {
	for _, tt := range []struct{ org, name, want string }{
		{"", "", "OakAssistant"},
		{"acme", "", "acme-oakassistant"},
		{" acme ", "  ", "acme-oakassistant"},
		{"acme", "Acme Bot", "Acme Bot"},
		// 39 characters, GitHub's longest login: cut so the name is 34.
		{strings.Repeat("a", 39), "", strings.Repeat("a", 21) + "-oakassistant"},
		// A cut that ends on a hyphen does not double it.
		{strings.Repeat("a", 20) + "-bcdef", "", strings.Repeat("a", 20) + "-oakassistant"},
		{"", strings.Repeat("n", 34), strings.Repeat("n", 34)},
	} {
		got, err := AppName(tt.org, tt.name)
		if err != nil || got != tt.want {
			t.Errorf("AppName(%q, %q) = %q, %v, want %q", tt.org, tt.name, got, err, tt.want)
		}
	}
	if _, err := AppName("", strings.Repeat("n", 35)); err == nil || !strings.HasPrefix(err.Error(), "name: ") {
		t.Errorf("a name over the limit: err = %v", err)
	}
}

func TestConvertManifest(t *testing.T) {
	g := forgetest.NewGitHub()
	g.Name = "OakAssistant"
	var seen []*http.Request
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r)
		g.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)

	code := g.ManifestCode()
	app, err := ConvertManifest(t.Context(), nil, srv.URL+"/", code)
	if err != nil {
		t.Fatal(err)
	}
	if app.AppID != "42" || app.Slug != "oak" || app.Name != "OakAssistant" || string(app.PrivateKey) != strings.TrimSpace(string(g.PrivateKeyPEM())) {
		t.Fatalf("app = %+v", app)
	}
	if r := seen[0]; r.Method != http.MethodPost || r.URL.Path != "/app-manifests/"+code+"/conversions" || r.Header.Get("Authorization") != "" {
		t.Fatalf("request = %s %s (authorization %q)", r.Method, r.URL.Path, r.Header.Get("Authorization"))
	}
	// What comes back is a connection that works.
	c, err := New(conn(srv.URL, app.AppID, driverState{}), app.PrivateKey, forge.Settings{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Self(t.Context()); err != nil {
		t.Fatalf("the converted App cannot sign in: %v", err)
	}

	// GitHub takes a code once.
	if _, err := ConvertManifest(t.Context(), nil, srv.URL, code); !errors.Is(err, forge.ErrNotFound) {
		t.Fatalf("second conversion err = %v, want ErrNotFound", err)
	}
	// A code that could leave the route's path never reaches GitHub.
	before := len(seen)
	for _, bad := range []string{"", "../app", "a/b", "a?b", strings.Repeat("x", 201)} {
		if _, err := ConvertManifest(t.Context(), nil, srv.URL, bad); !errors.Is(err, forge.ErrNotFound) {
			t.Errorf("code %q err = %v, want ErrNotFound", bad, err)
		}
	}
	if len(seen) != before {
		t.Fatalf("%d requests for codes that are no codes", len(seen)-before)
	}
}

func TestConvertManifestErrors(t *testing.T) {
	const code = "secretcode123"
	status, body := http.StatusCreated, `{"id":7,"slug":"x","pem":""}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	if _, err := ConvertManifest(t.Context(), nil, srv.URL, code); err == nil || strings.Contains(err.Error(), code) {
		t.Fatalf("an answer without a key: err = %v", err)
	}
	status, body = http.StatusUnprocessableEntity, `{"message":"leaked detail"}`
	if _, err := ConvertManifest(t.Context(), nil, srv.URL, code); !errors.Is(err, forge.ErrNotFound) || strings.Contains(err.Error(), "leaked") {
		t.Fatalf("422: err = %v", err)
	}
	status = http.StatusBadGateway
	if _, err := ConvertManifest(t.Context(), nil, srv.URL, code); !errors.Is(err, forge.ErrUnavailable) || errors.Is(err, forge.ErrNotFound) {
		t.Fatalf("502: err = %v", err)
	}
	// A transport error names the route, not the URL with the code in it.
	srv.Close()
	_, err := ConvertManifest(t.Context(), nil, srv.URL, code)
	if err == nil || strings.Contains(err.Error(), code) {
		t.Fatalf("unreachable: err = %v", err)
	}
	if _, ok := errors.AsType[*url.Error](err); ok {
		t.Fatalf("the URL error is passed on: %v", err)
	}
}

// CompleteRegistration turns the converted App into a connection's config,
// state and secret, so the install link works before the first call.
func TestCompleteRegistration(t *testing.T) {
	g := forgetest.NewGitHub()
	g.Name = "OakAssistant"
	srv := httptest.NewServer(g)
	t.Cleanup(srv.Close)
	reg, ok := Driver.(forge.Registrar)
	if !ok {
		t.Fatal("the GitHub driver is no Registrar")
	}
	got, err := reg.CompleteRegistration(t.Context(), nil, srv.URL, g.ManifestCode())
	if err != nil {
		t.Fatal(err)
	}
	if got.Config["app_id"] != "42" || got.Name != "OakAssistant" || len(got.Secret) == 0 || parseState(got.State).Slug != "oak" {
		t.Fatalf("registered = %+v (state %s)", got, got.State)
	}
	c := forge.Connection{BaseURL: "https://api.github.com", Config: got.Config, State: got.State}
	if err := Driver.Validate(c, got.Secret); err != nil {
		t.Fatalf("the registered App does not validate: %v", err)
	}
	if u := (driver{}).InstallURL(c); u != "https://github.com/apps/oak/installations/new" {
		t.Fatalf("install url = %q", u)
	}
	if _, err := reg.CompleteRegistration(t.Context(), nil, srv.URL, "spent-code"); !errors.Is(err, forge.ErrNotFound) {
		t.Fatalf("a code GitHub refuses = %v, want ErrNotFound", err)
	}
}

func TestPlatformAndAccounts(t *testing.T) {
	p := Driver.Platform()
	if p.Kind != Kind || p.DefaultBaseURL != DefaultBaseURL || len(p.Fields) != 1 || p.Fields[0].Key != "app_id" ||
		p.Secret.Key != "private_key" || !p.Secret.Multiline || !p.Handle {
		t.Fatalf("platform = %+v", p)
	}
	tests := []struct {
		name  string
		state string
		want  []string
	}{
		{"none", `{}`, []string{}},
		{"sorted", `{"installations":{"zeta":2,"acme":1}}`, []string{"acme", "zeta"}},
		{"unreadable", `[]`, []string{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := (driver{}).Accounts(forge.Connection{State: []byte(tt.state)})
			if strings.Join(got, ",") != strings.Join(tt.want, ",") {
				t.Fatalf("accounts = %v, want %v", got, tt.want)
			}
		})
	}
}
