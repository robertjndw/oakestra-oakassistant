package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/agent/agenttest"
	"github.com/robertjndw/oakestra-oakassistant/internal/features"
	"github.com/robertjndw/oakestra-oakassistant/internal/features/enrich"
	"github.com/robertjndw/oakestra-oakassistant/internal/features/fixissue"
	"github.com/robertjndw/oakestra-oakassistant/internal/features/prreview"
	"github.com/robertjndw/oakestra-oakassistant/internal/features/triage"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge/forgetest"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobs"
	"github.com/robertjndw/oakestra-oakassistant/internal/llm"
	"github.com/robertjndw/oakestra-oakassistant/internal/oakestra"
	"github.com/robertjndw/oakestra-oakassistant/internal/oakestra/oakestratest"
	"github.com/robertjndw/oakestra-oakassistant/internal/poller"
	"github.com/robertjndw/oakestra-oakassistant/internal/runner"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
)

const secretKey = "sk-e2e-endpoint-key"

var repoA = forge.Repo{Owner: "oak", Name: "app"}

// localForge is the fake forge with clone credentials that point at a
// local repository, so the runner's real checkout code runs.
type localForge struct {
	*forgetest.Fake
	cloneURL string
}

func (f localForge) CloneCredentials(ctx context.Context, r forge.Repo, readOnly bool) (forge.CloneCredentials, error) {
	c, err := f.Fake.CloneCredentials(ctx, r, readOnly)
	c.URL = f.cloneURL
	return c, err
}

// localDriver is the fake's driver handing out the forge that clones from
// the local repository.
type localDriver struct {
	forge.Driver
	f forge.Forge
}

func (d localDriver) New(forge.Connection, []byte, forge.Settings) (forge.Forge, error) {
	return d.f, nil
}

// fixedLLM resolves every job to the fake LLM, and hands out the decision
// model judge on the same server when it is set.
type fixedLLM struct{ base, judge string }

func (r fixedLLM) Resolve(context.Context, string, string, string) (llm.Resolved, error) {
	cfg := llm.Config{BaseURL: r.base, APIKey: secretKey, Model: "review-model"}
	return llm.Resolved{Config: cfg, Model: "review-model", EndpointID: "ep1"}, nil
}

func (r fixedLLM) ResolveDecision(ctx context.Context) (*llm.DecisionTarget, error) {
	if r.judge == "" {
		return nil, nil
	}
	return r.DecisionTargetFor(ctx, "ep1", r.judge)
}

func (r fixedLLM) DecisionTargetFor(_ context.Context, endpointID, model string) (*llm.DecisionTarget, error) {
	if r.judge == "" || endpointID != "ep1" {
		return nil, llm.ErrNoDecisionModel
	}
	return &llm.DecisionTarget{Config: llm.Config{BaseURL: r.base, APIKey: secretKey, Model: model}, Model: model,
		API: llm.DecisionAPISystemOne, EndpointID: "ep1"}, nil
}

// envOpt configures newEnv.
type envOpt func(*envCfg)

type envCfg struct {
	judge  string
	decide func(agenttest.DecideRequest) agenttest.DecideTurn
}

// withJudge gives jobs the decision model judge, served by the fake LLM
// with agenttest.DemoDecide.
func withJudge(judge string) envOpt { return func(c *envCfg) { c.judge = judge } }

// withDecide serves the judge's answers with fn instead of
// agenttest.DemoDecide.
func withDecide(fn func(agenttest.DecideRequest) agenttest.DecideTurn) envOpt {
	return func(c *envCfg) { c.decide = fn }
}

// runGit runs git in dir with stdin and the user's configuration kept out.
func runGit(ctx context.Context, dir, stdin string, env []string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@x", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@x")
	cmd.Env = append(cmd.Env, env...)
	cmd.Stdin = strings.NewReader(stdin)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %v: %w\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out)), nil
}

// gitRepo creates a repository whose main branch has main.go with one line
// and whose feature branch adds two functions to it.
func gitRepo(t *testing.T) (dir, base, head string) {
	t.Helper()
	dir = t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		out, err := runGit(t.Context(), dir, "", nil, args...)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	write := func(content string) {
		if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-q", "-b", "main")
	write("package main\n")
	git("add", ".")
	git("commit", "-q", "-m", "init")
	base = git("rev-parse", "HEAD")
	git("checkout", "-q", "-b", "feature")
	write("package main\nfunc a() {}\nfunc b() {}\n")
	git("commit", "-q", "-am", "add functions")
	head = git("rev-parse", "HEAD")
	git("checkout", "-q", "main")
	return dir, base, head
}

// env is the whole system in one process: the store, the fake forge
// (serving a real local git repository), the fake Oakestra that "starts"
// each runner by running the runner logic in-process, the fake LLM, the
// job manager and the poller.
type env struct {
	t       *testing.T
	fake    *forgetest.Fake
	db      *store.DB
	repos   *forge.Store
	repo    forge.Repository
	reg     *features.Registry
	m       *jobs.Manager
	p       *poller.Poller
	oakF    *oakestratest.Fake
	llm     *agenttest.Server
	logs    *lockedBuffer
	src     string // the repository the runner clones
	base    string // main's head commit
	head    string // the feature branch's head commit
	runErrs chan error
}

// newEnv builds the system. script gets main's and the feature branch's
// head commits, which the fake LLM's tool calls may need to name.
func newEnv(t *testing.T, modes map[string]features.Mode, script func(base, head string) []agenttest.Turn, opts ...envOpt) *env {
	t.Helper()
	var cfg envCfg
	for _, o := range opts {
		o(&cfg)
	}
	ctx := t.Context()
	e := &env{t: t, logs: &lockedBuffer{}, runErrs: make(chan error, 8)}
	src, base, head := gitRepo(t)
	e.src, e.base, e.head = src, base, head

	db, err := store.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	box, err := store.NewSecretBox(bytes.Repeat([]byte{3}, store.SecretKeyLen))
	if err != nil {
		t.Fatal(err)
	}
	e.db = db
	e.repos = forge.NewStore(db, box)
	e.fake = forgetest.New("oak-bot[bot]")
	// The bot's commits become real ones in the repository the runner
	// clones, so a later job can check out what an earlier one committed.
	e.fake.OnCommit = func(_ forge.Repo, c forgetest.FakeCommit) (string, error) {
		return commitInRepo(ctx, src, t.TempDir(), c)
	}
	e.fake.AddRepo(repoA)
	e.fake.SetDefaultBranch(repoA, forge.Branch{Name: "main", SHA: base})
	fg := localForge{Fake: e.fake, cloneURL: "file://" + src}
	factory := forge.NewFactory(e.repos, nil, nil, localDriver{Driver: forgetest.Driver(e.fake), f: fg})
	conn, err := e.repos.CreateConnection(ctx, forge.ConnectionInput{Name: "fake", Kind: forgetest.Kind,
		BaseURL: "https://forge.example/api", Secret: []byte("key")})
	if err != nil {
		t.Fatal(err)
	}
	e.repo, err = e.repos.CreateRepository(ctx, forge.Repository{ConnectionID: conn.ID, Repo: repoA, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	// Fix issue runs on the forge's clock, which reactions and plan expiry
	// are compared with.
	e.reg = features.Builtin(prreview.New(), triage.New(), enrich.New(), &fixissue.Feature{DB: db, Now: e.fake.Now})
	if _, ok := modes[features.FixIssue]; !ok {
		modes[features.FixIssue] = features.ModeOff
	}
	if err := e.reg.SetModes(ctx, db, e.repo.ID, modes); err != nil {
		t.Fatal(err)
	}
	// These tests open a pull request and expect its review to follow.
	if err := e.reg.SetOptions(ctx, db, e.repo.ID, features.PRReview, json.RawMessage(`{"auto_review":true}`)); err != nil {
		t.Fatal(err)
	}

	e.llm = agenttest.New(t, script(base, head)...)
	e.llm.RequireKey = secretKey
	if cfg.judge != "" {
		e.llm.Decide = agenttest.DemoDecide("bug")
		if cfg.decide != nil {
			e.llm.Decide = cfg.decide
		}
	}
	logger := slog.New(slog.NewTextHandler(e.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))

	// The fake Oakestra "starts the container": it runs the runner logic
	// in-process with the service's environment and reports its exit.
	var runners sync.WaitGroup
	e.oakF = oakestratest.New(oakestratest.Options{OnDeploy: func(_ context.Context, d oakestratest.Deployment) error {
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
				e.runErrs <- err
				code = 1
			}
			// Give the instance a moment to be RUNNING, like a real exit.
			time.Sleep(20 * time.Millisecond)
			_ = e.oakF.ExitInstance(d.ServiceID, code)
		})
		return nil
	}})
	t.Cleanup(runners.Wait)
	e.oakF.AddCluster("cluster1", "127.0.0.254")
	if _, err := e.oakF.AddNode("cluster1", oakestratest.NodeSpec{}); err != nil {
		t.Fatal(err)
	}
	oakSrv := httptest.NewServer(e.oakF)
	t.Cleanup(oakSrv.Close)
	oak, err := oakestra.New(oakestratest.ClientOptions(oakSrv.URL, "oas", "pw"))
	if err != nil {
		t.Fatal(err)
	}

	handler := http.Handler(http.NotFoundHandler())
	pub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { handler.ServeHTTP(w, r) }))
	t.Cleanup(pub.Close)
	e.m = jobs.New(jobs.Options{DB: db, Repos: e.repos, Forges: factory, Features: e.reg, Oakestra: oak,
		LLM: fixedLLM{base: e.llm.BaseURL(), judge: cfg.judge}, PublicURL: pub.URL, DefaultRunnerImage: "runner:test", Logger: logger})
	handler = e.m.Handler()
	e.p = poller.New(poller.Options{DB: db, Repos: e.repos, Forges: factory, Sink: e.m.Sink(), Now: e.fake.Now, Logger: logger})
	if err := e.p.PollRepository(ctx, e.repo.ID); err != nil { // baseline
		e.t.Fatal(err)
	}
	return e
}

// commitInRepo makes c a real commit in the repository at dir, with the
// same parent and the files it changes, points c.Branch at it and returns
// its id. The index lives in scratch, so the repository's own checkout is
// untouched.
func commitInRepo(ctx context.Context, dir, scratch string, c forgetest.FakeCommit) (string, error) {
	env := []string{"GIT_INDEX_FILE=" + filepath.Join(scratch, "index")}
	git := func(stdin string, args ...string) (string, error) { return runGit(ctx, dir, stdin, env, args...) }
	if _, err := git("", "read-tree", c.Parent); err != nil {
		return "", err
	}
	for _, f := range c.Changed {
		if f.Deleted {
			if _, err := git("", "update-index", "--force-remove", "--", f.Path); err != nil {
				return "", err
			}
			continue
		}
		blob, err := git(string(f.Content), "hash-object", "-w", "--stdin")
		if err != nil {
			return "", err
		}
		if _, err := git("", "update-index", "--add", "--cacheinfo", f.Mode+","+blob+","+f.Path); err != nil {
			return "", err
		}
	}
	tree, err := git("", "write-tree")
	if err != nil {
		return "", err
	}
	sha, err := git("", "commit-tree", tree, "-p", c.Parent, "-m", c.Message)
	if err != nil {
		return "", err
	}
	_, err = git("", "update-ref", "refs/heads/"+c.Branch, sha)
	return sha, err
}

// poll advances the forge clock and polls once.
func (e *env) poll() {
	e.t.Helper()
	e.fake.Advance(time.Minute)
	if err := e.p.PollRepository(e.t.Context(), e.repo.ID); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) jobs() []jobs.Job {
	e.t.Helper()
	list, err := e.m.List(e.t.Context(), jobs.Filter{RepositoryID: e.repo.ID})
	if err != nil {
		e.t.Fatal(err)
	}
	return list
}

// settle ticks the manager until every job is finished and its service
// is gone, and fails on a runner error.
func (e *env) settle() {
	e.t.Helper()
	ctx := e.t.Context()
	deadline := time.Now().Add(30 * time.Second)
	for {
		if err := e.m.Tick(ctx); err != nil {
			e.t.Fatal(err)
		}
		busy := ""
		for _, j := range e.jobs() {
			if !j.State.Terminal() || (j.ServiceName != "" && !j.ServiceDeleted) {
				busy = j.Feature + " " + string(j.State) + " " + j.Error
			}
		}
		if busy == "" {
			break
		}
		if time.Now().After(deadline) {
			e.t.Fatalf("job stuck: %s", busy)
		}
		time.Sleep(20 * time.Millisecond)
	}
	select {
	case err := <-e.runErrs:
		e.t.Fatalf("runner: %v", err)
	default:
	}
}

// done returns the one job of a feature and fails unless it is done.
func (e *env) done(feature string) jobs.Job {
	e.t.Helper()
	var found []jobs.Job
	for _, j := range e.jobs() {
		if j.Feature == feature {
			found = append(found, j)
		}
	}
	if len(found) != 1 {
		e.t.Fatalf("%s jobs = %d", feature, len(found))
	}
	j, err := e.m.Get(e.t.Context(), found[0].ID)
	if err != nil {
		e.t.Fatal(err)
	}
	if j.State != jobs.StateDone {
		evs, _ := e.m.Events(e.t.Context(), j.ID)
		e.t.Fatalf("%s: state %s, error %q, events %+v", feature, j.State, j.Error, evs)
	}
	return j
}

// events returns the messages of job id.
func (e *env) events(id string) []string {
	e.t.Helper()
	evs, err := e.m.Events(e.t.Context(), id)
	if err != nil {
		e.t.Fatal(err)
	}
	out := make([]string, len(evs))
	for i, ev := range evs {
		out[i] = ev.Message
	}
	return out
}

// hasEvent reports whether one of msgs contains sub.
func hasEvent(msgs []string, sub string) bool {
	for _, m := range msgs {
		if strings.Contains(m, sub) {
			return true
		}
	}
	return false
}

// noSecrets fails when the endpoint key or the clone token was logged.
func (e *env) noSecrets() {
	e.t.Helper()
	if l := e.logs.String(); strings.Contains(l, secretKey) || strings.Contains(l, "fake-read-token") {
		e.t.Error("a secret reached the log")
	}
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}
