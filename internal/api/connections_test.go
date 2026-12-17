package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/config"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge/github"
)

func TestConnectionCRUD(t *testing.T) {
	e := newEnv(t, config.AdminAuthNone, nil)
	c := e.createConnection("github")
	if c.ID == "" || c.Kind != github.Kind || c.BaseURL != github.DefaultBaseURL || c.Config["app_id"] != "12345" ||
		!c.HasSecret || c.Accounts == nil || c.CreatedAt == 0 {
		t.Fatalf("created = %+v", c)
	}

	var list []connectionJSON
	e.call(http.MethodGet, Prefix+"/connections", "", http.StatusOK, &list)
	if len(list) != 1 || list[0].ID != c.ID {
		t.Fatalf("list = %+v", list)
	}

	var got connectionJSON
	// Another host needs the key again (TestStoredSecretsStayWithTheirHost).
	e.call(http.MethodPatch, Prefix+"/connections/"+c.ID, `{"name":"ghe","base_url":"https://ghe.example/api/v3/","secret":`+mustJSON(testKey)+`}`, http.StatusOK, &got)
	if got.Name != "ghe" || got.BaseURL != "https://ghe.example/api/v3" || got.Config["app_id"] != "12345" || !got.HasSecret {
		t.Fatalf("patched = %+v", got)
	}

	e.createConnection("other")
	code, raw := e.do(http.MethodPatch, Prefix+"/connections/"+c.ID, `{"name":"other"}`, "")
	if code != http.StatusConflict || errCode(t, raw) != "conflict" {
		t.Fatalf("rename to a taken name = %d %s", code, raw)
	}

	e.createRepo(c.ID, "o/r")
	if code, raw := e.do(http.MethodDelete, Prefix+"/connections/"+c.ID, "", ""); code != http.StatusConflict {
		t.Fatalf("delete with repositories = %d %s", code, raw)
	}
	var repos []repositoryJSON
	e.call(http.MethodGet, Prefix+"/repositories", "", http.StatusOK, &repos)
	e.call(http.MethodDelete, Prefix+"/repositories/"+repos[0].ID, "", http.StatusNoContent, nil)
	e.call(http.MethodDelete, Prefix+"/connections/"+c.ID, "", http.StatusNoContent, nil)
	e.call(http.MethodGet, Prefix+"/connections/"+c.ID, "", http.StatusNotFound, nil)
}

func TestConnectionHandle(t *testing.T) {
	e := newEnv(t, config.AdminAuthNone, nil)
	var c connectionJSON
	e.call(http.MethodPost, Prefix+"/connections", `{"name":"gh","config":{"app_id":"1"},"secret":`+mustJSON(testKey)+`,"handle":" @OakAssistant "}`, http.StatusCreated, &c)
	if c.Handle != "OakAssistant" {
		t.Fatalf("handle = %q", c.Handle)
	}
	// Changing only the handle needs no key and keeps the App.
	e.call(http.MethodPatch, Prefix+"/connections/"+c.ID, `{"handle":"acme-oak"}`, http.StatusOK, &c)
	if c.Handle != "acme-oak" || c.Config["app_id"] != "1" || !c.HasSecret {
		t.Fatalf("patched = %+v", c)
	}
	e.call(http.MethodPatch, Prefix+"/connections/"+c.ID, `{"name":"renamed"}`, http.StatusOK, &c)
	if c.Handle != "acme-oak" {
		t.Fatalf("a rename dropped the handle: %+v", c)
	}
	e.call(http.MethodPatch, Prefix+"/connections/"+c.ID, `{"handle":""}`, http.StatusOK, &c)
	if c.Handle != "" {
		t.Fatalf("handle not cleared: %+v", c)
	}
	for _, bad := range []string{"two people", "@a @b", "-dash", strings.Repeat("a", 101)} {
		code, raw := e.do(http.MethodPatch, Prefix+"/connections/"+c.ID, `{"handle":`+mustJSON(bad)+`}`, "")
		if code != http.StatusUnprocessableEntity || !strings.Contains(string(raw), "handle: ") {
			t.Errorf("handle %q = %d %s", bad, code, raw)
		}
	}
}

func TestConnectionValidation(t *testing.T) {
	e := newEnv(t, config.AdminAuthNone, nil)
	e.createConnection("taken")
	key := mustJSON(testKey)
	tests := []struct {
		name, body string
		want       int
		code       string
		field      string
	}{
		{"missing name", `{"config":{"app_id":"1"},"secret":` + key + `}`, 422, "unprocessable", "name: "},
		{"long name", `{"name":"` + strings.Repeat("n", 101) + `","config":{"app_id":"1"},"secret":` + key + `}`, 422, "unprocessable", "name: "},
		{"template in name", `{"name":"a{{b","config":{"app_id":"1"},"secret":` + key + `}`, 422, "unprocessable", "name: "},
		{"unknown kind", `{"name":"a","kind":"gitlab","config":{"app_id":"1"},"secret":` + key + `}`, 422, "unprocessable", "kind: "},
		{"bad base url", `{"name":"a","base_url":"ftp://x","config":{"app_id":"1"},"secret":` + key + `}`, 422, "unprocessable", "base_url: "},
		{"missing app id", `{"name":"a","secret":` + key + `}`, 422, "unprocessable", "app_id: "},
		{"long app id", `{"name":"a","config":{"app_id":"` + strings.Repeat("1", 101) + `"},"secret":` + key + `}`, 422, "unprocessable", "app_id: "},
		{"unknown config key", `{"name":"a","config":{"app_id":"1","token":"x"},"secret":` + key + `}`, 422, "unprocessable", "token: "},
		{"missing key", `{"name":"a","config":{"app_id":"1"}}`, 422, "unprocessable", "private_key: "},
		{"key the driver rejects", `{"name":"a","config":{"app_id":"1"},"secret":"not a key"}`, 422, "unprocessable", "private_key: "},
		{"old field names", `{"name":"a","app_id":"1","private_key":` + key + `}`, 400, "bad_request", ""},
		{"duplicate name", `{"name":"taken","config":{"app_id":"1"},"secret":` + key + `}`, 409, "conflict", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, raw := e.do(http.MethodPost, Prefix+"/connections", tt.body, "")
			if code != tt.want || errCode(t, raw) != tt.code {
				t.Fatalf("= %d %s, want %d %s", code, raw, tt.want, tt.code)
			}
			if tt.field != "" && !strings.Contains(string(raw), `"message":"`+tt.field) {
				t.Fatalf("error does not start with %q: %s", tt.field, raw)
			}
		})
	}
	// A patched key goes through the driver too.
	c := e.createConnection("valid")
	if code, raw := e.do(http.MethodPatch, Prefix+"/connections/"+c.ID, `{"secret":"garbage"}`, ""); code != 422 {
		t.Fatalf("patch with a bad key = %d %s", code, raw)
	}
	if code, raw := e.do(http.MethodPatch, Prefix+"/connections/"+c.ID, `{"name":"  "}`, ""); code != 422 {
		t.Fatalf("patch with an empty name = %d %s", code, raw)
	}
}

func TestConnectionSync(t *testing.T) {
	e := newEnv(t, config.AdminAuthNone, nil)
	c := e.createConnection("gh")
	e.fake.AddRepo(forge.Repo{Owner: "oakestra", Name: "oakestra"})
	e.fake.AddRepo(forge.Repo{Owner: "oakestra", Name: "dashboard"})
	added := e.createRepo(c.ID, "oakestra/oakestra")

	var got syncJSON
	e.call(http.MethodPost, Prefix+"/connections/"+c.ID+"/sync", "", http.StatusOK, &got)
	if strings.Join(got.Accounts, ",") != "oakestra" || len(got.Repositories) != 2 {
		t.Fatalf("sync = %+v", got)
	}
	want := []syncRepoJSON{{FullName: "oakestra/dashboard"}, {FullName: "oakestra/oakestra", Added: true, RepositoryID: added.ID}}
	for i, w := range want {
		if got.Repositories[i] != w {
			t.Errorf("repositories[%d] = %+v, want %+v", i, got.Repositories[i], w)
		}
	}

	// A forge failure is translated, never passed through, and shows up as
	// the connection's last error until the next success.
	e.fake.FailNext("Discover", &forge.RateLimitError{})
	code, raw := e.do(http.MethodPost, Prefix+"/connections/"+c.ID+"/sync", "", "")
	if code != http.StatusServiceUnavailable || errCode(t, raw) != "unavailable" {
		t.Fatalf("rate limited sync = %d %s", code, raw)
	}
	e.fake.FailNext("Discover", forge.ErrUnauthorized)
	code, raw = e.do(http.MethodPost, Prefix+"/connections/"+c.ID+"/sync", "", "")
	// The hint comes from the platform's Guide.
	if code != http.StatusBadGateway || !strings.Contains(string(raw), "Developer settings") || strings.Contains(string(raw), "forge:") {
		t.Fatalf("unauthorized sync = %d %s", code, raw)
	}
	var cj connectionJSON
	e.call(http.MethodGet, Prefix+"/connections/"+c.ID, "", http.StatusOK, &cj)
	if !strings.Contains(cj.LastError, "rejected") {
		t.Fatalf("last_error = %q", cj.LastError)
	}
	e.call(http.MethodPost, Prefix+"/connections/"+c.ID+"/sync", "", http.StatusOK, nil)
	var after connectionJSON
	e.call(http.MethodGet, Prefix+"/connections/"+c.ID, "", http.StatusOK, &after)
	if after.LastError != "" {
		t.Fatalf("last_error after success = %q", after.LastError)
	}
	e.call(http.MethodPost, Prefix+"/connections/c_missing/sync", "", http.StatusNotFound, nil)
}

func TestConnectionVerify(t *testing.T) {
	e := newEnv(t, config.AdminAuthNone, nil)
	c := e.createConnection("gh")
	path := Prefix + "/connections/" + c.ID + "/verify"

	var got checksJSON
	e.call(http.MethodPost, path, "", http.StatusOK, &got)
	if len(got.Checks) != 3 {
		t.Fatalf("checks = %+v", got.Checks)
	}
	for _, ch := range got.Checks {
		if !ch.OK || ch.Message == "" {
			t.Errorf("passing check = %+v", ch)
		}
	}

	e.fake.FailCheck(forge.CheckPermissions, "The App cannot write issues.", "Settings > Developer settings > GitHub Apps > your app > Permissions")
	e.call(http.MethodPost, path, "", http.StatusOK, &got)
	if got.Checks[1].ID != forge.CheckPermissions || got.Checks[1].OK || got.Checks[1].Hint == "" || !got.Checks[0].OK {
		t.Fatalf("checks = %+v", got.Checks)
	}
	var cj connectionJSON
	e.call(http.MethodGet, Prefix+"/connections/"+c.ID, "", http.StatusOK, &cj)
	if cj.LastError != "The App cannot write issues." {
		t.Fatalf("last_error = %q", cj.LastError)
	}

	// A key the secret box cannot open (OAS_SECRET_KEY changed) fails the
	// credentials check instead of the request.
	if _, err := e.db.ExecContext(t.Context(), `UPDATE connections SET private_key = 'v1:AAAA', updated_at = updated_at + 1 WHERE id = ?`, c.ID); err != nil {
		t.Fatal(err)
	}
	e.call(http.MethodPost, path, "", http.StatusOK, &got)
	if len(got.Checks) != 3 || got.Checks[0].ID != forge.CheckCredentials || got.Checks[0].OK ||
		!strings.Contains(got.Checks[0].Message, "OAS_SECRET_KEY") || got.Checks[1].OK {
		t.Fatalf("checks with an unreadable key = %+v", got.Checks)
	}
}

func TestRegistrationURL(t *testing.T) {
	e := newEnv(t, config.AdminAuthNone, nil)
	tests := []struct {
		query string
		want  int
		url   string
	}{
		{"", 200, github.DefaultBaseURL + "/register?org=&name=&public=false"},
		{"?kind=github&org=oakestra", 200, github.DefaultBaseURL + "/register?org=oakestra&name=&public=false"},
		{"?public=true&name=%20acme-bot%20", 200, github.DefaultBaseURL + "/register?org=&name=acme-bot&public=true"},
		{"?org=oakestra&base_url=https://ghe.example/api/v3/", 200, "https://ghe.example/api/v3/register?org=oakestra&name=&public=false"},
		{"?base_url=ftp://x", 422, ""},
		{"?public=maybe", 422, ""},
		{"?org=bad%20org", 422, ""},
	}
	for _, tt := range tests {
		t.Run(tt.query, func(t *testing.T) {
			code, raw := e.do(http.MethodGet, Prefix+"/connections/registration-url"+tt.query, "", "")
			if code != tt.want {
				t.Fatalf("= %d %s", code, raw)
			}
			if tt.want != 200 {
				return
			}
			var out map[string]string
			if err := json.Unmarshal(raw, &out); err != nil || out["url"] != tt.url {
				t.Fatalf("body = %s, want url %s", raw, tt.url)
			}
		})
	}
}

// Every response that describes a connection, including the ones that
// touch the forge, must leave the private key out, in plain and in sealed
// form.
func TestSecretsNeverReturned(t *testing.T) {
	e := newEnv(t, config.AdminAuthNone, nil)
	c := e.createConnection("gh")
	var sealed string
	if err := e.db.QueryRowContext(t.Context(), `SELECT private_key FROM connections WHERE id = ?`, c.ID).Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	if sealed == "" || strings.Contains(sealed, "SUPERSECRET") {
		t.Fatalf("stored key is not sealed: %q", sealed)
	}
	e.fake.AddRepo(forge.Repo{Owner: "o", Name: "r"})
	r := e.createRepo(c.ID, "o/r")
	e.call(http.MethodGet, Prefix+"/connections", "", http.StatusOK, nil)
	e.call(http.MethodGet, Prefix+"/connections/"+c.ID, "", http.StatusOK, nil)
	e.call(http.MethodPatch, Prefix+"/connections/"+c.ID, `{"secret":`+mustJSON(testKey)+`}`, http.StatusOK, nil)
	e.call(http.MethodPost, Prefix+"/connections/"+c.ID+"/sync", "", http.StatusOK, nil)
	e.call(http.MethodPost, Prefix+"/connections/"+c.ID+"/verify", "", http.StatusOK, nil)
	e.call(http.MethodPost, Prefix+"/repositories/"+r.ID+"/verify", "", http.StatusOK, nil)
	e.call(http.MethodGet, Prefix+"/repositories", "", http.StatusOK, nil)
	if _, err := e.db.ExecContext(t.Context(), `UPDATE connections SET private_key = 'v1:AAAA', updated_at = updated_at + 1 WHERE id = ?`, c.ID); err != nil {
		t.Fatal(err)
	}
	e.do(http.MethodPost, Prefix+"/connections/"+c.ID+"/sync", "", "")
	e.do(http.MethodPost, Prefix+"/connections/"+c.ID+"/verify", "", "")

	for _, b := range e.bodies {
		for _, secret := range []string{"SUPERSECRET", "PRIVATE KEY", sealed, "v1:", "\"private_key\"", "\"secret\""} {
			if strings.Contains(b, secret) {
				t.Fatalf("response contains %q: %s", secret, b)
			}
		}
	}
}
