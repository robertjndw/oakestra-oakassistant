package api

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/httpx"
)

const (
	// manifestStateTTL is how long a started registration may come back.
	// GitHub's code lives an hour from the moment the App is created, and
	// the page before that can sit open for a while.
	manifestStateTTL = 2 * time.Hour
	// maxPendingManifests bounds the registrations in flight; the oldest
	// gives way. Only admins start one, so this is never reached in normal
	// use.
	maxPendingManifests = 32
)

// pendingManifest is a registration the server started and has not seen
// come back yet.
type pendingManifest struct {
	baseURL string
	// connectionID is the connection the new App replaces the credentials
	// of, "" to create one.
	connectionID string
	// handle goes into the connection with the App: nil leaves a replaced
	// connection's as it is, "" removes it.
	handle  *string
	expires time.Time
}

// manifestStates remembers the started registrations by their state. They
// live in memory: after a restart the person presses the button again.
type manifestStates struct {
	mu sync.Mutex
	m  map[string]pendingManifest
}

func (s *manifestStates) put(state string, p pendingManifest, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.m == nil {
		s.m = map[string]pendingManifest{}
	}
	oldest := ""
	for k, v := range s.m {
		if !now.Before(v.expires) {
			delete(s.m, k)
			continue
		}
		if oldest == "" || v.expires.Before(s.m[oldest].expires) {
			oldest = k
		}
	}
	if len(s.m) >= maxPendingManifests {
		delete(s.m, oldest)
	}
	s.m[state] = p
}

// take removes and returns the registration of state, so two requests
// with the same state never both spend the code.
func (s *manifestStates) take(state string, now time.Time) (pendingManifest, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.m[state]
	delete(s.m, state)
	return p, ok && now.Before(p.expires)
}

// restore puts back a registration whose conversion failed for a reason
// that may pass, with the expiry it had.
func (s *manifestStates) restore(state string, p pendingManifest) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.m == nil {
		s.m = map[string]pendingManifest{}
	}
	s.m[state] = p
}

type startManifestBody struct {
	Org string `json:"org"`
	// Name is the App's name, "" for the forge's suggestion.
	Name    string `json:"name"`
	Public  bool   `json:"public"`
	BaseURL string `json:"base_url"`
	// RedirectURL is the dashboard page the forge sends the browser back
	// to. Only the UI knows it: the server has no address of the dashboard.
	RedirectURL string `json:"redirect_url"`
	// ConnectionID makes the new App replace that connection's credentials.
	ConnectionID string `json:"connection_id"`
	// Handle is the account that stands in for the App's bot, "" for
	// none. Left out, a connection that is replaced keeps the one it has.
	Handle *string `json:"handle"`
}

func (a *API) startGitHubAppManifest(w http.ResponseWriter, r *http.Request) {
	if a.opts.AppManifest == nil || a.opts.ConvertAppManifest == nil {
		httpx.WriteError(w, r, httpx.Unavailable("creating a GitHub App from here is not available"))
		return
	}
	var b startManifestBody
	if err := httpx.ReadJSON(r, &b); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	base := normalizeBaseURL(cmp.Or(strings.TrimSpace(b.BaseURL), defaultGitHubAPI))
	connID := strings.TrimSpace(b.ConnectionID)
	if connID != "" {
		c, err := a.opts.Forges.GetConnection(r.Context(), connID)
		if err != nil {
			httpx.WriteError(w, r, storeError(err))
			return
		}
		// The new App lives where the connection points; moving a
		// connection to another host stays the edit form's business.
		base = c.BaseURL
	}
	if !isHTTPURL(base) {
		httpx.WriteError(w, r, fieldError("base_url", "must be an http(s) URL such as %s", defaultGitHubAPI))
		return
	}
	redirect := strings.TrimSpace(b.RedirectURL)
	if !isHTTPURL(redirect) {
		httpx.WriteError(w, r, fieldError("redirect_url", "must be the http(s) address of the dashboard page to come back to"))
		return
	}
	// Whoever receives the redirect receives the code, and the code alone
	// buys the App's private key. A browser names the page that sent the
	// request, so a page can only ask for a redirect to its own origin.
	if origin := r.Header.Get("Origin"); origin != "" && !sameOrigin(origin, redirect) {
		httpx.WriteError(w, r, fieldError("redirect_url", "must be on the address the dashboard is open at"))
		return
	}
	var handle *string
	if b.Handle != nil {
		h := normalizeHandle(*b.Handle)
		if err := validateHandle(h); err != nil {
			httpx.WriteError(w, r, err)
			return
		}
		handle = &h
	}
	state := rand.Text() + rand.Text()
	reg, err := a.opts.AppManifest(base, strings.TrimSpace(b.Org), strings.TrimSpace(b.Name), b.Public, redirect, state)
	if err != nil {
		httpx.WriteError(w, r, httpx.Unprocessable("%s", err.Error()))
		return
	}
	now := a.now()
	a.manifests.put(state, pendingManifest{baseURL: base, connectionID: connID, handle: handle, expires: now.Add(manifestStateTTL)}, now)
	httpx.WriteJSON(w, http.StatusOK, reg)
}

type completeManifestBody struct {
	Code  string `json:"code"`
	State string `json:"state"`
}

const manifestStartAgain = "Press the button to create the GitHub App again. " +
	"If GitHub already shows an App from the earlier attempt, delete it there first (the App's settings > Advanced) or pick another name."

func (a *API) completeGitHubAppManifest(w http.ResponseWriter, r *http.Request) {
	if a.opts.AppManifest == nil || a.opts.ConvertAppManifest == nil {
		httpx.WriteError(w, r, httpx.Unavailable("creating a GitHub App from here is not available"))
		return
	}
	var b completeManifestBody
	if err := httpx.ReadJSON(r, &b); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	code, state := strings.TrimSpace(b.Code), strings.TrimSpace(b.State)
	if code == "" || state == "" {
		httpx.WriteError(w, r, httpx.Unprocessable("code and state are required: they are in the address GitHub sent the browser back to"))
		return
	}
	// The state proves this server started the registration in an admin's
	// session. Without it, a link with someone else's code would make the
	// addon work as an App that person holds the key of.
	p, ok := a.manifests.take(state, a.now())
	if !ok {
		httpx.WriteError(w, r, httpx.Unprocessable("OakAssistant did not start this GitHub App registration, or it was started more than two hours ago. %s", manifestStartAgain))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), forgeTimeout)
	defer cancel()
	app, err := a.opts.ConvertAppManifest(ctx, p.baseURL, code)
	if err != nil {
		if errors.Is(err, forge.ErrNotFound) {
			httpx.WriteError(w, r, httpx.Unprocessable("GitHub no longer accepts the code it sent back: a code works once and for one hour. %s", manifestStartAgain).Wrap(err))
			return
		}
		// The code may still be good; keep the registration so a reload
		// of the page can try again.
		a.manifests.restore(state, p)
		if errors.Is(err, context.DeadlineExceeded) {
			httpx.WriteError(w, r, forgeError(err))
			return
		}
		httpx.WriteError(w, r, badGateway(err, "GitHub created the App, but OakAssistant could not fetch its key from GitHub. "+
			"Check that this server can reach GitHub, then reload this page to try again."))
		return
	}
	c, created, err := a.storeRegisteredApp(r.Context(), p, app)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	a.opts.Factory.SetError(c.ID, "")
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	httpx.WriteJSON(w, status, a.connectionJSON(c))
}

// storeRegisteredApp writes the App into the connection the registration
// named, or into a new one when it named none or that one is gone.
func (a *API) storeRegisteredApp(ctx context.Context, p pendingManifest, app forge.RegisteredApp) (c forge.Connection, created bool, err error) {
	name := strings.TrimSpace(app.Name)
	if name == "" || utf8.RuneCountInString(name) > maxNameLen {
		name = "GitHub App"
	}
	if err := a.validateConnection(name, forge.KindGitHub, p.baseURL, app.AppID, app.PrivateKey, true); err != nil {
		a.log.WarnContext(ctx, "the forge handed out an App the driver refuses", "err", err)
		return c, false, httpx.Errorf(http.StatusBadGateway, httpx.CodeUnavailable,
			"GitHub answered with an App OakAssistant cannot use. %s", manifestStartAgain)
	}
	if p.connectionID != "" {
		patch := forge.ConnectionPatch{AppID: &app.AppID, PrivateKey: app.PrivateKey, Handle: p.handle}
		c, err = a.opts.Forges.UpdateConnection(ctx, p.connectionID, patch)
		if err != nil && !errors.Is(err, forge.ErrConnectionNotFound) {
			return c, false, storeError(err)
		}
	}
	if p.connectionID == "" || err != nil {
		in := forge.ConnectionInput{Name: name, Kind: forge.KindGitHub, BaseURL: p.baseURL, AppID: app.AppID, PrivateKey: app.PrivateKey,
			Handle: deref(p.handle)}
		c, err = a.opts.Forges.CreateConnection(ctx, in)
		if errors.Is(err, forge.ErrDuplicate) {
			// The App's id tells two Apps of one name apart.
			in.Name = name + " " + app.AppID
			c, err = a.opts.Forges.CreateConnection(ctx, in)
		}
		if err != nil {
			return c, false, storeError(err)
		}
		created = true
	}
	if app.Slug != "" {
		// Known here already, so the install link works before the first
		// call to the forge.
		if err := a.opts.Forges.SetAppSlug(ctx, c.ID, app.Slug); err != nil {
			return c, created, storeError(err)
		}
		c.AppSlug = app.Slug
	}
	return c, created, nil
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
