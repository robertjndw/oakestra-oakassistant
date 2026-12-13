package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
	"github.com/robertjndw/oakestra-oakassistant/internal/runner"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

// Environment beyond the job API's three variables, for development and
// custom images. Every one is read and removed from the environment before
// anything else runs.
const (
	envWorkDir    = "OAS_RUNNER_WORKDIR"
	envSandboxDir = "OAS_RUNNER_SANDBOX_DIR"
	envLogLevel   = "OAS_RUNNER_LOG_LEVEL"
)

func main() {
	// The launcher runs as the sandbox user in front of every run command
	// and must keep the command's environment, so it is dispatched before
	// anything reads or changes it.
	if len(os.Args) > 1 && os.Args[1] == runner.SandboxExecCommand {
		os.Exit(runner.SandboxExec(os.Args[2:]))
	}
	// The file tools' helper is started through that launcher, already
	// confined and as the sandbox user; it has no job environment either.
	if len(os.Args) > 1 && os.Args[1] == runner.SandboxToolCommand {
		os.Exit(runner.SandboxTool(os.Args[2:]))
	}
	os.Exit(run())
}

func run() int {
	selfcheck := flag.Bool("selfcheck", false, "verify the privilege separation and exit")
	flag.Parse()

	// Read the configuration and drop it from the environment at once, so
	// no child process can inherit the job token by accident.
	take := func(k string) string {
		v := os.Getenv(k)
		_ = os.Unsetenv(k)
		return v
	}
	cfg := runner.Config{
		PublicURL: take(jobapi.EnvPublicURL),
		JobID:     take(jobapi.EnvJobID),
		Token:     take(jobapi.EnvJobToken),
		WorkDir:   take(envWorkDir),
	}
	sandboxDir := take(envSandboxDir)
	level := slog.LevelInfo
	if lv := take(envLogLevel); lv != "" {
		_ = level.UnmarshalText([]byte(lv))
	}
	if cfg.WorkDir == "" {
		cfg.WorkDir = "/work"
	}
	if sandboxDir == "" {
		sandboxDir = "/sandbox"
	}
	logger := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: level}))
	cfg.Logger = logger

	uidFor := cfg.JobID
	if *selfcheck && uidFor == "" {
		uidFor = runner.SelfCheckJobID
	}
	sb, h, err := runner.Harden(runner.HardenConfig{WorkDir: cfg.WorkDir, SandboxDir: sandboxDir,
		RunnerUID: runner.RunnerUID, SandboxUID: runner.SandboxUIDFor(uidFor)})
	if err != nil {
		logger.Error("cannot drop privileges", "err", err)
		return 2
	}
	cfg.Sandbox = sb
	if !h.Separated {
		logger.Warn("run commands are not separated from the runner; the run tool is disabled", "reason", h.Reason)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if *selfcheck {
		if err := runner.SelfCheck(ctx, os.Stdout, h, sb, cfg.WorkDir, cfg.Token); err != nil {
			fmt.Fprintln(os.Stdout, err)
			return 1
		}
		fmt.Fprintln(os.Stdout, "all checks passed")
		return 0
	}

	logger.Info("starting oas-runner", "version", version, "job", cfg.JobID)
	if err := runner.Run(ctx, cfg); err != nil {
		logger.Error("job failed without a result", "job", cfg.JobID, "err", err)
		return 1
	}
	return 0
}
