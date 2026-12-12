package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/auth"
	"github.com/robertjndw/oakestra-oakassistant/internal/config"
	"github.com/robertjndw/oakestra-oakassistant/internal/features"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/httpx"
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
	DB      *store.DB
	Forges  *forge.Store
	Factory *forge.Factory
	// AppRegistrationURL builds the pre-filled GitHub App registration URL
	// for a GitHub API base URL, an optional organization, an optional App
	// name ("" for the forge's suggestion) and whether other accounts may
	// install the App. Nil makes the route answer 503.
	AppRegistrationURL func(baseURL, org, name string, public bool) (string, error)
	// AppManifest builds the form of the forge's App manifest flow and
	// ConvertAppManifest exchanges the code that flow ends with for the
	// App's credentials. The two routes answer 503 unless both are set.
	AppManifest        func(baseURL, org, name string, public bool, redirectURL, state string) (forge.AppRegistration, error)
	ConvertAppManifest func(ctx context.Context, baseURL, code string) (forge.RegisteredApp, error)

	// LLM stores the LLM endpoints.
	LLM *llm.EndpointStore
	// Oakestra is the client the setup checklist verifies.
	Oakestra oakestra.Client
	// Poller polls a repository on demand when its setup step is verified;
	// nil skips that.
	Poller RepositoryPoller
	// PublicURL is OAS_PUBLIC_URL, which the setup checklist verifies.
	PublicURL string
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

	// Features is the feature registry; features.Builtin() when nil.
	Features *features.Registry
	// Jobs serves the job routes; they answer 503 when nil.
	Jobs JobService

	AuthMode     config.AdminAuthMode
	Introspector *auth.Introspector
	Logger       *slog.Logger
}

// API is the admin API.
type API struct {
	opts  Options
	log   *slog.Logger
	setup *setupState
	reg   *features.Registry
	// manifests are the App registrations waiting to come back.
	manifests manifestStates
}

// New returns the admin API.
func New(o Options) *API {
	a := &API{opts: o, log: o.Logger, setup: &setupState{}, reg: o.Features}
	if a.log == nil {
		a.log = slog.Default()
	}
	if a.reg == nil {
		a.reg = features.Builtin()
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
	mux.HandleFunc("GET "+Prefix+"/features", a.listFeatures)

	mux.HandleFunc("GET "+Prefix+"/connections", a.listConnections)
	write("POST "+Prefix+"/connections", a.createConnection)
	// Admin only although it changes nothing: it only helps creating an
	// App, which only admins do. The literal segment wins over {id}.
	write("GET "+Prefix+"/connections/github-app-url", a.githubAppURL)
	write("POST "+Prefix+"/connections/github-app-manifest", a.startGitHubAppManifest)
	write("POST "+Prefix+"/connections/github-app-manifest/complete", a.completeGitHubAppManifest)
	mux.HandleFunc("GET "+Prefix+"/connections/{id}", a.getConnection)
	write("PATCH "+Prefix+"/connections/{id}", a.updateConnection)
	write("DELETE "+Prefix+"/connections/{id}", a.deleteConnection)
	// sync and verify write nothing the UI could not, but they make the
	// server call the forge with the App's credentials.
	write("POST "+Prefix+"/connections/{id}/sync", a.syncConnection)
	write("POST "+Prefix+"/connections/{id}/verify", a.verifyConnection)

	a.jobRoutes(mux, write)

	mux.HandleFunc("GET "+Prefix+"/repositories", a.listRepositories)
	write("POST "+Prefix+"/repositories", a.createRepository)
	mux.HandleFunc("GET "+Prefix+"/repositories/{id}", a.getRepository)
	write("PATCH "+Prefix+"/repositories/{id}", a.updateRepository)
	write("DELETE "+Prefix+"/repositories/{id}", a.deleteRepository)
	write("POST "+Prefix+"/repositories/{id}/verify", a.verifyRepository)
	mux.HandleFunc("GET "+Prefix+"/repositories/{id}/outcomes/{feature}", a.repositoryOutcomes)
	// Admin only although it changes nothing: it reads the forge with the
	// App's credentials, for pickers only admins can use.
	write("GET "+Prefix+"/repositories/{id}/labels", a.repositoryLabels)
	a.backfillRoutes(write)

	a.llmRoutes(mux, write)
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

func (a *API) listFeatures(w http.ResponseWriter, _ *http.Request) {
	httpx.WriteJSON(w, http.StatusOK, a.reg.List())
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
// new to GitHub Apps. Raw API errors never reach the client; the cause is
// logged for 5xx answers.
func forgeError(err error) error {
	if rl, ok := forge.AsRateLimit(err); ok {
		return httpx.Unavailable("the forge asked us to slow down; try again after %s", rl.RetryAt.UTC().Format(time.RFC3339)).Wrap(err)
	}
	switch {
	case errors.Is(err, context.Canceled):
		return err
	case errors.Is(err, context.DeadlineExceeded):
		return httpx.Errorf(http.StatusGatewayTimeout, httpx.CodeUnavailable, "the forge did not answer in time; try again").Wrap(err)
	case errors.Is(err, store.ErrUnseal):
		return httpx.Unprocessable("the stored private key cannot be decrypted (was OAS_SECRET_KEY changed?); enter the private key again")
	case errors.Is(err, forge.ErrUnauthorized):
		return badGateway(err, "GitHub rejected the App credentials. Check the App ID and private key under Settings > Developer settings > GitHub Apps > your app.")
	case errors.Is(err, forge.ErrForbidden):
		return badGateway(err, "The App lacks a permission it needs. Check Settings > Developer settings > GitHub Apps > your app > Permissions & events.")
	case errors.Is(err, forge.ErrNotInstalled):
		return httpx.Conflict("The App is not installed on any account yet. Install it from Settings > Developer settings > GitHub Apps > your app > Install App.")
	case errors.Is(err, forge.ErrNotFound):
		return badGateway(err, "The forge answered not found. Check the base URL of the connection.")
	}
	return badGateway(err, "The forge could not be reached or answered with an error. Check the base URL and try again later.")
}

func badGateway(err error, msg string) error {
	return httpx.Errorf(http.StatusBadGateway, httpx.CodeUnavailable, "%s", msg).Wrap(err)
}

// buildFailure is the check shown when a connection's Forge cannot even be
// built (bad stored key, unknown kind). The cause is logged, not shown.
func (a *API) buildFailure(ctx context.Context, connID string, err error) forge.Check {
	a.log.WarnContext(ctx, "cannot build forge for connection", "connection", connID, "err", err)
	c := forge.Check{ID: forge.CheckCredentials,
		Message: "The connection's App ID or private key cannot be used.",
		Hint:    "Open the connection and enter the App ID and private key again. Both are on GitHub under Settings > Developer settings > GitHub Apps > your app: the App ID on the General page, a new key under Credentials > Key pairs."}
	if errors.Is(err, store.ErrUnseal) {
		c.Message = "The stored private key cannot be decrypted, most likely because OAS_SECRET_KEY changed."
		c.Hint = "Open the connection and paste the private key again."
	}
	return c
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
