package api

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/auth"
	"github.com/robertjndw/oakestra-oakassistant/internal/config"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/httpx"
	"github.com/robertjndw/oakestra-oakassistant/internal/integrations"
	"github.com/robertjndw/oakestra-oakassistant/internal/llm"
	"github.com/robertjndw/oakestra-oakassistant/internal/oakestra"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
)

// Prefix is where the admin API is mounted.
const Prefix = "/admin/v1"

// forgeTimeout bounds the calls that reach the forge (sync, verify), so a
// hanging forge does not hold the UI's request for the client's full
// timeout.
const forgeTimeout = 60 * time.Second

// Options are the dependencies of the admin API.
type Options struct {
	DB     *store.DB
	Forges *forge.Store
	// Factory holds the platform adapters; the platform routes, the
	// connection form's checks, the registration routes and the setup
	// steps' wording all come from the drivers registered there.
	Factory *forge.Factory
	// RegistrationClient completes registrations (forge.Registrar); nil
	// for each driver's default.
	RegistrationClient *http.Client

	// Integrations and IntegrationClient serve the integration routes,
	// which answer 503 while either is nil.
	Integrations      *integrations.Store
	IntegrationClient *integrations.Client
	// IntegrationUsers names the workflows that use the integration called
	// name; deleting or renaming one that is used is refused with their
	// names. Nil means none (nothing counts uses yet).
	IntegrationUsers func(ctx context.Context, name string) ([]string, error)

	// LLM stores the LLM endpoints.
	LLM *llm.EndpointStore
	// Oakestra is the client the setup checklist verifies.
	Oakestra oakestra.Client
	// Poller polls a repository on demand when its setup step is verified;
	// nil skips that.
	Poller RepositoryPoller
	// PublicURL is OAS_PUBLIC_URL, which the setup checklist verifies.
	PublicURL string
	// WebhookURL is OAS_WEBHOOK_URL, the base of webhook addresses shown
	// for triggers; PublicURL when empty.
	WebhookURL string
	// HTTPClient makes the public URL probe; a client with a 10 second
	// timeout when nil.
	HTTPClient *http.Client
	// TestRuns feeds the last setup step, which stays todo when nil.
	TestRuns TestRunSource
	// SetupCacheTTL is how long setup verifications are reused;
	// DefaultSetupCacheTTL when zero.
	SetupCacheTTL time.Duration
	// Now is the clock of the setup cache and the outcome window;
	// time.Now when nil.
	Now func() time.Time

	// Jobs serves the job routes; they answer 503 when nil.
	Jobs JobService
	// Engine stores and runs workflows; the workflow and run routes
	// answer 503 when nil.
	Engine Engine
	// FeatureOutcomes reads the outcomes the fixed features stored on
	// their jobs before workflows took over, so a workflow's statistics
	// keep them; nil leaves them out.
	FeatureOutcomes FeatureOutcomeSource

	AuthMode     config.AdminAuthMode
	Introspector *auth.Introspector
	Logger       *slog.Logger
}

// API is the admin API.
type API struct {
	opts  Options
	log   *slog.Logger
	setup *setupState
	// registrations are the registrations waiting to come back.
	registrations registrationStates
}

// New returns the admin API.
func New(o Options) *API {
	a := &API{opts: o, log: o.Logger, setup: &setupState{}}
	if a.log == nil {
		a.log = slog.Default()
	}
	return a
}

// Handler serves every route below Prefix.
func (a *API) Handler() http.Handler {
	mux := http.NewServeMux()
	// Every admin write can change what the setup checklist sees, so it
	// drops the cached verifications once it ran.
	write := func(pattern string, h http.HandlerFunc) {
		mux.Handle(pattern, auth.RequireAdmin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			h(w, r)
			a.setup.invalidate()
		})))
	}

	mux.HandleFunc("GET "+Prefix+"/me", a.me)
	mux.HandleFunc("GET "+Prefix+"/import", a.importReport)

	mux.HandleFunc("GET "+Prefix+"/platforms", a.listPlatforms)
	mux.HandleFunc("GET "+Prefix+"/connections", a.listConnections)
	write("POST "+Prefix+"/connections", a.createConnection)
	// Admin only although it changes nothing: it only helps registering
	// the addon on a platform, which only admins do. The literal segment
	// wins over {id}.
	write("GET "+Prefix+"/connections/registration-url", a.registrationURL)
	write("POST "+Prefix+"/connections/registration", a.startRegistration)
	write("POST "+Prefix+"/connections/registration/complete", a.completeRegistration)
	mux.HandleFunc("GET "+Prefix+"/connections/{id}", a.getConnection)
	write("PATCH "+Prefix+"/connections/{id}", a.updateConnection)
	write("DELETE "+Prefix+"/connections/{id}", a.deleteConnection)
	// sync and verify write nothing the UI could not, but they make the
	// server call the forge with the connection's credentials.
	write("POST "+Prefix+"/connections/{id}/sync", a.syncConnection)
	write("POST "+Prefix+"/connections/{id}/verify", a.verifyConnection)

	a.jobRoutes(mux, write)
	a.workflowRoutes(mux, write)
	a.runRoutes(mux, write)

	mux.HandleFunc("GET "+Prefix+"/repositories", a.listRepositories)
	write("POST "+Prefix+"/repositories", a.createRepository)
	mux.HandleFunc("GET "+Prefix+"/repositories/{id}", a.getRepository)
	write("PATCH "+Prefix+"/repositories/{id}", a.updateRepository)
	write("DELETE "+Prefix+"/repositories/{id}", a.deleteRepository)
	write("POST "+Prefix+"/repositories/{id}/verify", a.verifyRepository)
	// Admin only although it changes nothing: it reads the forge with the
	// connection's credentials, for pickers only admins can use.
	write("GET "+Prefix+"/repositories/{id}/labels", a.repositoryLabels)

	a.llmRoutes(mux, write)
	a.integrationRoutes(mux, write)
	mux.HandleFunc("GET "+Prefix+"/settings", a.getSettings)
	write("PATCH "+Prefix+"/settings", a.patchSettings)
	a.setupRoutes(mux, func(h http.HandlerFunc) http.Handler { return auth.RequireAdmin(h) })

	// The catch-all also takes requests whose path exists with another
	// method; a JSON 404 is more useful to the UI than net/http's plain 405.
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		httpx.WriteError(w, r, httpx.NotFound("no route %s %s", r.Method, r.URL.Path))
	})
	return auth.Require(a.opts.AuthMode, a.opts.Introspector)(mux)
}

type meJSON struct {
	Username string `json:"username"`
	Admin    bool   `json:"admin"`
}

func (a *API) me(w http.ResponseWriter, r *http.Request) {
	u, _ := auth.UserFrom(r.Context())
	httpx.WriteJSON(w, http.StatusOK, meJSON{Username: u.Name, Admin: u.Admin})
}

// storeError maps the forge.Store errors to HTTP errors. Anything else is a
// 500 whose cause is logged, not sent.
func storeError(err error) error {
	switch {
	case errors.Is(err, forge.ErrConnectionNotFound):
		return httpx.NotFound("connection not found")
	case errors.Is(err, forge.ErrRepositoryNotFound):
		return httpx.NotFound("repository not found")
	case errors.Is(err, forge.ErrDuplicate):
		return httpx.Conflict("it exists already")
	case errors.Is(err, forge.ErrInUse):
		return httpx.Conflict("the connection still has repositories; delete them first")
	case errors.Is(err, forge.ErrUnknownLLMEndpoint):
		return httpx.Unprocessable("llm_endpoint_id names no LLM endpoint")
	}
	return err
}

// forgeError turns an error from a forge call into a message for people
// new to the forge, without platform hints. Raw API errors never reach the
// client; the cause is logged for 5xx answers.
func forgeError(err error) error { return forgeErrorHint(err, "") }

// connForgeError is forgeError with the hint of connection connID's
// platform (forge.Guide), which says where on the platform to fix it.
func (a *API) connForgeError(ctx context.Context, connID string, err error) error {
	return forgeErrorHint(err, a.hint(ctx, connID, err))
}

// hint is the platform hint for err on connection connID, "" when its
// driver has no Guide or nothing to say.
func (a *API) hint(ctx context.Context, connID string, err error) string {
	c, cerr := a.opts.Forges.GetConnection(context.WithoutCancel(ctx), connID)
	if cerr != nil {
		return ""
	}
	if g, ok := a.opts.Factory.Guide(c.Kind); ok {
		return g.Hint(err)
	}
	return ""
}

func forgeErrorHint(err error, hint string) error {
	with := func(msg, fallback string) string {
		return msg + " " + cmp.Or(hint, fallback)
	}
	if rl, ok := forge.AsRateLimit(err); ok {
		return httpx.Unavailable("the forge asked us to slow down; try again after %s", rl.RetryAt.UTC().Format(time.RFC3339)).Wrap(err)
	}
	switch {
	case errors.Is(err, context.Canceled):
		return err
	case errors.Is(err, context.DeadlineExceeded):
		return httpx.Errorf(http.StatusGatewayTimeout, httpx.CodeUnavailable, "the forge did not answer in time; try again").Wrap(err)
	case errors.Is(err, store.ErrUnseal):
		return httpx.Unprocessable("the connection's stored credentials cannot be decrypted (was OAS_SECRET_KEY changed?); open the connection and enter them again")
	case errors.Is(err, forge.ErrUnauthorized):
		return badGateway(err, with("The forge rejected the connection's credentials.", "Open the connection and check them."))
	case errors.Is(err, forge.ErrForbidden):
		return badGateway(err, with("The connection lacks a permission it needs.", "Check its permissions on the forge."))
	case errors.Is(err, forge.ErrNotInstalled):
		return httpx.Conflict("%s", with("The connection is not installed on any account yet.", "Install it on the account that holds your repositories."))
	case errors.Is(err, forge.ErrNotFound):
		return badGateway(err, "The forge answered not found. Check the base URL of the connection.")
	}
	return badGateway(err, "The forge could not be reached or answered with an error. Check the base URL and try again later.")
}

func badGateway(err error, msg string) error {
	return httpx.Errorf(http.StatusBadGateway, httpx.CodeUnavailable, "%s", msg).Wrap(err)
}

// buildFailure is the check shown when a connection's Forge cannot even be
// built (unusable stored secret, unknown kind). The cause is logged, not
// shown.
func (a *API) buildFailure(ctx context.Context, connID string, err error) forge.Check {
	a.log.WarnContext(ctx, "cannot build forge for connection", "connection", connID, "err", err)
	secret := "credentials"
	if c, cerr := a.opts.Forges.GetConnection(context.WithoutCancel(ctx), connID); cerr == nil {
		if p, ok := a.opts.Factory.Platform(c.Kind); ok && p.Secret.Label != "" {
			secret = strings.ToLower(p.Secret.Label)
		}
	}
	if errors.Is(err, store.ErrUnseal) {
		return forge.Check{ID: forge.CheckCredentials,
			Message: "The connection's stored " + secret + " cannot be decrypted, most likely because OAS_SECRET_KEY changed.",
			Hint:    "Open the connection and enter the " + secret + " again."}
	}
	return forge.Check{ID: forge.CheckCredentials,
		Message: "The connection's settings or " + secret + " cannot be used.",
		Hint: cmp.Or(a.hint(ctx, connID, forge.ErrUnusable),
			"Open the connection and enter its settings and "+secret+" again.")}
}

func optMillis(t time.Time) *int64 {
	if t.IsZero() {
		return nil
	}
	v := store.Millis(t)
	return &v
}

func fieldError(field, format string, args ...any) error {
	return httpx.Unprocessable("%s: %s", field, fmt.Sprintf(format, args...))
}
