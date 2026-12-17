package e2e

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/agent/agenttest"
	"github.com/robertjndw/oakestra-oakassistant/internal/decider"
	"github.com/robertjndw/oakestra-oakassistant/internal/engine"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge/forgetest"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobs"
	"github.com/robertjndw/oakestra-oakassistant/internal/oakestra"
	"github.com/robertjndw/oakestra-oakassistant/internal/oakestra/oakestratest"
	"github.com/robertjndw/oakestra-oakassistant/internal/poller"
	"github.com/robertjndw/oakestra-oakassistant/internal/runner"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
	agentstep "github.com/robertjndw/oakestra-oakassistant/internal/steps/agent"
	enrichstep "github.com/robertjndw/oakestra-oakassistant/internal/steps/enrich"
	fixstep "github.com/robertjndw/oakestra-oakassistant/internal/steps/fix"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps/forgeact"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps/review"
	triagestep "github.com/robertjndw/oakestra-oakassistant/internal/steps/triage"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

const repoRef = "fake:oak/app"

// flow is the whole system with the workflow engine: the poller feeds the
// engine, the engine queues jobs as their owner, and the step types run
// against the fake forge.
type flow struct {
	t       *testing.T
	fake    *forgetest.Fake
	db      *store.DB
	repos   *forge.Store
	repo    forge.Repository
	factory *forge.Factory
	m       *jobs.Manager
	eng     *engine.Engine
	reg     *steps.Registry
	p       *poller.Poller
	oakF    *oakestratest.Fake
	llm     *agenttest.Server
	logs    *lockedBuffer
	src     string
	base    string
	head    string
	runErrs chan error
	// skew moves the engine's clock ahead of the real one (nanoseconds),
	// so a test can let a wait time out while jobs run in real time.
	skew atomic.Int64
	// forges holds the forges of further connections by name.
	forges map[string]forge.Forge
	// models resolves jobs and decisions to the fake LLM.
	models fixedLLM
}

// engineOptions are the engine's options over the flow's parts, with the
// server's decider in front of the fake LLM.
func (f *flow) engineOptions(logger *slog.Logger) engine.Options {
	return engine.Options{DB: f.db, Jobs: f.m, Repos: f.repos, Forges: f.factory, Steps: f.reg, Logger: logger,
		Decider: decider.New(decider.Options{Endpoints: f.models, Logger: logger}),
		Now:     func() time.Time { return time.Now().Add(time.Duration(f.skew.Load())) }}
}

// flowOpts configure newFlow.
type flowOpts struct {
	// post wraps the review.post step type, to simulate a crash.
	post func(real *review.Post) steps.ActionStep
	// wrap wraps an action step type registered under id, to simulate a
	// crash after one of its writes.
	wrap func(id string, real steps.ActionStep) steps.ActionStep
	// judge gives jobs the decision model of that name, served by the fake
	// LLM with agenttest.DemoDecide (or decide).
	judge  string
	decide func(agenttest.DecideRequest) agenttest.DecideTurn
}

func newFlow(t *testing.T, script func(base, head string) []agenttest.Turn, o flowOpts) *flow {
	t.Helper()
	ctx := t.Context()
	f := &flow{t: t, logs: &lockedBuffer{}, runErrs: make(chan error, 8)}
	src, base, head := gitRepo(t)
	f.src, f.base, f.head = src, base, head

	db, err := store.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	box, err := store.NewSecretBox(bytes.Repeat([]byte{3}, store.SecretKeyLen))
	if err != nil {
		t.Fatal(err)
	}
	f.db = db
	f.repos = forge.NewStore(db, box)
	f.fake = forgetest.New("oak-bot[bot]")
	f.fake.AddRepo(repoA)
	f.fake.SetDefaultBranch(repoA, forge.Branch{Name: "main", SHA: base})
	f.fake.SetPermission(repoA, "writer", forge.PermissionWrite)
	f.fake.SetPermission(repoA, "reader", forge.PermissionRead)
	fg := localForge{Fake: f.fake, cloneURL: "file://" + src}
	f.forges = map[string]forge.Forge{}
	f.factory = forge.NewFactory(f.repos, nil, nil, localDriver{Driver: forgetest.Driver(f.fake), f: fg, byName: f.forges})
	conn, err := f.repos.CreateConnection(ctx, forge.ConnectionInput{Name: "fake", Kind: forgetest.Kind,
		BaseURL: "https://forge.example/api", Secret: []byte("key")})
	if err != nil {
		t.Fatal(err)
	}
	f.repo, err = f.repos.CreateRepository(ctx, forge.Repository{ConnectionID: conn.ID, Repo: repoA, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}

	f.llm = agenttest.New(t, script(base, head)...)
	f.llm.RequireKey = secretKey
	if o.judge != "" {
		f.llm.Decide = agenttest.DemoDecide("bug")
		if o.decide != nil {
			f.llm.Decide = o.decide
		}
	}
	logger := slog.New(slog.NewTextHandler(f.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))

	var runners sync.WaitGroup
	f.oakF = oakestratest.New(oakestratest.Options{OnDeploy: func(_ context.Context, d oakestratest.Deployment) error {
		vars := map[string]string{}
		for _, kv := range d.Environment {
			k, v, _ := strings.Cut(kv, "=")
			vars[k] = v
		}
		runners.Go(func() {
			err := runner.Run(ctx, runner.Config{PublicURL: vars[jobapi.EnvPublicURL], JobID: vars[jobapi.EnvJobID],
				Token: vars[jobapi.EnvJobToken], WorkDir: t.TempDir(), Logger: logger})
			code := 0
			if err != nil {
				f.runErrs <- err
				code = 1
			}
			time.Sleep(20 * time.Millisecond)
			_ = f.oakF.ExitInstance(d.ServiceID, code)
		})
		return nil
	}})
	t.Cleanup(runners.Wait)
	f.oakF.AddCluster("cluster1", "127.0.0.254")
	if _, err := f.oakF.AddNode("cluster1", oakestratest.NodeSpec{}); err != nil {
		t.Fatal(err)
	}
	oakSrv := httptest.NewServer(f.oakF)
	t.Cleanup(oakSrv.Close)
	oak, err := oakestra.New(oakestratest.ClientOptions(oakSrv.URL, "oas", "pw"))
	if err != nil {
		t.Fatal(err)
	}
	handler := http.Handler(http.NotFoundHandler())
	pub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { handler.ServeHTTP(w, r) }))
	t.Cleanup(pub.Close)
	f.models = fixedLLM{base: f.llm.BaseURL(), judge: o.judge}
	f.m = jobs.New(jobs.Options{DB: db, Repos: f.repos, Forges: f.factory, Oakestra: oak,
		LLM: f.models, PublicURL: pub.URL, DefaultRunnerImage: "runner:test", Logger: logger})
	handler = f.m.Handler()

	f.reg = steps.NewRegistry(workflow.Builtin())
	if err := f.reg.Register(review.ReviewStep, review.NewReview()); err != nil {
		t.Fatal(err)
	}
	var post steps.ActionStep = review.NewPost()
	if o.post != nil {
		post = o.post(review.NewPost())
	}
	if err := f.reg.Register(review.PostStep, post); err != nil {
		t.Fatal(err)
	}
	if err := registerIssueSteps(f.reg, o.wrap); err != nil {
		t.Fatal(err)
	}
	f.eng = engine.New(f.engineOptions(logger))
	f.p = poller.New(poller.Options{DB: db, Repos: f.repos, Forges: f.factory, Sink: f.eng.Sink(), Now: f.fake.Now, Logger: logger})
	if err := f.p.PollRepository(ctx, f.repo.ID); err != nil { // baseline
		t.Fatal(err)
	}
	return f
}

// registerIssueSteps registers the triage and enrich step types and the
// forge.* actions, each action optionally wrapped.
func registerIssueSteps(reg *steps.Registry, wrap func(id string, real steps.ActionStep) steps.ActionStep) error {
	if err := triagestep.Register(reg, ""); err != nil {
		return err
	}
	if err := enrichstep.Register(reg); err != nil {
		return err
	}
	if err := agentstep.Register(reg); err != nil {
		return err
	}
	// The fix step types: the agents as they are, the actions wrappable.
	fixReg := steps.NewRegistry(workflow.Builtin())
	if err := fixstep.Register(fixReg, ""); err != nil {
		return err
	}
	actions := map[string]steps.ActionStep{
		forgeact.CommentStep:      forgeact.NewComment(),
		forgeact.AddLabelsStep:    forgeact.NewAddLabels(),
		forgeact.AssignStep:       forgeact.NewAssign(),
		forgeact.SetIssueTypeStep: forgeact.NewSetIssueType(),
		forgeact.OpenPullStep:     forgeact.NewOpenPull(),
		forgeact.UnassignStep:     forgeact.NewUnassignAssistant(),
	}
	for _, id := range []string{fixstep.PlanStep, fixstep.ImplementStep, fixstep.FeedbackStep} {
		a, _ := fixReg.Agent(id)
		if err := reg.Register(id, a); err != nil {
			return err
		}
	}
	for _, id := range []string{fixstep.PostPlanStep, fixstep.PushStep, fixstep.HandOverStep, fixstep.PostStatusStep} {
		actions[id], _ = fixReg.Action(id)
	}
	for id, real := range actions {
		impl := real
		if wrap != nil {
			impl = wrap(id, real)
		}
		if err := reg.Register(id, impl); err != nil {
			return err
		}
	}
	return nil
}

// reviewFlow is a template of the built-in review workflows, with the
// triggers of the auto_review option when auto is set (structure, not an
// input: see workflow/templates/review.yaml), and its draft condition.
func reviewFlow(t *testing.T, template string, auto bool) *workflow.Definition {
	t.Helper()
	return reviewFlowOf(t, template, auto, false)
}

// reviewFlowOf is reviewFlow with review_drafts: drafts too, whoever asked.
func reviewFlowOf(t *testing.T, template string, auto, drafts bool) *workflow.Definition {
	t.Helper()
	return templateDef(t, template, repoRef, withSetting("auto_review", auto), withSetting("review_drafts", drafts))
}

func (f *flow) save(d *workflow.Definition) engine.Workflow {
	f.t.Helper()
	s, err := f.eng.Save(f.t.Context(), engine.SaveRequest{Definition: d, By: "admin"})
	if err != nil {
		f.t.Fatalf("save: %v", err)
	}
	return s.Workflow
}

// poll advances the forge clock and polls once.
func (f *flow) poll() {
	f.t.Helper()
	f.fake.Advance(time.Minute)
	if err := f.p.PollRepository(f.t.Context(), f.repo.ID); err != nil {
		f.t.Fatal(err)
	}
}

func (f *flow) runs() []engine.Run {
	f.t.Helper()
	list, err := f.eng.ListRuns(f.t.Context(), engine.RunFilter{RepositoryID: f.repo.ID, Limit: 100})
	if err != nil {
		f.t.Fatal(err)
	}
	return list
}

func (f *flow) jobs() []jobs.Job {
	f.t.Helper()
	list, err := f.m.List(f.t.Context(), jobs.Filter{RepositoryID: f.repo.ID})
	if err != nil {
		f.t.Fatal(err)
	}
	return list
}

// snapshot is everything that moves while the system works.
func (f *flow) snapshot() string {
	var b strings.Builder
	for _, r := range f.runs() {
		b.WriteString(r.ID + r.State + r.FinallyState + ";")
		rows, err := f.eng.RunSteps(f.t.Context(), r.ID)
		if err != nil {
			f.t.Fatal(err)
		}
		for _, s := range rows {
			b.WriteString(s.Path + s.State + s.JobID + ",")
		}
	}
	for _, j := range f.jobs() {
		b.WriteString(j.ID + string(j.State) + ";")
		if j.ServiceName != "" && !j.ServiceDeleted {
			b.WriteString("svc;")
		}
	}
	return b.String()
}

// settle ticks the jobs and the engine until nothing moves any more and
// every job is finished with its service gone, and fails on a runner error.
func (f *flow) settle() {
	f.t.Helper()
	f.settleWith(nil)
}

// settleWith is settle that lets runner errors through which allowed
// accepts.
func (f *flow) settleWith(allowed func(error) bool) {
	f.t.Helper()
	ctx := f.t.Context()
	deadline := time.Now().Add(60 * time.Second)
	last, still := "", 0
	for {
		if err := f.m.Tick(ctx); err != nil {
			f.t.Fatal(err)
		}
		if err := f.eng.Tick(ctx); err != nil {
			f.t.Fatal(err)
		}
		busy := false
		for _, j := range f.jobs() {
			if !j.State.Terminal() || (j.ServiceName != "" && !j.ServiceDeleted) {
				busy = true
			}
		}
		if s := f.snapshot(); s == last && !busy {
			still++
			if still >= 3 {
				break
			}
		} else {
			last, still = s, 0
		}
		if time.Now().After(deadline) {
			f.t.Fatalf("did not settle: %s\nlog:\n%s", last, f.logs.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
	for {
		select {
		case err := <-f.runErrs:
			if allowed == nil || !allowed(err) {
				f.t.Fatalf("runner: %v", err)
			}
		default:
			return
		}
	}
}

// only returns the one run there is.
func (f *flow) only() engine.Run {
	f.t.Helper()
	rs := f.runs()
	if len(rs) != 1 {
		f.t.Fatalf("runs = %d, want 1: %+v", len(rs), rs)
	}
	return rs[0]
}

// step returns the row of the step with the given id in run r.
func (f *flow) step(r engine.Run, id string) engine.RunStep {
	f.t.Helper()
	list, err := f.eng.RunSteps(f.t.Context(), r.ID)
	if err != nil {
		f.t.Fatal(err)
	}
	for _, s := range list {
		if s.StepID == id {
			return s
		}
	}
	f.t.Fatalf("run %s has no step %s: %+v", r.ID, id, list)
	return engine.RunStep{}
}

func (f *flow) wantRun(r engine.Run, state string) engine.Run {
	f.t.Helper()
	got, err := f.eng.GetRun(f.t.Context(), r.ID)
	if err != nil {
		f.t.Fatal(err)
	}
	if got.State != state {
		rows, _ := f.eng.RunSteps(f.t.Context(), r.ID)
		f.t.Fatalf("run state %s (%s: %s), want %s; steps %+v", got.State, got.Outcome, got.Reason, state, rows)
	}
	return got
}

func (f *flow) noSecrets() {
	f.t.Helper()
	if l := f.logs.String(); strings.Contains(l, secretKey) || strings.Contains(l, "fake-read-token") {
		f.t.Error("a secret reached the log")
	}
}

// pullOnFeature adds the pull request of the feature branch with its diff.
func (f *flow) pullOnFeature(p forge.PullRequest) forge.PullRequest {
	f.t.Helper()
	if p.Author.Login == "" {
		p.Author = forge.User{Login: "alice"}
	}
	p.Title = cmpOr(p.Title, "Add functions")
	p.HeadSHA, p.BaseSHA, p.HeadRef, p.BaseRef = f.head, f.base, "feature", "main"
	pr := f.fake.AddPull(repoA, p)
	f.fake.SetDiff(repoA, pr.Number, forge.Diff{Files: []forge.FilePatch{{Path: "main.go", Status: forge.FileModified,
		Additions: 2, Patch: "@@ -1 +1,3 @@\n package main\n+func a() {}\n+func b() {}"}}})
	return pr
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// newCommit adds a commit to the feature branch of the repository the
// runner clones and returns it.
func (f *flow) newCommit(content string) string { return featureCommit(f.t, f.src, content) }

// featureCommit commits content as main.go on the feature branch of the
// repository at src.
func featureCommit(t *testing.T, src, content string) string {
	t.Helper()
	git := func(args ...string) string {
		out, err := runGit(t.Context(), src, "", nil, args...)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	git("checkout", "-q", "feature")
	if err := os.WriteFile(filepath.Join(src, "main.go"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	git("commit", "-q", "-am", "more")
	sha := git("rev-parse", "HEAD")
	git("checkout", "-q", "main")
	return sha
}
