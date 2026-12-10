package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/robertjndw/oakestra-oakassistant/internal/fakeforge"
	"github.com/robertjndw/oakestra-oakassistant/internal/httpx"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		slog.Error("oas-fakeforge failed", "err", err)
		os.Exit(1)
	}
}

// envPrefix turns flag -data-dir into OAS_FAKEFORGE_DATA_DIR.
const envPrefix = "OAS_FAKEFORGE_"

type flags struct {
	listen  string
	owner   string
	repo    string
	model   string
	judge   string
	dataDir string
}

// parseFlags reads args with defaults taken from the environment through
// lookup, so compose can configure the fake without a command line.
func parseFlags(args []string, lookup func(string) (string, bool)) (flags, error) {
	var f flags
	fs := flag.NewFlagSet("oas-fakeforge", flag.ContinueOnError)
	fs.StringVar(&f.listen, "listen", ":10040", "listen address for the API, git, model and control routes")
	fs.StringVar(&f.owner, "owner", "demo-org", "account the seeded repository belongs to and the App is installed on")
	fs.StringVar(&f.repo, "repo", "app", "name of the seeded repository")
	fs.StringVar(&f.model, "model", "fake-model", "the chat model the fake model server lists")
	fs.StringVar(&f.judge, "decision-model", "fake-judge", "the decision model the fake model server lists and answers on /v1/systemone and /v1/decisions; empty serves none")
	fs.StringVar(&f.dataDir, "data-dir", "", "directory to make a fresh scratch directory for the git repositories in, removed at exit (the system's temporary directory when empty)")
	var envErrs []error
	fs.VisitAll(func(fl *flag.Flag) {
		key := envPrefix + strings.ToUpper(strings.ReplaceAll(fl.Name, "-", "_"))
		if v, ok := lookup(key); ok {
			if err := fs.Set(fl.Name, v); err != nil {
				envErrs = append(envErrs, fmt.Errorf("%s: %w", key, err))
			}
		}
	})
	if err := errors.Join(envErrs...); err != nil {
		return flags{}, err
	}
	if err := fs.Parse(args); err != nil {
		return flags{}, err
	}
	return f, nil
}

func run(args []string) error {
	f, err := parseFlags(args, os.LookupEnv)
	if err != nil {
		return err
	}
	logger := httpx.NewLogger(slog.LevelInfo)
	slog.SetDefault(logger)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	srv, err := fakeforge.New(ctx, fakeforge.Options{Owner: f.owner, Name: f.repo, Model: f.model,
		DecisionModel: f.judge, DataDir: f.dataDir})
	if err != nil {
		return err
	}
	defer srv.Close()
	// The App key and the model key are only served by the control API,
	// never logged.
	logger.Info("starting oas-fakeforge", "listen", f.listen, "repository", f.owner+"/"+f.repo, "model", f.model, "decision_model", f.judge,
		"app_id", fakeforge.AppID, "api_path", fakeforge.APIPath, "model_path", fakeforge.ModelPath)
	return httpx.Serve(ctx, f.listen, httpx.Chain(srv.Handler(), httpx.RequestIDs, httpx.Logging(logger), httpx.Recover))
}
