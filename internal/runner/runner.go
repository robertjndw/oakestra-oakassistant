package runner

import (
	"context"
	"encoding/json"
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

// Run executes one job: fetch the spec, ask the decision model when the
// job has one, check out the repository, run the agent and deliver the
// result; a decision model that settles the whole result skips the last
// three. It returns nil once a result (also an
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

	schema := spec.ResultSchema
	if len(schema) == 0 {
		schema = kit.Schema()
	}
	// The decision model goes first and needs no checkout: when it settles
	// the whole result, the job is done in seconds.
	dec := decide(ctx, api, spec, kit, event)
	if dec != nil && dec.Complete {
		res, err := dec.result(nil, schema)
		if err == nil {
			spec.Repo.CloneToken = ""
			env := jobapi.ResultEnvelope{Status: jobapi.StatusCompleted, Result: res, Stop: string(agent.StopFinished),
				Transcript: jobapi.Transcript{DurationMillis: dec.block.DurationMillis}}
			if err := api.PostResult(ctx, env); err != nil {
				return fmt.Errorf("deliver result: %w", err)
			}
			log.Info("result delivered", "status", env.Status, "by", "decision model")
			return nil
		}
		log.Warn("the decided result does not fit the schema", "err", err)
		event("The decision model's answers did not make a valid result; the language model decides instead.")
		dec = nil
	}

	var (
		dir   string
		tools []agent.Tool
		run   runInfo
		ws    featurekit.Workspace
	)
	if spec.Workspace == jobapi.WorkspaceNone {
		// Nothing to check out and nothing to read: the agent gets only its
		// finish tool, whatever tool set the spec names.
		spec.Repo = jobapi.Repo{}
		event("No workspace: the agent works on its prompt alone.")
	} else {
		dir = filepath.Join(c.WorkDir, "repo")
		start := time.Now()
		err = Checkout(ctx, spec.Repo, dir)
		// The token was only needed for the fetch; nothing later may see it.
		spec.Repo.CloneToken = ""
		if err != nil {
			return incomplete(jobapi.ErrorWorkspace, "checkout failed: "+err.Error())
		}
		event(fmt.Sprintf("Checked out %s at %s in %s.", spec.Repo.FullName, featurekit.ShortSHA(spec.Repo.HeadSHA), time.Since(start).Round(time.Second)))

		tools, run, err = buildTools(ctx, spec, dir, c, api.Token(), event)
		if err != nil {
			return incomplete(jobapi.ErrorWorkspace, "preparing the tools failed: "+err.Error())
		}
		defer agent.CloseAll(tools)
		ws = featurekit.Workspace{Dir: dir, Git: Git(dir), RunTool: run.offered, RunNetwork: run.network, Setup: run.setup}
	}
	runTool := run.offered

	prompt, err := kit.Prompt(ctx, spec, ws)
	if err != nil {
		return incomplete(jobapi.ErrorAgent, "building the prompt failed: "+err.Error())
	}
	if dec != nil {
		prompt.User += dec.Prompt
	}
	client := llm.New(llm.Config{BaseURL: api.LLMBaseURL(), APIKey: api.Token(), Model: spec.Model, HTTPClient: c.HTTPClient})
	loop := &agent.Loop{
		Client: client, Model: spec.Model, System: prompt.System, User: prompt.User,
		Tools: tools, ResultSchema: featurekit.AgentSchema(schema), Logger: log,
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
	if env.Status == jobapi.StatusCompleted {
		env.Result = featurekit.StripDecisions(env.Result)
		if dec != nil {
			// The decision model wins over the agent for what it decided,
			// whatever the agent returned for those fields.
			res, err := dec.result(env.Result, schema)
			if err != nil {
				log.Warn("the decided fields do not fit the agent's result", "err", err)
				event("The decision model's answers could not be merged into the result; it is the language model's alone.")
			} else {
				env.Result = res
			}
		}
	}
	if run.edits != nil && env.Status == jobapi.StatusCompleted {
		// The changes go first: a result that says "done" must never
		// arrive without the files it is about.
		n, problem, err := deliverChanges(ctx, api, dir, *run.edits, spec)
		if err != nil {
			return fmt.Errorf("deliver changes: %w", err)
		}
		if problem != "" {
			log.Warn("the changes were not delivered", "detail", problem)
			env = jobapi.ResultEnvelope{Status: jobapi.StatusIncomplete, Stop: jobapi.ErrorChanges, ErrorKind: jobapi.ErrorChanges,
				Detail: problem, Transcript: env.Transcript}
		} else {
			env.Transcript.ChangedFiles = n
			event(fmt.Sprintf("Handed over %d changed files.", n))
		}
	}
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
	case errors.Is(out.Err, llm.ErrQuota):
		env.ErrorKind = jobapi.ErrorQuota
	case errors.Is(out.Err, llm.ErrJobLimit), out.Stop == agent.StopTokenBudget:
		env.ErrorKind = jobapi.ErrorBudget
	case out.Stop == agent.StopMaxSteps:
		env.ErrorKind = jobapi.ErrorSteps
	case errors.Is(out.Err, llm.ErrModelNotFound):
		env.ErrorKind = jobapi.ErrorModel
	case out.Stop == agent.StopContextOverflow:
		env.ErrorKind = jobapi.ErrorContext
	case errors.Is(out.Err, llm.ErrBadRequest):
		// The same request would be refused again, so it is not retried as
		// network trouble.
		env.ErrorKind = jobapi.ErrorRequest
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

// deliverChanges collects what an editing job changed and posts it. A
// problem is a reason the job ends as incomplete instead (a cap, a file
// that cannot be committed, a server that refuses the set); an error means
// the server could not be reached at all.
func deliverChanges(ctx context.Context, api *jobapi.Client, checkout string, tree workTree, spec jobapi.Spec) (n int, problem string, err error) {
	cs, err := collectChanges(ctx, checkout, tree, spec.Repo.HeadSHA, spec.Limits.MaxChangedFiles)
	if err != nil {
		if ctx.Err() != nil {
			return 0, "", ctx.Err()
		}
		if ce, ok := errors.AsType[*changesError](err); ok {
			return 0, ce.msg, nil
		}
		return 0, "the changed files could not be collected: " + firstLine(err.Error()), nil
	}
	if err := api.PostChanges(ctx, cs); err != nil {
		if se, ok := errors.AsType[*jobapi.StatusError](err); ok && se.Status < 500 {
			return 0, "the server did not accept the changed files: " + se.Message, nil
		}
		return 0, "", err
	}
	return len(cs.Files), "", nil
}

// runInfo is what buildTools found out about the run tool.
type runInfo struct {
	// edits is the tree the edit tools change, nil for a job without
	// them. Only such a job posts changes.
	edits *workTree
	// offered is true when the run tool is among the tools.
	offered bool
	// network is featurekit.RunNetworkLoopback or RunNetworkNone.
	network string
	// setup is the setup command's result, nil without one.
	setup *featurekit.SetupRun
}

// buildTools maps the spec's tool set onto agent tools. The run tool is
// offered only when commands can run as the sandbox user, in a working
// copy that user owns, and confined by the launcher with no network; the
// repository's setup command runs before, through the same launcher with
// the container's network.
//
// The edit tools work on the runner's checkout, in this process, unless
// the run tool is offered with them: then the one tree both use is the
// sandbox copy, and every file tool runs there through the launcher as
// the sandbox user (agent.WithEditRun with a ToolHelper). The runner then
// never opens that tree for a tool; it only reads it once at the end, as
// data, to collect the changes (collectChanges).
func buildTools(ctx context.Context, spec jobapi.Spec, dir string, c Config, session string, event func(string)) ([]agent.Tool, runInfo, error) {
	edit := spec.ToolSet == jobapi.ToolSetEdit || spec.ToolSet == jobapi.ToolSetEditRun
	withoutRun := func() ([]agent.Tool, runInfo, error) {
		if edit {
			tools, err := agent.EditTools(dir)
			return tools, runInfo{edits: &workTree{dir: dir}}, err
		}
		tools, err := agent.ReadOnlyTools(dir)
		return tools, runInfo{}, err
	}
	if spec.ToolSet != jobapi.ToolSetRun && spec.ToolSet != jobapi.ToolSetEditRun {
		return withoutRun()
	}
	instead := "Continuing read-only."
	if edit {
		instead = "Continuing with the edit tools only."
	}
	if c.Sandbox == nil {
		event("The run tool is not available: this runner cannot run commands as a separate user. " + instead)
		return withoutRun()
	}
	conf, err := ProbeConfinement(ctx, c.Sandbox)
	if err != nil {
		if ctx.Err() != nil {
			return nil, runInfo{}, ctx.Err()
		}
		event("The run tool is not available: commands cannot be confined without network access on this host (" +
			firstLine(err.Error()) + "). " + instead)
		return withoutRun()
	}
	event(conf.Describe())
	work, home, err := prepareSandbox(ctx, c.Sandbox, dir)
	if err != nil {
		return nil, runInfo{}, err
	}
	lim := RunLimits(spec.Limits, c.Token, work, home, c.Sandbox)
	// Cleanup mode never needs the network, not even for the setup step.
	lim.CleanupLauncher = conf.CleanupArgv()
	// Commands never see either token (their environment is built from
	// scratch), but output that quotes one is scrubbed all the same.
	lim.Secrets = append(lim.Secrets, session)
	info := runInfo{offered: true, network: featurekit.RunNetworkNone}
	if conf.Loopback() {
		info.network = featurekit.RunNetworkLoopback
	}
	if r := spec.Reproduction; r != nil && strings.TrimSpace(r.SetupCommand) != "" {
		setup, used, err := runSetup(ctx, dir, lim, conf, r.SetupCommand)
		if err != nil {
			return nil, runInfo{}, err
		}
		info.setup = setup
		event("Setup command ran: " + lastLine(setup.Output))
		if lim.Budget > 0 {
			// The setup step counts against the run budget. A non-positive
			// Budget would mean no budget at all, so a used-up one stays a
			// tiny positive value, which the run tool refuses.
			lim.Budget = max(lim.Budget-used, time.Nanosecond)
		}
	}
	lim.Launcher = conf.Argv(NetworkNone)
	if edit {
		lim.ToolHelper = []string{conf.Exe, SandboxToolCommand}
		info.edits = &workTree{dir: work, sandbox: c.Sandbox}
		tools, err := agent.WithEditRun(dir, lim)
		return tools, info, err
	}
	tools, err := agent.WithRun(dir, lim)
	return tools, info, err
}

// runSetup runs the repository's setup command once through the run tool,
// with the container's network, and returns its output and the time it
// took. It only fails when the job itself is cancelled.
func runSetup(ctx context.Context, dir string, lim agent.RunLimits, conf *Confinement, command string) (*featurekit.SetupRun, time.Duration, error) {
	lim.Launcher = conf.Argv(NetworkHost)
	tools, err := agent.WithRun(dir, lim)
	if err != nil {
		return nil, 0, err
	}
	defer agent.CloseAll(tools)
	run := findTool(tools, "run")
	if run == nil {
		return nil, 0, errors.New("agent.WithRun returned no run tool")
	}
	args, err := json.Marshal(map[string]string{"command": command})
	if err != nil {
		return nil, 0, err
	}
	start := time.Now()
	out, err := run.Call(ctx, args)
	used := time.Since(start)
	if err != nil {
		if ctx.Err() != nil {
			return nil, used, ctx.Err()
		}
		out = "[the setup command could not be run: " + err.Error() + "]"
	}
	return &featurekit.SetupRun{Output: out, Seconds: int(used.Round(time.Second) / time.Second)}, used, nil
}

func findTool(tools []agent.Tool, name string) agent.Tool {
	for _, t := range tools {
		if t.Name() == name {
			return t
		}
	}
	return nil
}

// RunLimits are the run tool's limits for a spec's limits, running as the
// sandbox user in work with HOME home. The self-check uses the same
// function, so it probes the run tool exactly as jobs configure it. The
// caller sets Launcher and CleanupLauncher.
func RunLimits(l jobapi.Limits, token, work, home string, sb *Sandbox) agent.RunLimits {
	memoryMB := l.RunMemoryMB
	if memoryMB <= 0 {
		memoryMB = SandboxDefaultMemoryMB
	}
	return agent.RunLimits{
		Timeout: time.Duration(l.RunTimeoutSeconds) * time.Second,
		Budget:  time.Duration(l.RunBudgetSeconds) * time.Second,
		Secrets: []string{token}, Dir: work, Home: home, Credential: sb.Credential,
		MaxProcesses: SandboxMaxProcesses,
		MaxDiskBytes: SandboxMaxDiskBytes,
		MaxDiskFiles: SandboxMaxDiskFiles,
		DiskUsage: func(ctx context.Context, maxFiles int64) (int64, int64, error) {
			return sandboxUsage(ctx, sb.Dir, maxFiles)
		},
		MinFreeBytes:   SandboxMinFreeBytes,
		MinFreeFiles:   SandboxMinFreeFiles,
		DiskFree:       func() (int64, int64, error) { return sandboxFree(sb.Dir) },
		MaxMemoryBytes: int64(memoryMB) << 20,
		MemoryUsage:    sandboxMemory(sb),
	}
}

// prepareSandbox copies the checkout into the sandbox as the sandbox
// user, so the copy is that user's and the runner's checkout stays
// untouched by whatever the commands do. The cp runs unconfined as that
// user, which is safe only because no command has run yet: once one has,
// every process of the sandbox uid outside the launcher could be stopped
// or tampered with by it, which is why the disk guard and the reaping run
// inside the runner.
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
