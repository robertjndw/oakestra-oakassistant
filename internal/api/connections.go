package api

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/httpx"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
)

// defaultGitHubAPI is the API base of github.com; GitHub Enterprise
// connections name their own (https://<host>/api/v3).
const defaultGitHubAPI = "https://api.github.com"

const (
	maxNameLen  = 100
	maxAppIDLen = 100
	// A 4096-bit RSA PEM is about 3.3 KB; anything near this cap is not a
	// key.
	maxPrivateKeyLen = 64 << 10
)

// connectionJSON is a connection as the UI sees it. The private key is
// never part of it; has_private_key says whether one is stored.
type connectionJSON struct {
	ID            string           `json:"id"`
	Kind          forge.Kind       `json:"kind"`
	Name          string           `json:"name"`
	BaseURL       string           `json:"base_url"`
	AppID         string           `json:"app_id"`
	AppSlug       string           `json:"app_slug"`
	Handle        string           `json:"handle"`
	InstallURL    string           `json:"install_url"`
	HasPrivateKey bool             `json:"has_private_key"`
	Installations map[string]int64 `json:"installations"`
	CreatedAt     int64            `json:"created_at"`
	UpdatedAt     int64            `json:"updated_at"`
	LastError     string           `json:"last_error,omitempty"`
}

func (a *API) connectionJSON(c forge.Connection) connectionJSON {
	inst := c.Installations
	if inst == nil {
		inst = map[string]int64{}
	}
	return connectionJSON{
		ID: c.ID, Kind: c.Kind, Name: c.Name, BaseURL: c.BaseURL, AppID: c.AppID,
		AppSlug: c.AppSlug, Handle: c.Handle, InstallURL: a.opts.Factory.InstallURL(c), HasPrivateKey: c.HasPrivateKey, Installations: inst,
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
	Name       string     `json:"name"`
	Kind       forge.Kind `json:"kind"`
	BaseURL    string     `json:"base_url"`
	AppID      string     `json:"app_id"`
	PrivateKey string     `json:"private_key"`
	Handle     string     `json:"handle"`
}

func (a *API) createConnection(w http.ResponseWriter, r *http.Request) {
	var b createConnectionBody
	if err := httpx.ReadJSON(r, &b); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	in := forge.ConnectionInput{
		Name:       strings.TrimSpace(b.Name),
		Kind:       cmp.Or(b.Kind, forge.KindGitHub),
		BaseURL:    normalizeBaseURL(cmp.Or(strings.TrimSpace(b.BaseURL), defaultGitHubAPI)),
		AppID:      strings.TrimSpace(b.AppID),
		PrivateKey: []byte(strings.TrimSpace(b.PrivateKey)),
		Handle:     normalizeHandle(b.Handle),
	}
	if err := validateHandle(in.Handle); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	if err := a.validateConnection(in.Name, in.Kind, in.BaseURL, in.AppID, in.PrivateKey, true); err != nil {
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
	Name       *string `json:"name"`
	BaseURL    *string `json:"base_url"`
	AppID      *string `json:"app_id"`
	PrivateKey *string `json:"private_key"`
	Handle     *string `json:"handle"`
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
	var p forge.ConnectionPatch
	name, base, appID := cur.Name, cur.BaseURL, cur.AppID
	if b.Name != nil {
		name = strings.TrimSpace(*b.Name)
		p.Name = &name
	}
	if b.BaseURL != nil {
		base = normalizeBaseURL(cmp.Or(strings.TrimSpace(*b.BaseURL), defaultGitHubAPI))
		p.BaseURL = &base
	}
	if b.AppID != nil {
		appID = strings.TrimSpace(*b.AppID)
		p.AppID = &appID
	}
	if b.PrivateKey != nil {
		p.PrivateKey = []byte(strings.TrimSpace(*b.PrivateKey))
	}
	if b.Handle != nil {
		handle := normalizeHandle(*b.Handle)
		if err := validateHandle(handle); err != nil {
			httpx.WriteError(w, r, err)
			return
		}
		p.Handle = &handle
	}
	// The stored key signs requests to whatever host the connection names,
	// so moving it to another host needs the key typed again; otherwise an
	// admin session could ship it to a server of someone else's choosing.
	if p.PrivateKey == nil && cur.HasPrivateKey && !sameOrigin(cur.BaseURL, base) {
		httpx.WriteError(w, r, fieldError("private_key", "is required when base_url moves to another host, port or scheme: "+
			"the stored key is only ever sent to the host it was entered for, so paste the private key again"))
		return
	}
	// The stored key cannot be read back here, so the driver's checks run
	// only when a new key comes with the change; otherwise verify reports a
	// mismatch.
	if err := a.validateConnection(name, cur.Kind, base, appID, p.PrivateKey, p.PrivateKey != nil); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	c, err := a.opts.Forges.UpdateConnection(r.Context(), cur.ID, p)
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

// validateConnection checks the fields; with withKey the driver also checks
// the key (and the other fields against it).
func (a *API) validateConnection(name string, kind forge.Kind, baseURL, appID string, key []byte, withKey bool) error {
	switch {
	case name == "" || utf8.RuneCountInString(name) > maxNameLen:
		return fieldError("name", "must be 1 to %d characters", maxNameLen)
	case !a.opts.Factory.HasKind(kind):
		return fieldError("kind", "%q is not supported", kind)
	case !isHTTPURL(baseURL):
		return fieldError("base_url", "must be an http(s) URL such as %s", defaultGitHubAPI)
	case appID == "" || len(appID) > maxAppIDLen:
		return fieldError("app_id", "is required (the App ID on the App's settings page)")
	}
	if !withKey {
		return nil
	}
	if len(key) == 0 || len(key) > maxPrivateKeyLen {
		return fieldError("private_key", "is required (the PEM file GitHub generates under Credentials > Key pairs)")
	}
	err := a.opts.Factory.Validate(forge.Connection{Name: name, Kind: kind, BaseURL: baseURL, AppID: appID, HasPrivateKey: true}, key)
	if err != nil {
		// Driver messages are written for this purpose and never include the
		// key itself.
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

func validateHandle(handle string) error {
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
		herr := forgeError(err)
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
		httpx.WriteError(w, r, forgeError(err))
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

func (a *API) githubAppURL(w http.ResponseWriter, r *http.Request) {
	if a.opts.AppRegistrationURL == nil {
		httpx.WriteError(w, r, httpx.Unavailable("GitHub App registration links are not available"))
		return
	}
	base := normalizeBaseURL(cmp.Or(strings.TrimSpace(r.URL.Query().Get("base_url")), defaultGitHubAPI))
	if !isHTTPURL(base) {
		httpx.WriteError(w, r, fieldError("base_url", "must be an http(s) URL such as %s", defaultGitHubAPI))
		return
	}
	public := false
	if v := r.URL.Query().Get("public"); v != "" {
		var err error
		if public, err = strconv.ParseBool(v); err != nil {
			httpx.WriteError(w, r, fieldError("public", "must be true or false"))
			return
		}
	}
	u, err := a.opts.AppRegistrationURL(base, strings.TrimSpace(r.URL.Query().Get("org")), strings.TrimSpace(r.URL.Query().Get("name")), public)
	if err != nil {
		httpx.WriteError(w, r, httpx.Unprocessable("%s", err.Error()))
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]string{"url": u})
}
