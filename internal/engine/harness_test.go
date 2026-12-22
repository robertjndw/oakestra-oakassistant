package engine

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/agent/agenttest"
	"github.com/robertjndw/oakestra-oakassistant/internal/blocks"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge/forgetest"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobs"
	"github.com/robertjndw/oakestra-oakassistant/internal/llm"
	"github.com/robertjndw/oakestra-oakassistant/internal/oakestra"
	"github.com/robertjndw/oakestra-oakassistant/internal/oakestra/oakestratest"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

var repoA = forge.Repo{Owner: "oak", Name: "app"}

const repoRefA = "fake:oak/app"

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

type resolver struct{ base string }

func (r *resolver) Resolve(context.Context, string, string, string) (llm.Resolved, error) {
	cfg := llm.Config{BaseURL: r.base, APIKey: "sk-test", Model: "m"}
	return llm.Resolved{Config: cfg, Model: "m", EndpointID: "ep1"}, nil
}

// crash is what the crash hook panics with.
type crash struct{ point string }

// harness runs the engine against a real jobs.Manager (oakestratest),
// forgetest's fake forge and fake step types on one database.
type harness struct {
	t       *testing.T
	db      *store.DB
	repos   *forge.Store
	forge   *forgetest.Fake
	repo    forge.Repository
	factory *forge.Factory
	clock   *clock
	m       *jobs.Manager
	reg     *steps.Registry
	e       *Engine
	decider *fakeDecider
	logs    *bytes.Buffer
	pubURL  string

	mu sync.Mutex
	// effects counts the external writes the fake actions made, by run,
	// step path and iteration: each must happen once.
	effects map[string]int
	// calls counts step calls by step type.
	calls map[string]int
	// results are the agent results by step type, a function of the
	// step's iteration; defaultResults fills the rest.
	results map[string]func(it int) string
	// behave overrides an action step type.
	behave map[string]func(ctx context.Context, env steps.Env, c *steps.Claim) (steps.Result, error)
	// pulls are the pull requests the fake open_pull step added, by
	// effect key.
	pulls map[string]int
	// ran are the Envs actions ran with.
	ran []steps.Env
	// prepared are the Envs agent steps were prepared with.
	prepared []steps.Env
	// checkout is the commit fake agents pin their jobs to: "" the one the
	// fake change sets are based on, noPin none at all.
	checkout string
	// forgesErr, when set, is what every ForConnection answers.
	forgesErr error
	// hook, when set, is installed on every engine the harness builds.
	hook func(point string)
	// box seals trigger secrets.
	box *store.SecretBox
	// integrations, when set, is what the engines the harness builds
	// know of integrations.
	integrations steps.Integrations
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	h := &harness{t: t, clock: &clock{t: time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)}, logs: &bytes.Buffer{},
		effects: map[string]int{}, pulls: map[string]int{}, calls: map[string]int{}, results: map[string]func(int) string{},
		behave: map[string]func(context.Context, steps.Env, *steps.Claim) (steps.Result, error){}, decider: &fakeDecider{}}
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
	h.box = box
	h.forge = forgetest.New("oak-bot[bot]")
	h.forge.AddRepo(repoA)
	h.forge.SetPermission(repoA, "maint", forge.PermissionWrite)
	h.forge.SetPermission(repoA, "maint2", forge.PermissionWrite)
	h.forge.SetPermission(repoA, "outsider", forge.PermissionRead)
	conn, err := h.repos.CreateConnection(t.Context(), forge.ConnectionInput{Name: "fake", Kind: forgetest.Kind,
		BaseURL: "https://forge.example/api", Secret: []byte("key")})
	if err != nil {
		t.Fatal(err)
	}
	if h.repo, err = h.repos.CreateRepository(t.Context(), forge.Repository{ConnectionID: conn.ID, Repo: repoA, Enabled: true}); err != nil {
		t.Fatal(err)
	}

	oakF := oakestratest.New(oakestratest.Options{})
	oakF.AddCluster("cluster1", "127.0.0.254")
	if _, err := oakF.AddNode("cluster1", oakestratest.NodeSpec{}); err != nil {
		t.Fatal(err)
	}
	oakSrv := httptest.NewServer(oakF)
	t.Cleanup(oakSrv.Close)
	oak, err := oakestra.New(oakestratest.ClientOptions(oakSrv.URL, "oas", "pw"))
	if err != nil {
		t.Fatal(err)
	}
	llmSrv := agenttest.New(t)

	handler := http.Handler(http.NotFoundHandler())
	pub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { handler.ServeHTTP(w, r) }))
	t.Cleanup(pub.Close)
	h.factory = forge.NewFactory(h.repos, nil, nil, forgetest.Driver(h.forge))
	logger := slog.New(slog.NewTextHandler(syncWriter{h}, &slog.HandlerOptions{Level: slog.LevelDebug}))
	h.m = jobs.New(jobs.Options{
		DB: db, Repos: h.repos, Forges: h.factory, Oakestra: oak, LLM: &resolver{base: llmSrv.BaseURL()},
		PublicURL: pub.URL, DefaultRunnerImage: "runner:test", Now: h.clock.Now, Logger: logger, RetryBackoff: time.Minute,
	})
	handler = h.m.Handler()
	h.pubURL = pub.URL

	h.reg = steps.NewRegistry(blocks.MustCatalog())
	for _, st := range h.reg.Catalog().Steps {
		if steps.EngineImplemented(st.ID) {
			continue
		}
		var impl any = fakeAction{h: h, uses: st.ID}
		if st.Kind == workflow.KindAgent {
			impl = fakeAgent{h: h, uses: st.ID}
		}
		if err := h.reg.Register(st.ID, impl); err != nil {
			t.Fatal(err)
		}
	}
	h.rebuild()
	return h
}

// rebuild makes a new Engine on the same database, as a restart after a
// crash would.
func (h *harness) rebuild() {
	trigs, err := blocks.DefaultTriggers()
	if err != nil {
		h.t.Fatal(err)
	}
	h.e = New(Options{DB: h.db, Jobs: h.m, Repos: h.repos, Forges: forgesWrap{h}, Steps: h.reg, Decider: h.decider,
		Logger: slog.New(slog.NewTextHandler(syncWriter{h}, nil)), Now: h.clock.Now, Triggers: trigs, Box: h.box,
		Integrations: h.integrations})
	h.e.hook = h.hook
}

type syncWriter struct{ h *harness }

func (w syncWriter) Write(p []byte) (int, error) {
	w.h.mu.Lock()
	defer w.h.mu.Unlock()
	return w.h.logs.Write(p)
}

var _ io.Writer = syncWriter{}

// do runs op, and after a simulated crash rebuilds the engine and runs it
// again, as the poller redelivers an event and the tick comes back.
func (h *harness) do(op func(e *Engine) error) {
	h.t.Helper()
	for range 5 {
		crashed, err := func() (crashed bool, err error) {
			defer func() {
				if r := recover(); r != nil {
					if _, ok := r.(crash); !ok {
						panic(r)
					}
					crashed = true
				}
			}()
			return false, op(h.e)
		}()
		if crashed {
			h.rebuild()
			continue
		}
		if err != nil {
			if _, ok := errors.AsType[*forge.SkippedEvent](err); ok {
				return
			}
			h.t.Fatalf("operation failed: %v", err)
		}
		return
	}
	h.t.Fatal("operation crashed too often")
}

// save stores a template (or definition) for repoA.
func (h *harness) save(d *workflow.Definition) Workflow {
	h.t.Helper()
	d.SetRepositories(repoRefA)
	var s Saved
	h.do(func(e *Engine) error {
		var err error
		s, err = e.Save(h.t.Context(), SaveRequest{Definition: d, By: "admin"})
		return err
	})
	return s.Workflow
}

// variants are the built-in templates as an author extends them: the
// writing steps the triage and enrichment templates show in their YAML
// comments added, or settings set.
var variants = map[string]struct {
	template string
	settings map[string]any
	edit     func(*workflow.Definition)
}{
	"review-request-changes":   {"review", map[string]any{"request_changes": true}, nil},
	"triage-with-writes":       {"triage", nil, withTriageWrites},
	"enrichment-verdict-label": {"enrichment", nil, withVerdictLabel},
}

// withTriageWrites adds the steps the triage template's comment shows
// before its comment step, as an author adds them in the designer: the issue
// type, the labels and the assignee the triage offers.
func withTriageWrites(d *workflow.Definition) {
	i := slices.IndexFunc(d.Steps, func(s workflow.Step) bool { return s.ID == "comment" })
	d.Steps = slices.Insert(d.Steps, i,
		workflow.Step{ID: "issue_type", Uses: "forge.set_issue_type", With: map[string]any{"issue_type": "{{ steps.triage.issue_type }}"}},
		workflow.Step{ID: "labels", Uses: "forge.add_labels", With: map[string]any{"labels": "{{ steps.triage.labels }}"}},
		workflow.Step{ID: "assign", Uses: "forge.assign", With: map[string]any{"assignees": []any{"{{ steps.triage.assignee }}"}}})
}

// withVerdictLabel adds the verdict label step the enrichment template's
// comment shows.
func withVerdictLabel(d *workflow.Definition) {
	d.Steps = append(d.Steps, workflow.Step{ID: "verdict", Uses: "forge.add_labels",
		With: map[string]any{"labels": []any{"{{ steps.enrich.verdict_label }}"}}})
}

// template is the built-in template id, or a variant of one.
func template(t *testing.T, id string) *workflow.Definition {
	t.Helper()
	v, ok := variants[id]
	if !ok {
		v.template = id
	}
	tp, ok := workflow.LookupTemplate(v.template)
	if !ok {
		t.Fatalf("no template %s", id)
	}
	d, err := tp.Definition()
	if err != nil {
		t.Fatal(err)
	}
	for k, val := range v.settings {
		if err := d.SetSetting(k, val); err != nil {
			t.Fatal(err)
		}
	}
	if v.edit != nil {
		v.edit(d)
	}
	return d
}

func (h *harness) handle(ev forge.Event) {
	h.t.Helper()
	if ev.Repo == (forge.Repo{}) {
		ev.Repo = repoA
	}
	if ev.At.IsZero() {
		ev.At = h.clock.Now()
	}
	h.do(func(e *Engine) error { return e.Sink().Handle(h.t.Context(), h.repo, ev) })
}

func (h *harness) polled() {
	h.t.Helper()
	h.do(func(e *Engine) error { return e.Sink().Polled(h.t.Context(), h.repo) })
}

// settle ticks the engine and finishes the jobs it queues until nothing
// moves any more.
func (h *harness) settle() {
	h.t.Helper()
	for range 200 {
		before := h.snapshot()
		h.do(func(e *Engine) error { return e.Tick(h.t.Context()) })
		h.finishJobs()
		if err := h.m.Tick(h.t.Context()); err != nil {
			h.t.Fatal(err)
		}
		if h.snapshot() == before {
			return
		}
	}
	h.t.Fatal("runs did not settle")
}

func (h *harness) snapshot() string {
	var s string
	err := h.db.QueryRowContext(h.t.Context(), `SELECT
		(SELECT COALESCE(group_concat(id || state || finally_state || updated_at || cond_state, ','), '') FROM runs) ||
		(SELECT COALESCE(group_concat(id || state || job_id || tries, ','), '') FROM run_steps) ||
		(SELECT COALESCE(group_concat(job_key || job_id || changes || retired || cancelled, ','), '') FROM run_jobs) ||
		(SELECT COALESCE(group_concat(id || state, ','), '') FROM jobs)`).Scan(&s)
	if err != nil {
		h.t.Fatal(err)
	}
	return s
}

// finishJobs runs every live engine job to its end with the result the
// harness has for its step type.
func (h *harness) finishJobs() {
	h.t.Helper()
	rows, err := h.db.QueryContext(h.t.Context(), `SELECT j.id, s.uses, s.iteration FROM jobs j JOIN run_steps s ON s.job_id = j.id
		WHERE j.owner = 'engine' AND j.state IN ('queued', 'launching', 'running') AND j.outcome = ''`)
	if err != nil {
		h.t.Fatal(err)
	}
	type live struct{ id, uses, iter string }
	var list []live
	for rows.Next() {
		var l live
		if err := rows.Scan(&l.id, &l.uses, &l.iter); err != nil {
			h.t.Fatal(err)
		}
		list = append(list, l)
	}
	_ = rows.Close()
	for _, l := range list {
		h.finishJob(l.id, h.result(l.uses, l.iter))
	}
}

func (h *harness) result(uses, iter string) string {
	it := 0
	if i := strings.LastIndex(iter, "."); i >= 0 {
		_, _ = fmt.Sscan(iter[i+1:], &it)
	} else if iter != "" {
		_, _ = fmt.Sscan(iter, &it)
	}
	h.mu.Lock()
	fn := h.results[uses]
	h.mu.Unlock()
	if fn != nil {
		return fn(it)
	}
	return defaultResults[uses]
}

// failJob is the result that makes the harness fail a job instead.
const failJob = "FAIL"

func (h *harness) finishJob(id, result string) {
	h.t.Helper()
	for range 3 {
		j, err := h.m.Get(h.t.Context(), id)
		if err != nil {
			h.t.Fatal(err)
		}
		if j.State == jobs.StateRunning {
			break
		}
		if err := h.m.Tick(h.t.Context()); err != nil {
			h.t.Fatal(err)
		}
	}
	j, err := h.m.Get(h.t.Context(), id)
	if err != nil {
		h.t.Fatal(err)
	}
	if j.State != jobs.StateRunning {
		h.t.Fatalf("job %s is %s, want running", id, j.State)
	}
	var r struct {
		Changes bool `json:"changes"`
	}
	_ = json.Unmarshal([]byte(result), &r)
	if r.Changes {
		// The runner's GET spec is where the owner prepares the job and pins
		// the commit an editing job must build on; the harness skips it.
		h.do(func(e *Engine) error { _, err := (owner{e}).Prepare(h.t.Context(), j); return err })
	}
	c := jobapi.NewClient(h.pubURL, id, h.session(j), nil)
	if result == failJob {
		env := jobapi.ResultEnvelope{Status: jobapi.StatusIncomplete, Detail: "the model gave up", Stop: "max_steps"}
		if err := c.PostResult(h.t.Context(), env); err != nil {
			h.t.Fatalf("post failure: %v", err)
		}
		return
	}
	if r.Changes {
		cs := jobapi.ChangeSet{BaseSHA: "base1", Files: []jobapi.FileChange{{Path: "main.go", Mode: jobapi.ModeFile, Content: []byte("package main\n")}}}
		if err := c.PostChanges(h.t.Context(), cs); err != nil {
			h.t.Fatalf("post changes: %v", err)
		}
	}
	env := jobapi.ResultEnvelope{Status: jobapi.StatusCompleted, Result: json.RawMessage(result), Stop: "finished"}
	if err := c.PostResult(h.t.Context(), env); err != nil {
		h.t.Fatalf("post result: %v", err)
	}
}

// session swaps the start token for a session token, as GET spec does,
// without building a spec.
func (h *harness) session(j jobs.Job) string {
	h.t.Helper()
	var b [32]byte
	_, _ = rand.Read(b[:])
	tok := "oasjob_" + base64.RawURLEncoding.EncodeToString(b[:])
	sum := sha256.Sum256([]byte(tok))
	if _, err := h.db.ExecContext(h.t.Context(), `UPDATE jobs SET bootstrap_hash = token_hash, token_hash = ? WHERE id = ?`,
		hex.EncodeToString(sum[:]), j.ID); err != nil {
		h.t.Fatal(err)
	}
	return tok
}

func (h *harness) runs() []Run {
	h.t.Helper()
	rs, err := h.e.ListRuns(h.t.Context(), RunFilter{})
	if err != nil {
		h.t.Fatal(err)
	}
	return h.full(rs)
}

// full reads listed runs again with all of their data, which a list leaves out.
func (h *harness) full(rs []Run) []Run {
	h.t.Helper()
	for i := range rs {
		rs[i] = h.run(rs[i].ID)
	}
	return rs
}

// only returns the one run there is.
func (h *harness) only() Run {
	h.t.Helper()
	rs := h.runs()
	if len(rs) != 1 {
		h.t.Fatalf("%d runs, want 1: %+v", len(rs), rs)
	}
	return rs[0]
}

func (h *harness) run(id string) Run {
	h.t.Helper()
	r, err := h.e.GetRun(h.t.Context(), id)
	if err != nil {
		h.t.Fatal(err)
	}
	return r
}

func (h *harness) steps(id string) []RunStep {
	h.t.Helper()
	s, err := h.e.RunSteps(h.t.Context(), id)
	if err != nil {
		h.t.Fatal(err)
	}
	return s
}

// stepRows returns the rows of step id, oldest first.
func (h *harness) stepRows(runID, stepID string) []RunStep {
	var out []RunStep
	for _, s := range h.steps(runID) {
		if s.StepID == stepID {
			out = append(out, s)
		}
	}
	return out
}

func (h *harness) wantRun(id, state, outcome string) Run {
	h.t.Helper()
	r := h.run(id)
	if r.State != state || (outcome != "" && r.Outcome != outcome) {
		h.t.Fatalf("run is %s/%s (%s), want %s/%s; steps: %s", r.State, r.Outcome, r.Reason, state, outcome, h.describe(id))
	}
	return r
}

func (h *harness) describe(id string) string {
	var b strings.Builder
	for _, s := range h.steps(id) {
		fmt.Fprintf(&b, "\n  %s[%s] %s %s %s %q", s.Path, s.Iteration, s.StepID, s.State, s.Outcome, s.Error)
	}
	return b.String()
}

// waitingAt reports the step a waiting run waits at.
func (h *harness) waitingAt(id string) string {
	for _, s := range h.steps(id) {
		if s.State == StateWaiting {
			return s.StepID
		}
	}
	return ""
}

func (h *harness) effect(env steps.Env) string {
	return fmt.Sprintf("%s|%s|%d", env.Run.ID, env.Step.Path, env.Step.Iteration)
}

// wantEffectsOnce fails when an external write happened more than once.
func (h *harness) wantEffectsOnce() {
	h.t.Helper()
	h.mu.Lock()
	defer h.mu.Unlock()
	for k, n := range h.effects {
		if n != 1 {
			h.t.Errorf("effect %s happened %d times", k, n)
		}
	}
}

func (h *harness) callCount(uses string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.calls[uses]
}

// ---- events ----

func (h *harness) issue(author, title, body string, labels ...string) forge.Issue {
	is := h.forge.AddIssue(repoA, author, title, body)
	if len(labels) > 0 {
		is = h.forge.UpdateIssue(repoA, is.Number, func(i *forge.Issue) { i.Labels = labels })
	}
	return is
}

func issueEvent(kind forge.EventKind, is forge.Issue) forge.Event {
	return forge.Event{Kind: kind, Subject: forge.IssueSubject(is.Number), Issue: &is}
}

func pullEvent(kind forge.EventKind, p forge.PullRequest) forge.Event {
	return forge.Event{Kind: kind, Subject: forge.PullSubject(p.Number), Pull: &p}
}

// command posts a comment and returns its event.
func (h *harness) command(s forge.Subject, author, body string) forge.Event {
	c := h.forge.AddComment(repoA, s, author, body)
	return forge.Event{Kind: forge.EventCommentCreated, Subject: s, Comment: &c}
}

// ---- fake steps ----

var defaultResults = map[string]string{
	"agent.run":           `{"outputs":{"output":{"answer":"yes"}}}`,
	"review.run":          `{"outputs":{"result":{"verdict":"comment"},"verdict":"comment","findings":1}}`,
	"triage.run":          `{"outputs":{"result":{"type":"bug"},"type":"bug","confidence":0.9,"labels":["bug"],"assignee":"maint","issue_type":"Bug","draft":{"type":"bug"}}}`,
	"enrich.run":          `{"outputs":{"result":{},"comment":"Enriched.","verdict":"reproduced","verdict_label":"reproduced","severity":"low"}}`,
	"fix.plan":            `{"outcome":"planned","outputs":{"plan":{"summary":"Change main.go."},"summary":"Change main.go."}}`,
	"fix.implement":       `{"outcome":"done","changes":true,"outputs":{"title":"Fix it","body":"Fixed."}}`,
	"fix.answer_feedback": `{"changes":true,"outputs":{"replies":[{"id":1,"body":"Done."}]}}`,
}

// noPin as harness.checkout stands for an agent that names no commit.
const noPin = "none"

type fakeAgent struct {
	h    *harness
	uses string
}

func (a fakeAgent) count() {
	a.h.mu.Lock()
	a.h.calls[a.uses]++
	a.h.mu.Unlock()
}

func (a fakeAgent) Prepare(_ context.Context, env steps.Env) (jobs.Prepared, error) {
	a.h.mu.Lock()
	a.h.prepared = append(a.h.prepared, env)
	pin := a.h.checkout
	a.h.mu.Unlock()
	switch pin {
	case "":
		pin = "base1"
	case noPin:
		pin = ""
	}
	return jobs.Prepared{Refs: jobapi.Repo{HeadSHA: pin}}, nil
}

func (a fakeAgent) ResultSchema(steps.Env) (json.RawMessage, error) {
	return json.RawMessage(`{"type":"object"}`), nil
}

func (a fakeAgent) Finalize(_ context.Context, _ steps.Env, ar steps.AgentResult) (steps.Result, error) {
	a.count()
	var r struct {
		Outcome string         `json:"outcome"`
		Outputs map[string]any `json:"outputs"`
		Changes bool           `json:"changes"`
	}
	if err := json.Unmarshal(ar.Result, &r); err != nil {
		return steps.Result{}, steps.Fail("The result cannot be read.", err)
	}
	if r.Outputs == nil {
		r.Outputs = map[string]any{}
	}
	if r.Changes && ar.Changes != nil {
		r.Outputs["changes"] = steps.ChangesRef(ar.JobID, ar.Changes)
	}
	return steps.Result{Outputs: r.Outputs, Outcome: r.Outcome}, nil
}

type fakeAction struct {
	h    *harness
	uses string
}

// actionClaim is what the fake actions keep: that a write was started,
// and what it produced.
type actionClaim struct {
	Started bool           `json:"started"`
	Outputs map[string]any `json:"outputs,omitempty"`
	Watch   *steps.Watch   `json:"watch,omitempty"`
	Outcome string         `json:"outcome,omitempty"`
}

func (a fakeAction) Run(ctx context.Context, env steps.Env, c *steps.Claim) (steps.Result, error) {
	h := a.h
	h.mu.Lock()
	h.calls[a.uses]++
	h.ran = append(h.ran, env)
	fn := h.behave[a.uses]
	h.mu.Unlock()
	if fn != nil {
		return fn(ctx, env, c)
	}
	if env.Run.DryRun {
		return steps.Result{Preview: &steps.Preview{Kind: a.uses, Notes: []string{"A real run would write."}}}, nil
	}
	var cl actionClaim
	if _, err := c.Load(&cl); err != nil {
		return steps.Result{}, err
	}
	if cl.Started && cl.Outputs != nil {
		return steps.Result{Outputs: cl.Outputs, Watch: cl.Watch, Outcome: cl.Outcome,
			Preview: &steps.Preview{Kind: a.uses, Posted: true}}, nil
	}
	if !cl.Started {
		cl.Started = true
		if err := c.Save(ctx, cl); err != nil {
			return steps.Result{}, err
		}
	}
	// The write is keyed by the step's place, as a real step finds its
	// write again by the marker or branch its claim names.
	key := h.effect(env)
	h.mu.Lock()
	written := h.effects[key] > 0
	if !written {
		h.effects[key]++
	}
	h.mu.Unlock()
	res, err := a.write(ctx, env, written)
	if err != nil {
		return res, err
	}
	cl.Outputs, cl.Watch, cl.Outcome = res.Outputs, res.Watch, res.Outcome
	if err := c.Save(ctx, cl); err != nil {
		return steps.Result{}, err
	}
	res.Preview = &steps.Preview{Kind: a.uses, Posted: true}
	return res, nil
}

func (a fakeAction) write(ctx context.Context, env steps.Env, again bool) (steps.Result, error) {
	h := a.h
	switch a.uses {
	case "fix.post_plan", "forge.comment", "triage.post":
		body := fmt.Sprintf("%s by %s, iteration %d", a.uses, env.Run.ID, env.Step.Iteration)
		cm, err := env.Forge.UpsertComment(ctx, env.Repository.Repo, env.Item.Subject, "m-"+a.uses, body)
		if err != nil {
			return steps.Result{}, err
		}
		return steps.Result{Outputs: map[string]any{"comment": map[string]any{"id": cm.ID, "url": cm.URL, "body": cm.Body,
			"author": cm.Author.Login}, "url": cm.URL}, Watch: &steps.Watch{CommentID: cm.ID, Since: cm.UpdatedAt}}, nil
	case "forge.open_pull":
		// Found again by its branch, as forge.open_pull finds the branch
		// its claim names.
		key := h.effect(env)
		h.mu.Lock()
		n := h.pulls[key]
		h.mu.Unlock()
		into := pullRepo(env)
		var p forge.PullRequest
		if again && n > 0 {
			got, err := h.forge.GetPull(ctx, into, n)
			if err != nil {
				return steps.Result{}, err
			}
			p = got
		} else {
			p = h.forge.AddPull(into, forge.PullRequest{Title: "Fix", Author: forge.User{Login: "oak-bot[bot]"},
				HeadRef: "oakassistant/issue-1", HeadSHA: "head1", State: forge.StateOpen})
			h.mu.Lock()
			h.pulls[key] = p.Number
			h.mu.Unlock()
		}
		return steps.Result{Outputs: map[string]any{"pull": map[string]any{"kind": "pull", "number": int64(p.Number)},
			"url": p.URL, "number": int64(p.Number), "branch": "oakassistant/issue-1"}, Watch: &steps.Watch{Pull: p.Number}}, nil
	case "review.post":
		return steps.Result{Outputs: map[string]any{"url": "https://forge.test/review", "posted": true}}, nil
	case "forge.add_labels":
		return steps.Result{Outputs: map[string]any{"added": env.Inputs["labels"]}}, nil
	case "forge.assign":
		return steps.Result{Outputs: map[string]any{"assigned": env.Inputs["assignees"]}}, nil
	case "fix.push_and_reply":
		// Rounds count the earlier published rows, as the real step does.
		rounds := int64(1)
		for _, e := range env.Earlier {
			if e.State == StateDone {
				rounds++
			}
		}
		return steps.Result{Outcome: "pushed", Outputs: map[string]any{"commit": "c1", "rounds": rounds, "answered": []any{}}}, nil
	case "fix.hand_over":
		rounds, limit := fmt.Sprint(env.Inputs["rounds"]), fmt.Sprint(env.Inputs["max_rounds"])
		return steps.Result{Outputs: map[string]any{"handed": len(rounds) > len(limit) || (len(rounds) == len(limit) && rounds >= limit)}}, nil
	}
	return steps.Result{Outputs: map[string]any{}}, nil
}

type fakeDecider struct {
	mu      sync.Mutex
	answers map[string]Answer
	err     error
	asked   []Question
}

func (d *fakeDecider) Decide(_ context.Context, q Question) (Answer, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.asked = append(d.asked, q)
	if d.err != nil {
		return Answer{}, d.err
	}
	return d.answers[q.Text], nil
}

// failAction fails an action step for good.
func failAction(context.Context, steps.Env, *steps.Claim) (steps.Result, error) {
	return steps.Result{}, steps.Fail("The forge refused the write.", errors.New("refused"))
}

// forgesWrap lets a test break every connection at once.
type forgesWrap struct{ h *harness }

func (f forgesWrap) ForConnection(ctx context.Context, id string) (forge.Forge, error) {
	f.h.mu.Lock()
	err := f.h.forgesErr
	f.h.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return f.h.factory.ForConnection(ctx, id)
}

func (f forgesWrap) Observe(id string, err error) { f.h.factory.Observe(id, err) }

var repoDocs = forge.Repo{Owner: "oak", Name: "docs"}

// addDocs adds a second repository of the same connection.
func (h *harness) addDocs() forge.Repository {
	h.t.Helper()
	h.forge.AddRepo(repoDocs)
	h.forge.SetPermission(repoDocs, "maint", forge.PermissionWrite)
	r, err := h.repos.CreateRepository(h.t.Context(), forge.Repository{ConnectionID: h.repo.ConnectionID, Repo: repoDocs, Enabled: true})
	if err != nil {
		h.t.Fatal(err)
	}
	return r
}

// handleIn delivers ev as the poller of repo would.
func (h *harness) handleIn(repo forge.Repository, ev forge.Event) {
	h.t.Helper()
	ev.Repo = repo.Repo
	if ev.At.IsZero() {
		ev.At = h.clock.Now()
	}
	h.do(func(e *Engine) error { return e.Sink().Handle(h.t.Context(), repo, ev) })
}

// tickEngine ticks the engine alone, n times, without finishing jobs.
func (h *harness) tickEngine(n int) {
	h.t.Helper()
	for range n {
		h.do(func(e *Engine) error { return e.Tick(h.t.Context()) })
	}
}

// pullRepo is where the fake forge.open_pull opens its pull request: the
// step's Target, which must be the repository its input names.
func pullRepo(env steps.Env) forge.Repo {
	want := repoA
	if ref, ok := env.Inputs["repository"].(string); ok {
		if _, owner, name, err := workflow.ParseRepository(ref); err == nil {
			want = forge.Repo{Owner: owner, Name: name}
		}
	}
	if env.Target.Repo != want || env.TargetForge == nil {
		panic(fmt.Sprintf("step target %s, want %s", env.Target.Repo, want))
	}
	return env.Target.Repo
}

func (h *harness) polledIn(repo forge.Repository) {
	h.t.Helper()
	h.do(func(e *Engine) error { return e.Sink().Polled(h.t.Context(), repo) })
}

func yamlDef(t *testing.T, src string) *workflow.Definition {
	t.Helper()
	d, err := workflow.DecodeYAML([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	return d
}
