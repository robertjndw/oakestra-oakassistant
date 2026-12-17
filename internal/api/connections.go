package api

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/httpx"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

const (
	maxNameLen = 100
	// maxFieldLen bounds a config value whose Field names no MaxLen.
	maxFieldLen = 1000
	// maxSecretLen bounds a secret whose Field names no MaxLen. A 4096-bit
	// RSA PEM is about 3.3 KB; anything near this cap is no credential.
	maxSecretLen = 64 << 10
)

// connectionJSON is a connection as the UI sees it. The secret is never
// part of it; has_secret says whether one is stored.
type connectionJSON struct {
	ID         string            `json:"id"`
	Kind       forge.Kind        `json:"kind"`
	Name       string            `json:"name"`
	BaseURL    string            `json:"base_url"`
	Config     map[string]string `json:"config"`
	HasSecret  bool              `json:"has_secret"`
	Handle     string            `json:"handle"`
	InstallURL string            `json:"install_url"`
	Accounts   []string          `json:"accounts"`
	CreatedAt  int64             `json:"created_at"`
	UpdatedAt  int64             `json:"updated_at"`
	LastError  string            `json:"last_error,omitempty"`
}

func (a *API) connectionJSON(c forge.Connection) connectionJSON {
	cfg := c.Config
	if cfg == nil {
		cfg = map[string]string{}
	}
	return connectionJSON{
		ID: c.ID, Kind: c.Kind, Name: c.Name, BaseURL: c.BaseURL, Config: cfg, HasSecret: c.HasSecret,
		Handle: c.Handle, InstallURL: a.opts.Factory.InstallURL(c), Accounts: a.opts.Factory.Accounts(c),
		CreatedAt: store.Millis(c.CreatedAt), UpdatedAt: store.Millis(c.UpdatedAt),
		LastError: a.opts.Factory.LastError(c.ID),
	}
}

func (a *API) listConnections(w http.ResponseWriter, r *http.Request) {
	cs, err := a.opts.Forges.ListConnections(r.Context())
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	out := make([]connectionJSON, 0, len(cs))
	for _, c := range cs {
		out = append(out, a.connectionJSON(c))
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

func (a *API) getConnection(w http.ResponseWriter, r *http.Request) {
	c, err := a.opts.Forges.GetConnection(r.Context(), r.PathValue("id"))
	if err != nil {
		httpx.WriteError(w, r, storeError(err))
		return
	}
	httpx.WriteJSON(w, http.StatusOK, a.connectionJSON(c))
}

type createConnectionBody struct {
	Kind    forge.Kind        `json:"kind"`
	Name    string            `json:"name"`
	BaseURL string            `json:"base_url"`
	Config  map[string]string `json:"config"`
	Secret  string            `json:"secret"`
	Handle  string            `json:"handle"`
}

func (a *API) createConnection(w http.ResponseWriter, r *http.Request) {
	var b createConnectionBody
	if err := httpx.ReadJSON(r, &b); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	p, err := a.platform(b.Kind)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	in := forge.ConnectionInput{
		Name:    strings.TrimSpace(b.Name),
		Kind:    p.Kind,
		BaseURL: normalizeBaseURL(cmp.Or(strings.TrimSpace(b.BaseURL), p.DefaultBaseURL)),
		Config:  normalizeConfig(b.Config),
		Secret:  []byte(strings.TrimSpace(b.Secret)),
		Handle:  normalizeHandle(b.Handle),
	}
	if err := validateHandle(p, in.Handle); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	if err := a.validateConnection(p, in.Name, in.BaseURL, in.Config, in.Secret, true); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	c, err := a.opts.Forges.CreateConnection(r.Context(), in)
	if err != nil {
		if errors.Is(err, forge.ErrDuplicate) {
			err = httpx.Conflict("a connection named %q exists already", in.Name)
		}
		httpx.WriteError(w, r, storeError(err))
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, a.connectionJSON(c))
}

type updateConnectionBody struct {
	Name    *string            `json:"name"`
	BaseURL *string            `json:"base_url"`
	Config  *map[string]string `json:"config"`
	Secret  *string            `json:"secret"`
	Handle  *string            `json:"handle"`
}

func (a *API) updateConnection(w http.ResponseWriter, r *http.Request) {
	var b updateConnectionBody
	if err := httpx.ReadJSON(r, &b); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	cur, err := a.opts.Forges.GetConnection(r.Context(), r.PathValue("id"))
	if err != nil {
		httpx.WriteError(w, r, storeError(err))
		return
	}
	p, ok := a.opts.Factory.Platform(cur.Kind)
	if !ok {
		httpx.WriteError(w, r, fieldError("kind", "%q is not supported by this server", cur.Kind))
		return
	}
	var patch forge.ConnectionPatch
	name, base, cfg := cur.Name, cur.BaseURL, cur.Config
	if b.Name != nil {
		name = strings.TrimSpace(*b.Name)
		patch.Name = &name
	}
	if b.BaseURL != nil {
		base = normalizeBaseURL(cmp.Or(strings.TrimSpace(*b.BaseURL), p.DefaultBaseURL))
		patch.BaseURL = &base
	}
	if b.Config != nil {
		cfg = normalizeConfig(*b.Config)
		patch.Config = &cfg
	}
	if b.Secret != nil {
		patch.Secret = []byte(strings.TrimSpace(*b.Secret))
	}
	if b.Handle != nil {
		handle := normalizeHandle(*b.Handle)
		if err := validateHandle(p, handle); err != nil {
			httpx.WriteError(w, r, err)
			return
		}
		patch.Handle = &handle
	}
	// The stored secret signs requests to whatever host the connection
	// names, so moving it to another host needs the secret typed again;
	// otherwise an admin session could ship it to a server of someone
	// else's choosing.
	if patch.Secret == nil && cur.HasSecret && !sameOrigin(cur.BaseURL, base) {
		httpx.WriteError(w, r, fieldError(secretKey(p), "is required when base_url moves to another host, port or scheme: "+
			"the stored %s is only ever sent to the host it was entered for, so enter it again", secretName(p)))
		return
	}
	// The stored secret cannot be read back here, so the driver's checks
	// run only when a new one comes with the change; otherwise verify
	// reports a mismatch.
	if err := a.validateConnection(p, name, base, cfg, patch.Secret, patch.Secret != nil); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	c, err := a.opts.Forges.UpdateConnection(r.Context(), cur.ID, patch)
	if err != nil {
		if errors.Is(err, forge.ErrDuplicate) {
			err = httpx.Conflict("a connection named %q exists already", name)
		}
		httpx.WriteError(w, r, storeError(err))
		return
	}
	// Old errors described the old settings.
	a.opts.Factory.SetError(c.ID, "")
	httpx.WriteJSON(w, http.StatusOK, a.connectionJSON(c))
}

func (a *API) deleteConnection(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := a.opts.Forges.DeleteConnection(r.Context(), id); err != nil {
		httpx.WriteError(w, r, storeError(err))
		return
	}
	a.opts.Factory.Forget(id)
	httpx.NoContent(w)
}

// platform resolves the kind a request names; "" is the only registered
// platform, and required when there are several.
func (a *API) platform(kind forge.Kind) (forge.Platform, error) {
	if kind == "" {
		ps := a.opts.Factory.Platforms()
		if len(ps) != 1 {
			return forge.Platform{}, fieldError("kind", "is required: this server supports several platforms")
		}
		return ps[0], nil
	}
	p, ok := a.opts.Factory.Platform(kind)
	if !ok {
		return forge.Platform{}, fieldError("kind", "%q is not supported", kind)
	}
	return p, nil
}

func secretKey(p forge.Platform) string { return cmp.Or(p.Secret.Key, "secret") }

func secretName(p forge.Platform) string { return strings.ToLower(cmp.Or(p.Secret.Label, "secret")) }

// normalizeConfig trims the values and drops empty ones, so an optional
// field left blank is the same as one left out.
func normalizeConfig(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		if v = strings.TrimSpace(v); v != "" {
			out[strings.TrimSpace(k)] = v
		}
	}
	return out
}

// validateConnection checks the fields against the platform's descriptor;
// with withSecret the driver also checks the secret (and the other fields
// against it). Messages start with the key of the field they are about.
func (a *API) validateConnection(p forge.Platform, name, baseURL string, cfg map[string]string, secret []byte, withSecret bool) error {
	if problem := workflow.ConnectionNameProblem(name); problem != "" {
		return fieldError("name", "%s", problem)
	}
	if !isHTTPURL(baseURL) {
		if p.DefaultBaseURL != "" {
			return fieldError("base_url", "must be an http(s) URL such as %s", p.DefaultBaseURL)
		}
		return fieldError("base_url", "is required: the http(s) address of the %s API", p.Name)
	}
	known := map[string]bool{}
	for _, f := range p.Fields {
		known[f.Key] = true
		v := cfg[f.Key]
		switch {
		case v == "" && f.Required:
			if f.Help != "" {
				return fieldError(f.Key, "is required (%s)", strings.TrimSuffix(f.Help, "."))
			}
			return fieldError(f.Key, "is required")
		case len(v) > cmp.Or(f.MaxLen, maxFieldLen):
			return fieldError(f.Key, "must be at most %d characters", cmp.Or(f.MaxLen, maxFieldLen))
		}
	}
	for _, k := range slices.Sorted(maps.Keys(cfg)) {
		if !known[k] {
			return fieldError(k, "is not a setting of %s connections", p.Name)
		}
	}
	if !withSecret {
		return nil
	}
	key := secretKey(p)
	switch {
	case len(secret) == 0 && p.Secret.Required:
		if p.Secret.Help != "" {
			return fieldError(key, "is required (%s)", strings.TrimSuffix(p.Secret.Help, "."))
		}
		return fieldError(key, "is required")
	case len(secret) > cmp.Or(p.Secret.MaxLen, maxSecretLen):
		return fieldError(key, "is too long to be a %s", secretName(p))
	}
	err := a.opts.Factory.Validate(forge.Connection{Name: name, Kind: p.Kind, BaseURL: baseURL, Config: cfg, HasSecret: len(secret) > 0}, secret)
	if err != nil {
		// Driver messages are written for this purpose and never include the
		// secret itself.
		return httpx.Unprocessable("%s", err.Error())
	}
	return nil
}

func normalizeBaseURL(s string) string { return strings.TrimRight(s, "/") }

// handleRe is loose on purpose: it keeps out what cannot be a login on any
// forge (spaces, mentions of several people, markup). Nothing stricter is
// needed: the handle is only compared with logins the forge reports, so
// one that is no login there matches nobody.
var handleRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$`)

// normalizeHandle takes the handle as people write it, "@name" included.
func normalizeHandle(s string) string { return strings.TrimPrefix(strings.TrimSpace(s), "@") }

func validateHandle(p forge.Platform, handle string) error {
	if handle != "" && !p.Handle {
		return fieldError("handle", "is not used for %s connections", p.Name)
	}
	if handle != "" && !handleRe.MatchString(handle) {
		return fieldError("handle", "must be the login of one account, such as OakAssistant")
	}
	return nil
}

// sameOrigin reports whether two URLs share scheme, host and port, the
// unit a stored secret is bound to. A missing port is the scheme's default.
func sameOrigin(a, b string) bool {
	ua, errA := url.Parse(a)
	ub, errB := url.Parse(b)
	if errA != nil || errB != nil {
		return false
	}
	port := func(u *url.URL) string {
		if p := u.Port(); p != "" {
			return p
		}
		if strings.EqualFold(u.Scheme, "https") {
			return "443"
		}
		return "80"
	}
	return strings.EqualFold(ua.Scheme, ub.Scheme) && strings.EqualFold(ua.Hostname(), ub.Hostname()) && port(ua) == port(ub)
}

func isHTTPURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" && u.User == nil
}

type syncRepoJSON struct {
	FullName     string `json:"full_name"`
	Private      bool   `json:"private"`
	Added        bool   `json:"added"`
	RepositoryID string `json:"repository_id,omitempty"`
}

type syncJSON struct {
	Accounts     []string       `json:"accounts"`
	Repositories []syncRepoJSON `json:"repositories"`
	Truncated    bool           `json:"truncated,omitempty"`
}

func (a *API) syncConnection(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	ctx, cancel := context.WithTimeout(r.Context(), forgeTimeout)
	defer cancel()
	f, err := a.opts.Factory.ForConnection(ctx, id)
	if err != nil {
		if errors.Is(err, forge.ErrConnectionNotFound) {
			httpx.WriteError(w, r, storeError(err))
			return
		}
		c := a.buildFailure(ctx, id, err)
		httpx.WriteError(w, r, httpx.Unprocessable("%s %s", c.Message, c.Hint))
		return
	}
	d, err := f.Discover(ctx)
	if err != nil {
		herr := a.connForgeError(ctx, id, err)
		if he, ok := errors.AsType[*httpx.Error](herr); ok {
			a.opts.Factory.SetError(id, he.Message)
		}
		httpx.WriteError(w, r, herr)
		return
	}
	a.opts.Factory.SetError(id, "")

	existing, err := a.opts.Forges.ListRepositories(r.Context(), forge.RepositoryFilter{ConnectionID: id})
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	ids := map[string]string{}
	for _, repo := range existing {
		ids[strings.ToLower(repo.Repo.FullName())] = repo.ID
	}
	out := syncJSON{Accounts: d.Accounts, Repositories: make([]syncRepoJSON, 0, len(d.Repositories)), Truncated: d.Truncated}
	if out.Accounts == nil {
		out.Accounts = []string{}
	}
	for _, dr := range d.Repositories {
		rid := ids[strings.ToLower(dr.Repo.FullName())]
		out.Repositories = append(out.Repositories, syncRepoJSON{
			FullName: dr.Repo.FullName(), Private: dr.Private, Added: rid != "", RepositoryID: rid})
	}
	slices.SortFunc(out.Repositories, func(x, y syncRepoJSON) int {
		return strings.Compare(strings.ToLower(x.FullName), strings.ToLower(y.FullName))
	})
	httpx.WriteJSON(w, http.StatusOK, out)
}

type checksJSON struct {
	Checks []forge.Check `json:"checks"`
}

func (a *API) verifyConnection(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	ctx, cancel := context.WithTimeout(r.Context(), forgeTimeout)
	defer cancel()
	f, err := a.opts.Factory.ForConnection(ctx, id)
	if errors.Is(err, forge.ErrConnectionNotFound) {
		httpx.WriteError(w, r, storeError(err))
		return
	}
	var checks []forge.Check
	if err != nil {
		checks = []forge.Check{a.buildFailure(ctx, id, err),
			skipped(forge.CheckPermissions), skipped(forge.CheckInstallations)}
	} else if checks, err = f.VerifyConnection(ctx); err != nil {
		httpx.WriteError(w, r, a.connForgeError(ctx, id, err))
		return
	} else if c, err := a.opts.Forges.GetConnection(ctx, id); err == nil {
		a.storeConnectionChecks(ctx, c, checks)
	}
	a.recordChecks(id, checks)
	httpx.WriteJSON(w, http.StatusOK, checksJSON{Checks: nonNil(checks)})
}

// recordChecks keeps the first failing check as the connection's last
// error, so the connections list shows it without another verify.
func (a *API) recordChecks(connID string, checks []forge.Check) {
	for _, c := range checks {
		if !c.OK {
			a.opts.Factory.SetError(connID, c.Message)
			return
		}
	}
	a.opts.Factory.SetError(connID, "")
}

func skipped(id string) forge.Check {
	return forge.Check{ID: id, Message: "Skipped until the checks above pass."}
}

func nonNil(c []forge.Check) []forge.Check {
	if c == nil {
		return []forge.Check{}
	}
	return c
}
