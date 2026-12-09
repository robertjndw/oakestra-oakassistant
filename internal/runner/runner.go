package runner

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/agent"
	"github.com/robertjndw/oakestra-oakassistant/internal/featurekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
	"github.com/robertjndw/oakestra-oakassistant/internal/llm"
)

// Config is what one runner process needs. Token is the job's start
// token; it lives only in this struct and in the one GET spec that trades
// it for the session token, which lives only in the job API client.
type Config struct {
	PublicURL string
	JobID     string
	Token     string
	// WorkDir holds the checkout (WorkDir/repo).
	WorkDir string
	// Sandbox is nil when run commands cannot be separated from the
	// runner; the run tool is then not offered.
	Sandbox *Sandbox
	// HTTPClient talks to the server; nil uses a default.
	HTTPClient *http.Client
	Logger     *slog.Logger
}

// Run executes one job: fetch the spec, check out the repository, run the
// agent and deliver the result. It returns nil once a result (also an
// "incomplete" one) was delivered, and an error only when nothing could
// be delivered, which makes the container exit non-zero.
func Run(ctx context.Context, c Config) error {
	log := c.Logger
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	if c.PublicURL == "" || c.JobID == "" || c.Token == "" {
		return fmt.Errorf("%s, %s and %s must be set", jobapi.EnvPublicURL, jobapi.EnvJobID, jobapi.EnvJobToken)
	}
	api := jobapi.NewClient(c.PublicURL, c.JobID, c.Token, c.HTTPClient)
	spec, err := api.Spec(ctx)
	if err != nil {
		return fmt.Errorf("fetch job spec: %w", err)
	}
	event := func(msg string) {
		if err := api.PostEvent(ctx, msg); err != nil {
			log.Debug("event not delivered", "err", err)
		}
	}
	incomplete := func(kind, detail string) error {
		log.Warn("job incomplete", "kind", kind, "detail", detail)
		return api.PostResult(ctx, jobapi.ResultEnvelope{Status: jobapi.StatusIncomplete, Stop: kind, ErrorKind: kind, Detail: detail})
	}

	kit, ok := featurekit.Lookup(spec.Feature)
	if !ok {
		return incomplete(jobapi.ErrorAgent, "this runner image does not know the feature "+spec.Feature+"; update the runner image")
	}

	dir := filepath.Join(c.WorkDir, "repo")
	start := time.Now()
	err = Checkout(ctx, spec.Repo, dir)
	// The token was only needed for the fetch; nothing later may see it.
	spec.Repo.CloneToken = ""
	if err != nil {
		return incomplete(jobapi.ErrorWorkspace, "checkout failed: "+err.Error())
	}
	event(fmt.Sprintf("Checked out %s at %s in %s.", spec.Repo.FullName, short(spec.Repo.HeadSHA), time.Since(start).Round(time.Second)))

	tools, runTool, err := buildTools(ctx, spec, dir, c, api.Token(), event)
	if err != nil {
		return incomplete(jobapi.ErrorWorkspace, "preparing the tools failed: "+err.Error())
	}
	defer agent.CloseAll(tools)

	prompt, err := kit.Prompt(ctx, spec, featurekit.Workspace{Dir: dir, Git: Git(dir), RunTool: runTool})
	if err != nil {
		return incomplete(jobapi.ErrorAgent, "building the prompt failed: "+err.Error())
	}
	schema := spec.ResultSchema
	if len(schema) == 0 {
		schema = kit.Schema()
	}
	client := llm.New(llm.Config{BaseURL: api.LLMBaseURL(), APIKey: api.Token(), Model: spec.Model, HTTPClient: c.HTTPClient})
	loop := &agent.Loop{
		Client: client, Model: spec.Model, System: prompt.System, User: prompt.User,
		Tools: tools, ResultSchema: schema, Logger: log,
		Limits: agent.Limits{
			MaxSteps: spec.Limits.MaxSteps, ContextTokens: spec.Limits.ContextTokens,
			MaxCompletionTokens: spec.Limits.MaxCompletionTokens, MaxTotalTokens: spec.Limits.MaxTotalTokens,
			WallClock: time.Duration(spec.Limits.WallClockSeconds) * time.Second,
		},
	}
	event("Agent started with model " + spec.Model + ".")
	out, err := loop.Run(ctx)
	if err != nil {
		return incomplete(jobapi.ErrorAgent, "the agent could not start: "+err.Error())
	}
	env := envelope(out)
	env.Transcript.RunTool = runTool
	event(fmt.Sprintf("Agent ended: %s after %d steps.", out.Stop, out.Transcript.Steps))
	if err := api.PostResult(ctx, env); err != nil {
		return fmt.Errorf("deliver result: %w", err)
	}
	log.Info("result delivered", "status", env.Status, "stop", out.Stop)
	return nil
}

// envelope turns an agent outcome into the result envelope, classifying
// endpoint failures so the server knows whether a retry can help.
func envelope(out *agent.Outcome) jobapi.ResultEnvelope {
	env := jobapi.ResultEnvelope{Stop: string(out.Stop), Detail: out.Detail, Transcript: transcript(out.Transcript)}
	if out.Stop == agent.StopFinished {
		env.Status, env.Result, env.Detail = jobapi.StatusCompleted, out.Result, ""
		return env
	}
	env.Status = jobapi.StatusIncomplete
	switch {
	case errors.Is(out.Err, llm.ErrAuth):
		env.ErrorKind = jobapi.ErrorAuth
	case errors.Is(out.Err, llm.ErrQuota), out.Stop == agent.StopTokenBudget:
		env.ErrorKind = jobapi.ErrorQuota
	case errors.Is(out.Err, llm.ErrModelNotFound):
		env.ErrorKind = jobapi.ErrorModel
	case out.Stop == agent.StopContextOverflow:
		env.ErrorKind = jobapi.ErrorContext
	case out.Stop == agent.StopLLMError:
		env.ErrorKind = jobapi.ErrorTransient
	case out.Stop == agent.StopInvalidResult:
		env.ErrorKind = jobapi.ErrorInvalidResult
	default:
		env.ErrorKind = jobapi.ErrorAgent
	}
	return env
}

func transcript(t agent.Transcript) jobapi.Transcript {
	out := jobapi.Transcript{Steps: t.Steps, ToolCalls: t.ToolCalls, PromptTokens: t.PromptTokens,
		CompletionTokens: t.CompletionTokens, DurationMillis: t.Duration.Milliseconds()}
	for _, c := range t.Calls {
		out.Calls = append(out.Calls, jobapi.Call{Step: c.Step, Tool: c.Tool, Args: c.Args, Error: c.Error})
	}
	return out
}

// buildTools maps the spec's tool set onto agent tools and reports
// whether the run tool is among them. The run tool is offered only when
// commands can run as the sandbox user, in a working copy that user owns.
func buildTools(ctx context.Context, spec jobapi.Spec, dir string, c Config, session string, event func(string)) ([]agent.Tool, bool, error) {
	if spec.ToolSet != jobapi.ToolSetRun {
		tools, err := agent.ReadOnlyTools(dir)
		return tools, false, err
	}
	if c.Sandbox == nil {
		event("The run tool is not available: this runner cannot run commands as a separate user. Continuing read-only.")
		tools, err := agent.ReadOnlyTools(dir)
		return tools, false, err
	}
	work, home, err := prepareSandbox(ctx, c.Sandbox, dir)
	if err != nil {
		return nil, false, err
	}
	lim := RunLimits(spec.Limits, c.Token, work, home, c.Sandbox)
	// Commands never see either token (their environment is built from
	// scratch), but output that quotes one is scrubbed all the same.
	lim.Secrets = append(lim.Secrets, session)
	tools, err := agent.WithRun(dir, lim)
	return tools, err == nil, err
}

// RunLimits are the run tool's limits for a spec's limits, running as the
// sandbox user in work with HOME home. The self-check uses the same
// function, so it probes the run tool exactly as jobs configure it.
func RunLimits(l jobapi.Limits, token, work, home string, sb *Sandbox) agent.RunLimits {
	return agent.RunLimits{
		Timeout: time.Duration(l.RunTimeoutSeconds) * time.Second,
		Budget:  time.Duration(l.RunBudgetSeconds) * time.Second,
		Secrets: []string{token}, Dir: work, Home: home, Credential: sb.Credential,
		MaxProcesses: SandboxMaxProcesses,
		MaxDiskBytes: SandboxMaxDiskBytes,
		DiskUsage:    func(ctx context.Context) (int64, error) { return sandboxUsage(ctx, sb) },
	}
}

// prepareSandbox copies the checkout into the sandbox as the sandbox
// user, so the copy is that user's and the runner's checkout stays
// untouched by whatever the commands do.
func prepareSandbox(ctx context.Context, sb *Sandbox, dir string) (work, home string, err error) {
	work, home = filepath.Join(sb.Dir, "repo"), filepath.Join(sb.Dir, "home")
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", `mkdir -p "$1" "$2" && cp -R "$3/." "$1"`, "sh", work, home, dir)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
	cmd.SysProcAttr = sandboxAttr(sb)
	if out, err := cmd.CombinedOutput(); err != nil {
		return "", "", fmt.Errorf("copy the checkout into the sandbox: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return work, home, nil
}

func short(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}
