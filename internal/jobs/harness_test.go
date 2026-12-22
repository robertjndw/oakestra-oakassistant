package jobs

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/agent/agenttest"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge/forgetest"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
	"github.com/robertjndw/oakestra-oakassistant/internal/llm"
	"github.com/robertjndw/oakestra-oakassistant/internal/oakestra"
	"github.com/robertjndw/oakestra-oakassistant/internal/oakestra/oakestratest"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
)

// secretKey is the LLM endpoint's API key; no answer of the job API may
// contain it.
const secretKey = "sk-very-secret-endpoint-key"

var repoA = forge.Repo{Owner: "oak", Name: "app"}

const validResult = `{"verdict":"comment","summary":"Looks fine overall.","findings":[
	{"path":"main.go","line":2,"severity":"minor","title":"Name","body":"Consider a clearer name."},
	{"path":"other.go","line":40,"severity":"nit","title":"Off diff","body":"This line is not in the diff."}]}`

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) Advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

type resolver struct {
	mu    sync.Mutex
	base  string
	model string
	err   error
	calls int
	// judge is the decision model handed out; "" hands out none.
	judge string
}

func (r *resolver) ResolveDecision(context.Context) (*llm.DecisionTarget, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.judge == "" {
		return nil, nil
	}
	return &llm.DecisionTarget{Config: llm.Config{BaseURL: r.base, APIKey: secretKey, Model: r.judge}, Model: r.judge,
		API: llm.DecisionAPISystemOne, EndpointID: "ep1"}, nil
}

func (r *resolver) DecisionTargetFor(_ context.Context, endpointID, model string) (*llm.DecisionTarget, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.judge == "" || endpointID != "ep1" {
		return nil, llm.ErrNoDecisionModel
	}
	return &llm.DecisionTarget{Config: llm.Config{BaseURL: r.base, APIKey: secretKey}, Model: model,
		API: llm.DecisionAPISystemOne, EndpointID: "ep1"}, nil
}

func (r *resolver) Resolve(_ context.Context, endpointID, override, _ string) (llm.Resolved, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls++
	if r.err != nil {
		return llm.Resolved{}, r.err
	}
	model := r.model
	if override != "" {
		model = override
	}
	cfg := llm.Config{BaseURL: r.base, APIKey: secretKey, Model: model}
	return llm.Resolved{Config: cfg, Model: model, EndpointID: "ep1"}, nil
}

type harness struct {
	t      *testing.T
	db     *store.DB
	repos  *forge.Store
	forge  *forgetest.Fake
	repo   forge.Repository
	oakF   *oakestratest.Fake
	oak    *oakestra.HTTPClient
	llmSrv *agenttest.Server
	llm    *resolver
	clock  *clock
	// owner prepares the jobs the harness queues.
	owner *testOwner
	m     *Manager
	pub   *httptest.Server
	logs  *bytes.Buffer

	// opts are the Manager's options, for restart.
	opts Options

	mu          sync.Mutex
	handler     http.Handler
	deployments map[string]oakestratest.Deployment
	undeployed  []string
}

type harnessCfg struct {
	stageDelay time.Duration
	options    []func(*Options)
	owner      []func(*testOwner)
}

type harnessOpt func(*harnessCfg)

// withStageDelay keeps new instances scheduling for d, so a job stays in
// launching.
func withStageDelay(d time.Duration) harnessOpt {
	return func(c *harnessCfg) { c.stageDelay = d }
}

func withOptions(fn func(*Options)) harnessOpt {
	return func(c *harnessCfg) { c.options = append(c.options, fn) }
}

// withOwner adjusts the test owner before anything runs.
func withOwner(fn func(*testOwner)) harnessOpt {
	return func(c *harnessCfg) { c.owner = append(c.owner, fn) }
}

func newHarness(t *testing.T, llmTurns []agenttest.Turn, opts ...harnessOpt) *harness {
	t.Helper()
	h := &harness{t: t, clock: &clock{t: time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)},
		deployments: map[string]oakestratest.Deployment{}, logs: &bytes.Buffer{}}
	db, err := store.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	h.db = db
	box, err := store.NewSecretBox(bytes.Repeat([]byte{7}, store.SecretKeyLen))
	if err != nil {
		t.Fatal(err)
	}
	h.repos = forge.NewStore(db, box)
	h.forge = forgetest.New("oak-bot[bot]")
	h.forge.AddRepo(repoA)
	conn, err := h.repos.CreateConnection(t.Context(), forge.ConnectionInput{Name: "fake", Kind: forgetest.Kind,
		BaseURL: "https://forge.example/api", Secret: []byte("key")})
	if err != nil {
		t.Fatal(err)
	}
	if h.repo, err = h.repos.CreateRepository(t.Context(), forge.Repository{ConnectionID: conn.ID, Repo: repoA, Enabled: true}); err != nil {
		t.Fatal(err)
	}

	var cfg harnessCfg
	for _, fn := range opts {
		fn(&cfg)
	}
	h.oakF = oakestratest.New(oakestratest.Options{
		StageDelay: cfg.stageDelay,
		OnDeploy: func(_ context.Context, d oakestratest.Deployment) error {
			h.mu.Lock()
			h.deployments[d.ServiceID] = d
			h.mu.Unlock()
			return nil
		},
		OnUndeploy: func(d oakestratest.Deployment) {
			h.mu.Lock()
			h.undeployed = append(h.undeployed, d.ServiceID)
			h.mu.Unlock()
		},
	})
	h.oakF.AddCluster("cluster1", "127.0.0.254")
	if _, err := h.oakF.AddNode("cluster1", oakestratest.NodeSpec{}); err != nil {
		t.Fatal(err)
	}
	oakSrv := httptest.NewServer(h.oakF)
	t.Cleanup(oakSrv.Close)
	if h.oak, err = oakestra.New(oakestratest.ClientOptions(oakSrv.URL, "oas", "pw")); err != nil {
		t.Fatal(err)
	}

	h.llmSrv = agenttest.New(t, llmTurns...)
	h.llmSrv.RequireKey = secretKey
	h.llm = &resolver{base: h.llmSrv.BaseURL(), model: "forced-model"}

	h.handler = http.NotFoundHandler()
	h.pub = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.mu.Lock()
		hd := h.handler
		h.mu.Unlock()
		hd.ServeHTTP(w, r)
	}))
	t.Cleanup(h.pub.Close)

	factory := forge.NewFactory(h.repos, nil, nil, forgetest.Driver(h.forge))
	o := Options{
		DB: db, Repos: h.repos, Forges: factory, Oakestra: h.oak, LLM: h.llm,
		PublicURL: h.pub.URL, DefaultRunnerImage: "runner:test", Now: h.clock.Now,
		Logger: slog.New(slog.NewTextHandler(syncWriter{h}, nil)), RetryBackoff: time.Minute,
	}
	for _, fn := range cfg.options {
		fn(&o)
	}
	h.opts = o
	h.owner = &testOwner{repos: h.repos, forges: factory}
	for _, fn := range cfg.owner {
		fn(h.owner)
	}
	h.restart(nil)
	return h
}

// restart replaces the Manager with a new one on the same database, as a
// server restart does: nothing survives but the rows. The test owner is
// registered anew, and so is every owner in more.
func (h *harness) restart(more map[string]Owner) {
	m := New(h.opts)
	m.AddOwner(testOwnerName, h.owner)
	for name, o := range more {
		m.AddOwner(name, o)
	}
	h.m = m
	h.mu.Lock()
	h.handler = m.Handler()
	h.mu.Unlock()
}

// syncWriter collects the log so tests can assert that secrets never reach it.
type syncWriter struct{ h *harness }

func (w syncWriter) Write(p []byte) (int, error) {
	w.h.mu.Lock()
	defer w.h.mu.Unlock()
	return w.h.logs.Write(p)
}

func (h *harness) logText() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.logs.String()
}

// addPull opens a pull request with a diff touching main.go lines 1-3.
func (h *harness) addPull(p forge.PullRequest) forge.PullRequest {
	if p.Author.Login == "" {
		p.Author = forge.User{Login: "alice"}
	}
	if p.Title == "" {
		p.Title = "Add feature"
	}
	pr := h.forge.AddPull(repoA, p)
	h.forge.SetDiff(repoA, pr.Number, forge.Diff{Files: []forge.FilePatch{{Path: "main.go", Status: forge.FileModified,
		Additions: 3, Patch: "@@ -0,0 +1,3 @@\n+package main\n+func a() {}\n+func b() {}"}}})
	return pr
}

func (h *harness) enqueue(pr forge.PullRequest, dry bool) Job {
	h.t.Helper()
	tj := h.pullJob(h.repo, pr)
	tj.DryRun = dry
	j, created, err := h.queue(tj)
	if err != nil || !created {
		h.t.Fatalf("enqueue: created=%v err=%v", created, err)
	}
	return j
}

func (h *harness) tick() {
	h.t.Helper()
	if err := h.m.Tick(h.t.Context()); err != nil {
		h.t.Fatalf("tick: %v", err)
	}
}

func (h *harness) job(id string) Job {
	h.t.Helper()
	j, err := h.m.Get(h.t.Context(), id)
	if err != nil {
		h.t.Fatal(err)
	}
	return j
}

func (h *harness) wantState(id string, want State) Job {
	h.t.Helper()
	j := h.job(id)
	if j.State != want {
		h.t.Fatalf("state = %s, want %s (error %q)", j.State, want, j.Error)
	}
	return j
}

// token reads the job token from the environment of the job's deployed
// instance, the only place it exists outside the runner.
func (h *harness) token(j Job) string {
	h.t.Helper()
	h.mu.Lock()
	d, ok := h.deployments[j.ServiceID]
	h.mu.Unlock()
	if !ok {
		h.t.Fatalf("service %q was not deployed", j.ServiceID)
	}
	for _, kv := range d.Environment {
		if v, ok := strings.CutPrefix(kv, jobapi.EnvJobToken+"="); ok {
			return v
		}
	}
	h.t.Fatal("no job token in the service environment")
	return ""
}

// start takes a queued job to running and returns its start token, the
// one in the service definition.
func (h *harness) start(id string) (j Job, token string) {
	h.t.Helper()
	h.tick() // claim
	h.tick() // create, deploy, RUNNING
	j = h.wantState(id, StateRunning)
	return j, h.token(j)
}

// launch is start plus the runner's GET spec: it returns the session
// token every route but GET spec takes.
func (h *harness) launch(id string) (j Job, session string) {
	h.t.Helper()
	j, tok := h.start(id)
	c := h.client(j.ID, tok)
	if _, err := c.Spec(h.t.Context()); err != nil {
		h.t.Fatalf("spec: %v", err)
	}
	return h.job(j.ID), c.Token()
}

// session swaps the start token for a session token in the database, as
// GET spec does, for jobs whose feature cannot build a spec.
func (h *harness) session(j Job) string {
	h.t.Helper()
	tok, hash := newToken()
	if _, err := h.db.ExecContext(h.t.Context(), `UPDATE jobs SET bootstrap_hash = token_hash, token_hash = ? WHERE id = ?`,
		hash, j.ID); err != nil {
		h.t.Fatal(err)
	}
	return tok
}

func (h *harness) client(id, token string) *jobapi.Client {
	return jobapi.NewClient(h.pub.URL, id, token, nil)
}

func (h *harness) serviceExists(id string) bool {
	_, ok := h.oakF.Service(id)
	return ok
}

// call sends a raw request to the job API.
func (h *harness) call(method, path, token, body string) (status int, respBody string) {
	h.t.Helper()
	var rd io.Reader = http.NoBody
	if body != "" {
		rd = strings.NewReader(body)
	}
	req, err := http.NewRequestWithContext(h.t.Context(), method, h.pub.URL+path, rd)
	if err != nil {
		h.t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func completed(result string) jobapi.ResultEnvelope {
	return jobapi.ResultEnvelope{Status: jobapi.StatusCompleted, Result: json.RawMessage(result), Stop: "finished"}
}

// setLimits replaces the limits a job was launched with.
func setLimits(t *testing.T, db *store.DB, id string, l Limits) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(), `UPDATE jobs SET limits = ? WHERE id = ?`, encodeLimits(l), id); err != nil {
		t.Fatal(err)
	}
}

func setSetting(t *testing.T, db *store.DB, key string, v any) {
	t.Helper()
	if err := store.PutSetting(t.Context(), db, key, v); err != nil {
		t.Fatal(err)
	}
}
