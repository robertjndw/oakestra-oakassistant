package api

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/httpx"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

const (
	// registrationStateTTL is how long a started registration may come
	// back. A platform's code lives a while from the moment the
	// registration is confirmed (an hour on GitHub), and the page before
	// that can sit open for a while.
	registrationStateTTL = 2 * time.Hour
	// maxPendingRegistrations bounds the registrations in flight; the
	// oldest gives way. Only admins start one, so this is never reached in
	// normal use.
	maxPendingRegistrations = 32
)

// pendingRegistration is a registration the server started and has not
// seen come back yet.
type pendingRegistration struct {
	kind    forge.Kind
	baseURL string
	// connectionID is the connection whose credentials the registration
	// replaces, "" to create one.
	connectionID string
	// handle goes into the connection with the credentials: nil leaves a
	// replaced connection's as it is, "" removes it.
	handle  *string
	expires time.Time
}

// registrationStates remembers the started registrations by their state.
// They live in memory: after a restart the person presses the button
// again.
type registrationStates struct {
	mu sync.Mutex
	m  map[string]pendingRegistration
}

func (s *registrationStates) put(state string, p pendingRegistration, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.m == nil {
		s.m = map[string]pendingRegistration{}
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
	if len(s.m) >= maxPendingRegistrations {
		delete(s.m, oldest)
	}
	s.m[state] = p
}

// take removes and returns the registration of state, so two requests
// with the same state never both spend the code.
func (s *registrationStates) take(state string, now time.Time) (pendingRegistration, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.m[state]
	delete(s.m, state)
	return p, ok && now.Before(p.expires)
}

// restore puts back a registration whose completion failed for a reason
// that may pass, with the expiry it had.
func (s *registrationStates) restore(state string, p pendingRegistration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.m == nil {
		s.m = map[string]pendingRegistration{}
	}
	s.m[state] = p
}

// registrar resolves kind ("" for the only platform) to its platform and
// Registrar; a platform without one answers 503.
func (a *API) registrar(kind forge.Kind) (forge.Platform, forge.Registrar, error) {
	p, err := a.platform(kind)
	if err != nil {
		return p, nil, err
	}
	reg, ok := a.opts.Factory.Registrar(p.Kind)
	if !ok {
		return p, nil, httpx.Unavailable("%s connections cannot be registered from here; enter them under Integrations", p.Name)
	}
	return p, reg, nil
}

// registrationBase is the base URL a registration targets: the given one,
// else the platform's default.
func registrationBase(p forge.Platform, raw string) (string, error) {
	base := normalizeBaseURL(cmp.Or(strings.TrimSpace(raw), p.DefaultBaseURL))
	if !isHTTPURL(base) {
		if p.DefaultBaseURL != "" {
			return "", fieldError("base_url", "must be an http(s) URL such as %s", p.DefaultBaseURL)
		}
		return "", fieldError("base_url", "is required: the http(s) address of the %s API", p.Name)
	}
	return base, nil
}

func (a *API) registrationURL(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	p, reg, err := a.registrar(forge.Kind(strings.TrimSpace(q.Get("kind"))))
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	base, err := registrationBase(p, q.Get("base_url"))
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	public := false
	if v := q.Get("public"); v != "" {
		if public, err = strconv.ParseBool(v); err != nil {
			httpx.WriteError(w, r, fieldError("public", "must be true or false"))
			return
		}
	}
	u, err := reg.RegistrationURL(base, forge.RegistrationInput{Org: strings.TrimSpace(q.Get("org")),
		Name: strings.TrimSpace(q.Get("name")), Public: public})
	if err != nil {
		httpx.WriteError(w, r, httpx.Unprocessable("%s", err.Error()))
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]string{"url": u})
}

type startRegistrationBody struct {
	Kind forge.Kind `json:"kind"`
	Org  string     `json:"org"`
	// Name is "" for the platform's suggestion.
	Name    string `json:"name"`
	Public  bool   `json:"public"`
	BaseURL string `json:"base_url"`
	// RedirectURL is the dashboard page the platform sends the browser
	// back to. Only the UI knows it: the server has no address of the
	// dashboard.
	RedirectURL string `json:"redirect_url"`
	// ConnectionID makes the registration replace that connection's
	// credentials.
	ConnectionID string `json:"connection_id"`
	// Handle is the account that stands in for the bot, "" for none. Left
	// out, a connection that is replaced keeps the one it has.
	Handle *string `json:"handle"`
}

func (a *API) startRegistration(w http.ResponseWriter, r *http.Request) {
	var b startRegistrationBody
	if err := httpx.ReadJSON(r, &b); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	kind := b.Kind
	connID := strings.TrimSpace(b.ConnectionID)
	var cur forge.Connection
	if connID != "" {
		var err error
		if cur, err = a.opts.Forges.GetConnection(r.Context(), connID); err != nil {
			httpx.WriteError(w, r, storeError(err))
			return
		}
		if kind != "" && kind != cur.Kind {
			httpx.WriteError(w, r, fieldError("kind", "must be the kind of the connection it replaces the credentials of"))
			return
		}
		kind = cur.Kind
	}
	p, reg, err := a.registrar(kind)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	base := ""
	if connID != "" {
		// The registration lives where the connection points; moving a
		// connection to another host stays the edit form's business.
		base = cur.BaseURL
	}
	if base, err = registrationBase(p, cmp.Or(base, b.BaseURL)); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	redirect := strings.TrimSpace(b.RedirectURL)
	if !isHTTPURL(redirect) {
		httpx.WriteError(w, r, fieldError("redirect_url", "must be the http(s) address of the dashboard page to come back to"))
		return
	}
	// Whoever receives the redirect receives the code, and the code alone
	// buys the connection's secret. A browser names the page that sent the
	// request, so a page can only ask for a redirect to its own origin.
	if origin := r.Header.Get("Origin"); origin != "" && !sameOrigin(origin, redirect) {
		httpx.WriteError(w, r, fieldError("redirect_url", "must be on the address the dashboard is open at"))
		return
	}
	var handle *string
	if b.Handle != nil {
		h := normalizeHandle(*b.Handle)
		if err := validateHandle(p, h); err != nil {
			httpx.WriteError(w, r, err)
			return
		}
		handle = &h
	}
	state := rand.Text() + rand.Text()
	form, err := reg.StartRegistration(base, forge.RegistrationInput{Org: strings.TrimSpace(b.Org), Name: strings.TrimSpace(b.Name),
		Public: b.Public}, redirect, state)
	if err != nil {
		httpx.WriteError(w, r, httpx.Unprocessable("%s", err.Error()))
		return
	}
	now := a.now()
	a.registrations.put(state, pendingRegistration{kind: p.Kind, baseURL: base, connectionID: connID, handle: handle,
		expires: now.Add(registrationStateTTL)}, now)
	httpx.WriteJSON(w, http.StatusOK, form)
}

type completeRegistrationBody struct {
	Code  string `json:"code"`
	State string `json:"state"`
}

func startAgain(p forge.Platform) string {
	return fmt.Sprintf("Start the registration again. If %s already shows a %s from the earlier attempt, delete it there first or pick another name.",
		p.Name, p.Identity)
}

func (a *API) completeRegistration(w http.ResponseWriter, r *http.Request) {
	var b completeRegistrationBody
	if err := httpx.ReadJSON(r, &b); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	code, state := strings.TrimSpace(b.Code), strings.TrimSpace(b.State)
	if code == "" || state == "" {
		httpx.WriteError(w, r, httpx.Unprocessable("code and state are required: they are in the address the platform sent the browser back to"))
		return
	}
	// The state proves this server started the registration in an admin's
	// session. Without it, a link with someone else's code would make the
	// addon work with credentials that person holds.
	pend, ok := a.registrations.take(state, a.now())
	if !ok {
		httpx.WriteError(w, r, httpx.Unprocessable("OakAssistant did not start this registration, or it was started more than two hours ago. "+
			"Start the registration again."))
		return
	}
	p, reg, err := a.registrar(pend.kind)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), forgeTimeout)
	defer cancel()
	got, err := reg.CompleteRegistration(ctx, a.opts.RegistrationClient, pend.baseURL, code)
	if err != nil {
		if errors.Is(err, forge.ErrNotFound) {
			httpx.WriteError(w, r, httpx.Unprocessable("%s no longer accepts the code it sent back: a code works once and for a limited time. %s",
				p.Name, startAgain(p)).Wrap(err))
			return
		}
		// The code may still be good; keep the registration so a reload
		// of the page can try again.
		a.registrations.restore(state, pend)
		if errors.Is(err, context.DeadlineExceeded) {
			httpx.WriteError(w, r, forgeError(err))
			return
		}
		httpx.WriteError(w, r, badGateway(err, fmt.Sprintf("%s registered the %s, but OakAssistant could not fetch its credentials from %s. "+
			"Check that this server can reach %s, then reload this page to try again.", p.Name, p.Identity, p.Name, p.Name)))
		return
	}
	c, created, err := a.storeRegistered(r.Context(), p, pend, got)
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

// storeRegistered writes what the platform handed out into the connection
// the registration named, or into a new one when it named none or that one
// is gone.
func (a *API) storeRegistered(ctx context.Context, p forge.Platform, pend pendingRegistration, got forge.Registered) (c forge.Connection, created bool, err error) {
	name := strings.TrimSpace(got.Name)
	if workflow.ConnectionNameProblem(name) != "" {
		name = cmp.Or(p.Identity, p.Name)
	}
	cfg := normalizeConfig(got.Config)
	if err := a.validateConnection(p, name, pend.baseURL, cfg, got.Secret, true); err != nil {
		a.log.WarnContext(ctx, "the platform handed out credentials the driver refuses", "kind", p.Kind, "err", err)
		return c, false, httpx.Errorf(http.StatusBadGateway, httpx.CodeUnavailable,
			"%s answered with a %s OakAssistant cannot use. %s", p.Name, p.Identity, startAgain(p))
	}
	if pend.connectionID != "" {
		patch := forge.ConnectionPatch{Config: &cfg, Secret: got.Secret, Handle: pend.handle}
		c, err = a.opts.Forges.UpdateConnection(ctx, pend.connectionID, patch)
		if err != nil && !errors.Is(err, forge.ErrConnectionNotFound) {
			return c, false, storeError(err)
		}
		if err == nil && got.State != nil {
			// What the platform reported comes after the patch, which
			// clears the state of the credentials it replaced.
			if err := a.opts.Forges.UpdateState(ctx, c.ID, func(json.RawMessage) (json.RawMessage, error) { return got.State, nil }); err != nil {
				return c, false, storeError(err)
			}
			c.State = got.State
		}
	}
	if pend.connectionID == "" || err != nil {
		in := forge.ConnectionInput{Name: name, Kind: p.Kind, BaseURL: pend.baseURL, Config: cfg, Secret: got.Secret,
			Handle: deref(pend.handle), State: got.State}
		c, err = a.opts.Forges.CreateConnection(ctx, in)
		if errors.Is(err, forge.ErrDuplicate) {
			// The config (for GitHub the App's id) tells two registrations
			// of one name apart.
			in.Name = strings.TrimSpace(name + " " + configSuffix(p, cfg))
			c, err = a.opts.Forges.CreateConnection(ctx, in)
		}
		if err != nil {
			return c, false, storeError(err)
		}
		created = true
	}
	return c, created, nil
}

// configSuffix joins the config values in the platform's field order.
func configSuffix(p forge.Platform, cfg map[string]string) string {
	var parts []string
	for _, f := range p.Fields {
		if v := cfg[f.Key]; v != "" {
			parts = append(parts, v)
		}
	}
	return strings.Join(parts, " ")
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
