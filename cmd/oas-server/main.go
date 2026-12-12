package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/api"
	"github.com/robertjndw/oakestra-oakassistant/internal/auth"
	"github.com/robertjndw/oakestra-oakassistant/internal/config"
	"github.com/robertjndw/oakestra-oakassistant/internal/features"
	"github.com/robertjndw/oakestra-oakassistant/internal/features/enrich"
	"github.com/robertjndw/oakestra-oakassistant/internal/features/prreview"
	"github.com/robertjndw/oakestra-oakassistant/internal/features/triage"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge/github"
	"github.com/robertjndw/oakestra-oakassistant/internal/httpx"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobs"
	"github.com/robertjndw/oakestra-oakassistant/internal/llm"
	"github.com/robertjndw/oakestra-oakassistant/internal/oakestra"
	"github.com/robertjndw/oakestra-oakassistant/internal/poller"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	if err := run(); err != nil {
		slog.Error("oas-server failed", "err", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	logger := httpx.NewLogger(cfg.LogLevel)
	slog.SetDefault(logger)
	logger.Info("starting oas-server", "version", version, "listen", cfg.Listen,
		"admin_listen", cfg.AdminListen, "oakestra", cfg.Oakestra.API, "admin_auth", cfg.AdminAuth)
	for _, w := range cfg.Warnings() {
		logger.Warn(w)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	db, err := store.Open(ctx, cfg.DataDir)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()

	box, err := store.NewSecretBox(cfg.SecretKey.Bytes())
	if err != nil {
		return err
	}
	if err := seedSettings(ctx, db, cfg); err != nil {
		return err
	}

	oakOpts := oakestra.OptionsFromConfig(cfg)
	oakOpts.Logger = logger
	oak, err := oakestra.New(oakOpts)
	if err != nil {
		return err
	}
	go checkOakestra(ctx, oak, logger)

	forges := forge.NewStore(db, box)
	factory := forge.NewFactory(forges, map[forge.Kind]forge.Driver{forge.KindGitHub: github.Driver}, nil, logger)
	var introspector *auth.Introspector
	if cfg.AdminAuth == config.AdminAuthIntrospect {
		introspector = auth.NewIntrospector(cfg.AuthURL, nil)
	}
	endpoints := llm.NewEndpointStore(db, box)
	registry := features.Builtin(prreview.New(), triage.New(), enrich.New())
	jobMgr := jobs.New(jobs.Options{
		DB: db, Repos: forges, Forges: factory, Features: registry, Oakestra: oak, LLM: endpoints,
		PublicURL: cfg.PublicURL, AppName: cfg.AppName, AppNS: cfg.AppNS,
		DefaultRunnerImage: cfg.RunnerImage, Logger: logger,
	})
	// The poller is built before the admin API, which triggers a poll when a
	// setup step is verified; its events become jobs through the job sink.
	p := poller.New(poller.Options{DB: db, Repos: forges, Forges: factory,
		Sink: jobMgr.Sink(), Logger: logger})
	admin := api.New(api.Options{
		DB: db, Forges: forges, Factory: factory,
		LLM: endpoints, Oakestra: oak, Poller: p, PublicURL: cfg.PublicURL,
		Features: registry, Jobs: jobMgr, TestRuns: jobMgr,
		AppRegistrationURL: github.AppRegistrationURL,
		AppManifest:        github.AppManifest,
		ConvertAppManifest: func(ctx context.Context, baseURL, code string) (forge.RegisteredApp, error) {
			return github.ConvertManifest(ctx, nil, baseURL, code)
		},
		AuthMode: cfg.AdminAuth, Introspector: introspector, Logger: logger,
	})

	// Both listeners, the poller and the job loop share one context: whichever stops
	// first (a signal, a listener that cannot bind) stops the others, and each
	// finishes its bounded shutdown before the database closes.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	errs := make(chan error, 4)
	go func() { errs <- httpx.Serve(ctx, cfg.Listen, publicHandler(db, jobMgr.Handler(), logger)) }()
	go func() { errs <- httpx.Serve(ctx, cfg.AdminListen, adminHandler(admin, logger)) }()
	go func() { errs <- p.Run(ctx) }()
	go func() { errs <- jobMgr.Run(ctx) }()

	var all []error
	for range 4 {
		if err := <-errs; err != nil {
			all = append(all, err)
		}
		cancel()
	}
	logger.Info("oas-server stopped")
	return errors.Join(all...)
}

// seedSettings stores the env values that only seed a runtime setting, so
// the Settings page owns them from the first start on.
func seedSettings(ctx context.Context, db *store.DB, cfg config.Config) error {
	if _, ok, err := store.GetSettingAs[string](ctx, db, store.SettingRunnerImage); err != nil || ok {
		return err
	}
	return store.PutSetting(ctx, db, store.SettingRunnerImage, cfg.RunnerImage)
}

// publicHandler serves the health probes and the job API for runner
// containers. Nothing else is routed here, so the admin API cannot be
// reached on the public port.
func publicHandler(db *store.DB, jobAPI http.Handler, logger *slog.Logger) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /healthz", httpx.Healthz(version))
	mux.Handle(jobapi.PathPrefix, jobAPI)
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		if err := db.PingContext(r.Context()); err != nil {
			httpx.WriteError(w, r, httpx.Unavailable("database unavailable").Wrap(err))
			return
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]string{"status": "ready"})
	})
	mux.HandleFunc("/", notFound)
	return httpx.Chain(mux, httpx.RequestIDs, httpx.Logging(logger), httpx.Recover)
}

func adminHandler(admin *api.API, logger *slog.Logger) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /healthz", httpx.Healthz(version))
	mux.Handle(api.Prefix+"/", admin.Handler())
	mux.HandleFunc("/", notFound)
	return httpx.Chain(mux, httpx.RequestIDs, httpx.Logging(logger), httpx.Recover)
}

func notFound(w http.ResponseWriter, r *http.Request) {
	httpx.WriteError(w, r, httpx.NotFound("no route %s %s", r.Method, r.URL.Path))
}

// checkOakestra only logs: the server must come up without Oakestra, and
// jobs wait until it is reachable. Listing applications needs a login, so
// it checks the credentials, not just the network.
func checkOakestra(ctx context.Context, oak oakestra.Client, logger *slog.Logger) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if _, err := oak.GetApplications(ctx); err != nil {
		logger.Warn("Oakestra is not reachable with the configured account yet; jobs wait until it is", "err", err)
		return
	}
	logger.Info("Oakestra reachable with the configured account")
}
