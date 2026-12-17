package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/httpx"
	"github.com/robertjndw/oakestra-oakassistant/internal/integrations"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
)

// integrationTestTimeout bounds the test route, so a service that hangs
// does not hold the UI's request.
const integrationTestTimeout = 20 * time.Second

// integrationTestMessage is what the test route sends to a chat service.
const integrationTestMessage = "Test message from OakAssistant: this integration works."

// integrationJSON is an integration as the UI sees it. The secret is never
// part of it; has_secret says whether one is stored.
type integrationJSON struct {
	ID                  string `json:"id"`
	Name                string `json:"name"`
	Kind                string `json:"kind"`
	BaseURL             string `json:"base_url"`
	Auth                string `json:"auth"`
	Username            string `json:"username"`
	HeaderName          string `json:"header_name"`
	HasSecret           bool   `json:"has_secret"`
	AllowPrivateNetwork bool   `json:"allow_private_network"`
	CreatedAt           int64  `json:"created_at"`
	UpdatedAt           int64  `json:"updated_at"`
}

func integrationView(i integrations.Integration) integrationJSON {
	return integrationJSON{
		ID: i.ID, Name: i.Name, Kind: string(i.Kind), BaseURL: i.BaseURL, Auth: string(i.Auth),
		Username: i.Username, HeaderName: i.HeaderName, HasSecret: i.HasSecret,
		AllowPrivateNetwork: i.AllowPrivateNetwork,
		CreatedAt:           store.Millis(i.CreatedAt), UpdatedAt: store.Millis(i.UpdatedAt),
	}
}

// integrationError maps the integrations store's errors to HTTP errors;
// anything else is a 500 whose cause is logged, not sent.
func integrationError(err error) error {
	if fe, ok := errors.AsType[*integrations.FieldError](err); ok {
		return fieldError(fe.Field, "%s", fe.Message)
	}
	switch {
	case errors.Is(err, integrations.ErrNotFound):
		return httpx.NotFound("integration not found")
	case errors.Is(err, integrations.ErrExists):
		return httpx.Conflict("an integration with this name exists already")
	case errors.Is(err, store.ErrUnseal):
		return httpx.Unprocessable("the stored secret cannot be decrypted (was OAS_SECRET_KEY changed?); enter the secret again")
	}
	return err
}

// integrationUsers is the workflows that name the integration, "" ones
// left out; none when the options carry no source (yet).
func (a *API) integrationUsers(ctx context.Context, name string) ([]string, error) {
	if a.opts.IntegrationUsers == nil {
		return nil, nil
	}
	return a.opts.IntegrationUsers(ctx, name)
}

func errIntegrationInUse(name string, users []string) error {
	return httpx.Conflict("workflows still use the integration %q: %s; change them first", name, strings.Join(users, ", "))
}

func (a *API) integrationRoutes(mux *http.ServeMux, write func(string, http.HandlerFunc)) {
	mux.HandleFunc("GET "+Prefix+"/integrations", a.guardIntegrations(a.listIntegrations))
	write("POST "+Prefix+"/integrations", a.guardIntegrations(a.createIntegration))
	mux.HandleFunc("GET "+Prefix+"/integrations/{id}", a.guardIntegrations(a.getIntegration))
	write("PATCH "+Prefix+"/integrations/{id}", a.guardIntegrations(a.updateIntegration))
	write("DELETE "+Prefix+"/integrations/{id}", a.guardIntegrations(a.deleteIntegration))
	// test makes the server call the service with its credential.
	write("POST "+Prefix+"/integrations/{id}/test", a.guardIntegrations(a.testIntegration))
}

// guardIntegrations answers 503 while the options carry no store.
func (a *API) guardIntegrations(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if a.opts.Integrations == nil || a.opts.IntegrationClient == nil {
			httpx.WriteError(w, r, httpx.Unavailable("integrations are not available"))
			return
		}
		h(w, r)
	}
}

func (a *API) listIntegrations(w http.ResponseWriter, r *http.Request) {
	is, err := a.opts.Integrations.List(r.Context())
	if err != nil {
		httpx.WriteError(w, r, integrationError(err))
		return
	}
	out := make([]integrationJSON, 0, len(is))
	for _, i := range is {
		out = append(out, integrationView(i))
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

func (a *API) getIntegration(w http.ResponseWriter, r *http.Request) {
	i, err := a.opts.Integrations.Get(r.Context(), r.PathValue("id"))
	if err != nil {
		httpx.WriteError(w, r, integrationError(err))
		return
	}
	httpx.WriteJSON(w, http.StatusOK, integrationView(i))
}

type createIntegrationBody struct {
	Name                string `json:"name"`
	Kind                string `json:"kind"`
	BaseURL             string `json:"base_url"`
	Auth                string `json:"auth"`
	Username            string `json:"username"`
	HeaderName          string `json:"header_name"`
	Secret              string `json:"secret"`
	AllowPrivateNetwork bool   `json:"allow_private_network"`
}

func (a *API) createIntegration(w http.ResponseWriter, r *http.Request) {
	var b createIntegrationBody
	if err := httpx.ReadJSON(r, &b); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	i, err := a.opts.Integrations.Create(r.Context(), integrations.Input{
		Name: strings.TrimSpace(b.Name), Kind: integrations.Kind(strings.TrimSpace(b.Kind)),
		BaseURL: normalizeBaseURL(strings.TrimSpace(b.BaseURL)), Auth: integrations.Auth(strings.TrimSpace(b.Auth)),
		Username: strings.TrimSpace(b.Username), HeaderName: strings.TrimSpace(b.HeaderName),
		Secret: integrations.Secret(strings.TrimSpace(b.Secret)), AllowPrivateNetwork: b.AllowPrivateNetwork,
	})
	if err != nil {
		httpx.WriteError(w, r, integrationError(err))
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, integrationView(i))
}

type updateIntegrationBody struct {
	Name                *string `json:"name"`
	BaseURL             *string `json:"base_url"`
	Auth                *string `json:"auth"`
	Username            *string `json:"username"`
	HeaderName          *string `json:"header_name"`
	Secret              *string `json:"secret"`
	AllowPrivateNetwork *bool   `json:"allow_private_network"`
}

func (a *API) updateIntegration(w http.ResponseWriter, r *http.Request) {
	var b updateIntegrationBody
	if err := httpx.ReadJSON(r, &b); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	ctx := r.Context()
	cur, err := a.opts.Integrations.Get(ctx, r.PathValue("id"))
	if err != nil {
		httpx.WriteError(w, r, integrationError(err))
		return
	}
	trim := func(p *string) *string {
		if p == nil {
			return nil
		}
		s := strings.TrimSpace(*p)
		return &s
	}
	p := integrations.Patch{
		Name: trim(b.Name), BaseURL: trim(b.BaseURL), Username: trim(b.Username), HeaderName: trim(b.HeaderName),
		AllowPrivateNetwork: b.AllowPrivateNetwork,
	}
	if p.BaseURL != nil {
		*p.BaseURL = normalizeBaseURL(*p.BaseURL)
	}
	if s := trim(b.Auth); s != nil {
		au := integrations.Auth(*s)
		p.Auth = &au
	}
	if s := trim(b.Secret); s != nil {
		sec := integrations.Secret(*s)
		p.Secret = &sec
	}
	// Workflows name an integration, so a rename would break them silently.
	if p.Name != nil && *p.Name != cur.Name {
		users, err := a.integrationUsers(ctx, cur.Name)
		if err != nil {
			httpx.WriteError(w, r, err)
			return
		}
		if len(users) > 0 {
			httpx.WriteError(w, r, errIntegrationInUse(cur.Name, users))
			return
		}
	}
	i, err := a.opts.Integrations.Update(ctx, cur.ID, p)
	if err != nil {
		httpx.WriteError(w, r, integrationError(err))
		return
	}
	httpx.WriteJSON(w, http.StatusOK, integrationView(i))
}

func (a *API) deleteIntegration(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	cur, err := a.opts.Integrations.Get(ctx, r.PathValue("id"))
	if err != nil {
		httpx.WriteError(w, r, integrationError(err))
		return
	}
	users, err := a.integrationUsers(ctx, cur.Name)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	if len(users) > 0 {
		httpx.WriteError(w, r, errIntegrationInUse(cur.Name, users))
		return
	}
	if err := a.opts.Integrations.Delete(ctx, cur.ID); err != nil {
		httpx.WriteError(w, r, integrationError(err))
		return
	}
	httpx.NoContent(w)
}

type testIntegrationBody struct {
	// Path is the path a KindHTTP integration is sent a GET to; empty for
	// the base URL itself. Chat kinds ignore it.
	Path string `json:"path"`
}

// integrationTestJSON is the result of the test route. It carries a status
// and a sentence, never the service's answer: the body could hold anything,
// including what the credential gives access to.
type integrationTestJSON struct {
	OK      bool   `json:"ok"`
	Status  int    `json:"status,omitempty"`
	Message string `json:"message"`
}

func (a *API) testIntegration(w http.ResponseWriter, r *http.Request) {
	var b testIntegrationBody
	if r.Body != http.NoBody && r.ContentLength != 0 {
		if err := httpx.ReadJSON(r, &b); err != nil {
			httpx.WriteError(w, r, err)
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), integrationTestTimeout)
	defer cancel()
	it, err := a.opts.Integrations.Get(ctx, r.PathValue("id"))
	if err != nil {
		httpx.WriteError(w, r, integrationError(err))
		return
	}
	out := integrationTestJSON{OK: true}
	if it.Kind.IsChat() {
		err = a.opts.IntegrationClient.SendMessage(ctx, it, integrationTestMessage)
		out.Message = "The test message was posted."
	} else {
		var resp integrations.Response
		resp, err = a.opts.IntegrationClient.Do(ctx, it, integrations.Request{Method: http.MethodGet, Path: strings.TrimSpace(b.Path)})
		out.Status = resp.Status
		out.Message = "The service answered with " + strconv.Itoa(resp.Status) + " " + http.StatusText(resp.Status) + "."
	}
	if err != nil {
		ie, ok := errors.AsType[*integrations.Error](err)
		if !ok {
			// The store failed or the secret cannot be opened; the cause is
			// logged by WriteError, not sent.
			httpx.WriteError(w, r, integrationError(err))
			return
		}
		out.OK, out.Message = false, ie.Error()
		if ie.Status != 0 {
			out.Status = ie.Status
		}
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}
