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
	"github.com/robertjndw/oakestra-oakassistant/internal/decider"
	"github.com/robertjndw/oakestra-oakassistant/internal/engine"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge/github"
	"github.com/robertjndw/oakestra-oakassistant/internal/httpx"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobs"
	"github.com/robertjndw/oakestra-oakassistant/internal/legacyimport"
	"github.com/robertjndw/oakestra-oakassistant/internal/llm"
	"github.com/robertjndw/oakestra-oakassistant/internal/oakestra"
	"github.com/robertjndw/oakestra-oakassistant/internal/poller"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
	agentstep "github.com/robertjndw/oakestra-oakassistant/internal/steps/agent"
	enrichstep "github.com/robertjndw/oakestra-oakassistant/internal/steps/enrich"
	fixstep "github.com/robertjndw/oakestra-oakassistant/internal/steps/fix"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps/forgeact"
	reviewstep "github.com/robertjndw/oakestra-oakassistant/internal/steps/review"
	triagestep "github.com/robertjndw/oakestra-oakassistant/internal/steps/triage"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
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
	// One line per platform adapter; everything else learns about the
	// platforms from the drivers.
	factory := forge.NewFactory(forges, nil, logger, github.Driver)
	var introspector *auth.Introspector
	if cfg.AdminAuth == config.AdminAuthIntrospect {
		introspector = auth.NewIntrospector(cfg.AuthURL, nil)
	}
	endpoints := llm.NewEndpointStore(db, box)
	jobMgr := jobs.New(jobs.Options{
		DB: db, Repos: forges, Forges: factory, Oakestra: oak, LLM: endpoints,
		PublicURL: cfg.PublicURL, AppName: cfg.AppName, AppNS: cfg.AppNS,
		DefaultRunnerImage: cfg.RunnerImage, Logger: logger,
	})
	reg, err := stepRegistry()
	if err != nil {
		return err
	}
	// The engine owns every job it queues; New registers it with the job
	// manager before anything runs.
	eng := engine.New(engine.Options{DB: db, Jobs: jobMgr, Repos: forges, Forges: factory, Steps: reg,
		Decider: decider.New(decider.Options{Endpoints: endpoints, Logger: logger}), Logger: logger})
	// The import of the fixed features' settings runs before anything that
	// could act on a repository: the poller, the engine and the job loop
	// start only after it committed (or found it done).
	if _, err := legacyimport.Run(ctx, legacyimport.Options{DB: db, Repos: forges, Engine: eng, Logger: logger}); err != nil {
		return err
	}
	// The poller is built before the admin API, which triggers a poll when a
	// setup step is verified; its events go to the engine.
	p := poller.New(poller.Options{DB: db, Repos: forges, Forges: factory,
		Sink: eng.Sink(), Logger: logger})
	admin := api.New(api.Options{
		DB: db, Forges: forges, Factory: factory,
		LLM: endpoints, Oakestra: oak, Poller: p, PublicURL: cfg.PublicURL,
		Engine: eng, Jobs: jobMgr, FeatureOutcomes: jobMgr, TestRuns: testRuns{eng, jobMgr},
		AuthMode: cfg.AdminAuth, Introspector: introspector, Logger: logger,
	})

	// Both listeners, the poller, the job loop and the engine share one
	// context: whichever stops first (a signal, a listener that cannot
	// bind) stops the others, and each finishes its bounded shutdown (the
	// engine waits for the advances and outcome checks it started) before
	// the database closes.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	errs := make(chan error, 5)
	go func() { errs <- httpx.Serve(ctx, cfg.Listen, publicHandler(db, jobMgr.Handler(), logger)) }()
	go func() { errs <- httpx.Serve(ctx, cfg.AdminListen, adminHandler(admin, logger)) }()
	go func() { errs <- p.Run(ctx) }()
	go func() { errs <- jobMgr.Run(ctx) }()
	go func() { errs <- eng.Run(ctx) }()

	var all []error
	for range 5 {
		if err := <-errs; err != nil {
			all = append(all, err)
		}
		cancel()
	}
	logger.Info("oas-server stopped")
	return errors.Join(all...)
}

// stepRegistry holds every step type the server implements; its catalog is
// what workflows are validated against.
func stepRegistry() (*steps.Registry, error) {
	reg := steps.NewRegistry(workflow.Builtin())
	for _, register := range []func(*steps.Registry) error{
		reviewstep.Register,
		func(r *steps.Registry) error { return triagestep.Register(r, "") },
		enrichstep.Register,
		agentstep.Register,
		func(r *steps.Registry) error { return fixstep.Register(r, "") },
		forgeact.Register,
	} {
		if err := register(reg); err != nil {
			return nil, err
		}
	}
	return reg, nil
}

// testRuns completes the setup checklist's last step with a dry run of a
// workflow that ended done, or a dry-run job of the features that did
// before workflows replaced them, so an installation that completed the
// step keeps it.
type testRuns struct {
	eng  *engine.Engine
	jobs *jobs.Manager
}

func (t testRuns) SuccessfulDryRun(ctx context.Context) (bool, error) {
	if ok, err := t.eng.SuccessfulDryRun(ctx); err != nil || ok {
		return ok, err
	}
	return t.jobs.SuccessfulDryRun(ctx)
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
