package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/agent/agenttest"
	"github.com/robertjndw/oakestra-oakassistant/internal/auth"
	"github.com/robertjndw/oakestra-oakassistant/internal/blocks"
	"github.com/robertjndw/oakestra-oakassistant/internal/config"
	"github.com/robertjndw/oakestra-oakassistant/internal/engine"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobs"
	"github.com/robertjndw/oakestra-oakassistant/internal/llm"
	"github.com/robertjndw/oakestra-oakassistant/internal/oakestra"
	"github.com/robertjndw/oakestra-oakassistant/internal/oakestra/oakestratest"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

const llmTestKey = "sk-llm-secret-key-4711"

// fakeClock is the setup cache's clock.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

// fullEnv is a testEnv whose API has every dependency of the LLM, settings
// and setup routes, backed by in-process fakes.
type fullEnv struct {
	*testEnv
	llm     *llm.EndpointStore
	oak     *oakestratest.Fake
	model   *agenttest.Server
	clock   *fakeClock
	public  *httptest.Server
	publicN int
	// onPublic, when set, runs on every request to the public listener.
	onPublic func()
	opts     Options
	eng      *engine.Engine
}

const publicHost = "oak-root.example:8080"

type envConfig struct {
	mode      config.AdminAuthMode
	in        *auth.Introspector
	publicURL string
	// wrongOakestraLogin makes Oakestra reject the addon's credentials.
	wrongOakestraLogin bool
}

func newFullEnv(t *testing.T, c envConfig) *fullEnv {
	t.Helper()
	if c.mode == "" {
		c.mode = config.AdminAuthNone
	}
	base := newEnv(t, c.mode, c.in)
	box, err := store.NewSecretBox(bytes.Repeat([]byte{9}, store.SecretKeyLen))
	if err != nil {
		t.Fatal(err)
	}
	e := &fullEnv{testEnv: base, clock: &fakeClock{t: time.Unix(1_700_000_000, 0)}}
	e.llm = llm.NewEndpointStore(base.db, box)

	oakOpts := oakestratest.Options{}
	if c.wrongOakestraLogin {
		oakOpts.Users = map[string]string{"svc": "not-the-password"}
	}
	e.oak = oakestratest.New(oakOpts)
	oakSrv := httptest.NewServer(e.oak)
	t.Cleanup(oakSrv.Close)
	oak, err := oakestra.New(oakestratest.ClientOptions(oakSrv.URL, "svc", "pw"))
	if err != nil {
		t.Fatal(err)
	}

	e.model = agenttest.New(t)
	e.model.Models = []string{"good", "other"}
	e.model.Respond = func(req agenttest.Request, _ int) agenttest.Turn {
		if len(req.Tools) > 0 {
			return agenttest.ToolTurn("ping", "{}")
		}
		return agenttest.TextTurn("ok")
	}
	e.model.RequireKey = llmTestKey

	// The public listener, reached under a made-up host name: the check
	// refuses localhost, so the client dials the test server whatever the
	// URL says.
	e.public = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			e.publicN++
			if e.onPublic != nil {
				e.onPublic()
			}
			_, _ = w.Write([]byte("ok"))
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(e.public.Close)
	probe := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, e.public.Listener.Addr().String())
		},
	}}

	reg, err := blocks.Default()
	if err != nil {
		t.Fatal(err)
	}
	trigs, err := blocks.DefaultTriggers()
	if err != nil {
		t.Fatal(err)
	}
	m := jobs.New(jobs.Options{DB: base.db, Repos: base.forges, Forges: base.factory})
	e.eng = engine.New(engine.Options{DB: base.db, Jobs: m, Repos: base.forges, Forges: base.factory, Steps: reg,
		Triggers: trigs, Box: box})
	e.opts = Options{
		Engine: e.eng, Jobs: m,
		DB: base.db, Forges: base.forges, Factory: base.factory, LLM: e.llm, Oakestra: oak,
		PublicURL: c.publicURL, HTTPClient: probe, SetupCacheTTL: time.Minute, Now: e.clock.Now,
		AuthMode: c.mode, Introspector: c.in,
	}
	e.h = New(e.opts).Handler()
	return e
}

func (e *fullEnv) createEndpoint(model string) llmEndpointJSON {
	e.t.Helper()
	body, _ := json.Marshal(map[string]any{"name": "local", "base_url": e.model.BaseURL(), "api_key": llmTestKey, "default_model": model})
	var out llmEndpointJSON
	e.call(http.MethodPost, Prefix+"/llm-endpoints", string(body), http.StatusCreated, &out)
	return out
}

func (e *fullEnv) setup() setupJSON {
	e.t.Helper()
	var s setupJSON
	e.call(http.MethodGet, Prefix+"/setup", "", http.StatusOK, &s)
	return s
}

func (e *fullEnv) verifyStep(id string) stepJSON {
	e.t.Helper()
	var s stepJSON
	e.call(http.MethodPost, Prefix+"/setup/"+id+"/verify", "", http.StatusOK, &s)
	return s
}

func statuses(s setupJSON) string {
	out := make([]string, len(s.Steps))
	for i, st := range s.Steps {
		out[i] = st.Status
	}
	return strings.Join(out, ",")
}

var stepOrder = []string{StepOakestra, StepPublicURL, StepConnection, StepAccess, StepLLMEndpoint, StepDecisionModel, StepWorkflow, StepTestRun}

// addWebhookWorkflow saves a workflow that needs no connection (a webhook
// trigger), so the workflow step can be done on an install without a forge.
func (e *fullEnv) addWebhookWorkflow(name string, enabled bool) {
	e.t.Helper()
	d, err := workflow.DecodeYAML([]byte(`name: ` + name + `
triggers: [{id: alerts, event: webhook.received}]
steps:
  - {id: sum, uses: agent.run, with: {workspace: none, prompt: 'Summarize {{ event.body }}', output: {answer: string}}}
`))
	if err != nil {
		e.t.Fatal(err)
	}
	if _, err := e.eng.Save(e.t.Context(), engine.SaveRequest{Definition: d, Enabled: &enabled, By: "admin"}); err != nil {
		e.t.Fatal(err)
	}
}

// readyUntil does what a user would to finish every step before stop, so
// stop is the first one not done. "done" finishes the workflow step too.
func (e *fullEnv) readyUntil(stop string) {
	e.t.Helper()
	finished := func(step string) bool {
		return stop == "done" || slices.Index(stepOrder, step) < slices.Index(stepOrder, stop)
	}
	if finished(StepOakestra) {
		e.oak.AddCluster("c1", "127.0.0.1")
		if _, err := e.oak.AddNode("c1", oakestratest.NodeSpec{Name: "n1"}); err != nil {
			e.t.Fatal(err)
		}
	}
	if finished(StepConnection) {
		e.createConnection("gh")
	}
	if finished(StepAccess) {
		e.fake.AddRepo(forge.Repo{Owner: "o", Name: "r"})
	}
	if finished(StepLLMEndpoint) {
		// The checklist never calls the model on its own; the check is
		// the one an admin asks for.
		ep := e.createEndpoint("good")
		e.call(http.MethodPost, Prefix+"/llm-endpoints/"+ep.ID+"/verify", "", http.StatusOK, nil)
	}
	if finished(StepWorkflow) {
		e.addWebhookWorkflow("Alerts", true)
	}
}

func TestSetupFreshInstall(t *testing.T) {
	e := newFullEnv(t, envConfig{publicURL: "http://" + publicHost})
	s := e.setup()
	if s.Complete {
		t.Fatal("a fresh install is complete")
	}
	var ids []string
	for _, st := range s.Steps {
		ids = append(ids, st.ID)
		if st.Title == "" || st.Description == "" || st.Checks == nil {
			t.Errorf("step %s misses title, description or checks: %+v", st.ID, st)
		}
	}
	if got := strings.Join(ids, ","); got != "oakestra,public_url,forge_connection,forge_access,llm_endpoint,decision_model,workflow,test_run" {
		t.Fatalf("steps = %s", got)
	}
	if got := statuses(s); got != "todo,blocked,blocked,blocked,blocked,blocked,blocked,blocked" {
		t.Fatalf("statuses = %s", got)
	}
	if s.Steps[0].Message == "" || s.Steps[0].Hint == "" || s.Steps[1].Message == "" {
		t.Fatalf("todo and blocked steps explain themselves: %+v %+v", s.Steps[0], s.Steps[1])
	}
	a := s.Steps[2].Action
	if a == nil || a.Kind != "registration" || a.Platform != "github" || a.Route != Prefix+"/connections/registration" {
		t.Fatalf("forge_connection action = %+v", a)
	}
	// The only platform's text is shown before any connection exists.
	if st := s.Steps[2]; st.Platform != "github" || st.Title != "Create the GitHub App" || s.Steps[3].Platform != "github" {
		t.Fatalf("connection steps = %+v %+v", st, s.Steps[3])
	}
	if s.Steps[0].Platform != "" {
		t.Fatalf("oakestra step names a platform: %+v", s.Steps[0])
	}
}

func TestSetupSteps(t *testing.T) {
	tests := []struct {
		name      string
		publicURL string
		prepare   func(e *fullEnv)
		step      string
		want      string // status
		msg, hint string // substrings
	}{
		{"oakestra wrong password", "", func(e *fullEnv) {
		}, StepOakestra, stepFailing, "rejected the user name or password", "OAS_OAKESTRA_PASSWORD"},
		{"oakestra no cluster", "", func(e *fullEnv) {}, StepOakestra, stepTodo, "no cluster", "root orchestrator"},
		{"oakestra no active node", "", func(e *fullEnv) {
			e.oak.AddCluster("c1", "127.0.0.1")
		}, StepOakestra, stepTodo, "none of its worker nodes", "NodeEngine"},
		{"oakestra ok", "", func(e *fullEnv) { e.readyUntil(StepPublicURL) }, StepOakestra, stepDone, "worker node", ""},

		{"public url unset", "", func(e *fullEnv) { e.readyUntil(StepPublicURL) }, StepPublicURL, stepTodo, "not set", "root orchestrator"},
		{"public url localhost", "http://localhost:8080", func(e *fullEnv) { e.readyUntil(StepPublicURL) },
			StepPublicURL, stepFailing, "localhost", "as your worker nodes see it"},
		{"public url loopback ip", "http://127.0.0.1:8080", func(e *fullEnv) { e.readyUntil(StepPublicURL) },
			StepPublicURL, stepFailing, "localhost", "plus the port"},
		{"public url unreachable", "http://" + publicHost, func(e *fullEnv) {
			e.readyUntil(StepPublicURL)
			e.public.Close()
		}, StepPublicURL, stepFailing, "does not answer", "OAS_PUBLIC_URL"},
		{"public url ok", "http://" + publicHost, func(e *fullEnv) { e.readyUntil(StepPublicURL) }, StepPublicURL, stepDone, "answered", ""},

		{"github app none", "http://" + publicHost, func(e *fullEnv) { e.readyUntil(StepConnection) }, StepConnection, stepTodo, "No account for GitHub", "Create the GitHub App"},
		{"github app bad permissions", "http://" + publicHost, func(e *fullEnv) {
			e.readyUntil(StepConnection)
			e.createConnection("gh")
			e.fake.FailCheck(forge.CheckPermissions, "The App lacks Issues: write.", "Open the App's Permissions page.")
		}, StepConnection, stepFailing, "Issues: write", "Permissions page"},
		{"github app ok", "http://" + publicHost, func(e *fullEnv) {
			e.readyUntil(StepConnection)
			e.createConnection("gh")
		}, StepConnection, stepDone, "accepted", ""},

		{"github install none", "http://" + publicHost, func(e *fullEnv) {
			e.readyUntil(StepAccess)
		}, StepAccess, stepFailing, "no repository", "Install App"},
		{"github install check fails", "http://" + publicHost, func(e *fullEnv) {
			e.readyUntil(StepAccess)
			e.fake.FailCheck(forge.CheckInstallations, "The App is not installed anywhere.", "")
		}, StepAccess, stepFailing, "not installed anywhere", "Install App"},
		{"github install ok", "http://" + publicHost, func(e *fullEnv) {
			e.readyUntil(StepAccess)
			e.fake.AddRepo(forge.Repo{Owner: "o", Name: "r"})
		}, StepAccess, stepDone, "o/r", ""},

		{"llm none", "http://" + publicHost, func(e *fullEnv) { e.readyUntil(StepLLMEndpoint) }, StepLLMEndpoint, stepTodo, "No language model", "OpenAI-compatible"},
		{"llm wrong model", "http://" + publicHost, func(e *fullEnv) {
			e.readyUntil(StepLLMEndpoint)
			e.createEndpoint("missing-model")
		}, StepLLMEndpoint, stepFailing, `"missing-model" is not offered`, "Available models: good, other"},
		{"llm no tool calls", "http://" + publicHost, func(e *fullEnv) {
			e.readyUntil(StepLLMEndpoint)
			e.createEndpoint("good")
			e.model.Respond = func(agenttest.Request, int) agenttest.Turn { return agenttest.TextTurn("hello") }
		}, StepLLMEndpoint, stepFailing, "instead of calling", "--enable-auto-tool-choice"},
		{"llm ok", "http://" + publicHost, func(e *fullEnv) {
			e.readyUntil(StepLLMEndpoint)
			e.createEndpoint("good")
		}, StepLLMEndpoint, stepDone, "can call tools", ""},

		{"workflow none", "http://" + publicHost, func(e *fullEnv) { e.readyUntil(StepWorkflow) }, StepWorkflow, stepTodo, "No workflow exists", "New workflow"},
		{"workflow only disabled", "http://" + publicHost, func(e *fullEnv) {
			e.readyUntil(StepWorkflow)
			e.addWebhookWorkflow("Off", false)
		}, StepWorkflow, stepTodo, "No workflow is switched on", "switch it on"},
		{"workflow enabled", "http://" + publicHost, func(e *fullEnv) {
			e.readyUntil(StepWorkflow)
			e.addWebhookWorkflow("Off", false)
			e.addWebhookWorkflow("On", true)
		}, StepWorkflow, stepDone, "switched on", ""},

		{"test run todo", "http://" + publicHost, func(e *fullEnv) { e.readyUntil("done") }, StepTestRun, stepTodo, "No test run", "Dry run"},
		{"test run done", "http://" + publicHost, func(e *fullEnv) {
			e.readyUntil("done")
			e.dryRunDone()
		}, StepTestRun, stepDone, "finished successfully", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e := newFullEnv(t, envConfig{publicURL: tc.publicURL, wrongOakestraLogin: tc.name == "oakestra wrong password"})
			tc.prepare(e)
			got := e.verifyStep(tc.step)
			if got.Status != tc.want {
				t.Fatalf("status = %s, want %s: %+v", got.Status, tc.want, got)
			}
			if !strings.Contains(got.Message, tc.msg) || !strings.Contains(got.Hint, tc.hint) {
				t.Fatalf("message %q hint %q, want %q and %q", got.Message, got.Hint, tc.msg, tc.hint)
			}
			if got.Status == stepFailing && (got.Message == "" || got.Hint == "") {
				t.Fatalf("a failing step needs message and hint: %+v", got)
			}
		})
	}
}

func TestSetupCompleteOnlyWhenAllDone(t *testing.T) {
	e := newFullEnv(t, envConfig{publicURL: "http://" + publicHost})
	e.readyUntil("done")
	e.verifyStep(StepWorkflow)
	s := e.setup()
	if s.Complete || statuses(s) != "done,done,done,done,done,todo,done,todo" {
		t.Fatalf("complete = %v, statuses = %s", s.Complete, statuses(s))
	}
	e.dryRunDone()
	e.verifyStep(StepTestRun)
	s = e.setup()
	if !s.Complete || statuses(s) != "done,done,done,done,done,todo,done,done" {
		t.Fatalf("complete = %v, statuses = %s", s.Complete, statuses(s))
	}
	// The forge steps are optional: an account that breaks again shows as
	// failing but neither blocks the steps after it nor reopens the
	// checklist.
	e.fake.FailCheck(forge.CheckPermissions, "The App lost a permission.", "Open the App.")
	e.clock.Advance(time.Hour)
	s = e.setup()
	if !s.Complete || statuses(s) != "done,done,failing,todo,done,todo,done,done" {
		t.Fatalf("complete = %v, statuses = %s", s.Complete, statuses(s))
	}
}

func TestSetupTestRunSourceError(t *testing.T) {
	e := newFullEnv(t, envConfig{publicURL: "http://" + publicHost})
	e.readyUntil("done")
	// A runs table the engine cannot read makes its query fail.
	if _, err := e.db.ExecContext(t.Context(), `ALTER TABLE runs RENAME TO runs_gone`); err != nil {
		t.Fatal(err)
	}
	st := e.verifyStep(StepTestRun)
	if st.Status != stepFailing || strings.Contains(st.Message, "runs") {
		t.Fatalf("with a failing source: %+v", st)
	}
}

func TestSetupCacheAndVerifyBypass(t *testing.T) {
	e := newFullEnv(t, envConfig{publicURL: "http://" + publicHost})
	e.readyUntil(StepLLMEndpoint)
	e.setup()
	first := e.publicN
	if first == 0 {
		t.Fatal("the public URL step never ran")
	}
	e.setup()
	e.setup()
	if e.publicN != first {
		t.Fatalf("cached page loads probed %d times, want %d", e.publicN, first)
	}
	e.verifyStep(StepPublicURL)
	if e.publicN != first+1 {
		t.Fatalf("verify probed %d times, want %d", e.publicN, first+1)
	}
	e.clock.Advance(2 * time.Minute)
	e.setup()
	if e.publicN != first+2 {
		t.Fatalf("expired cache probed %d times, want %d", e.publicN, first+2)
	}
	// A write through the API drops the cache without waiting for the TTL.
	e.createEndpoint("good")
	e.setup()
	if e.publicN != first+3 {
		t.Fatalf("after a write probed %d times, want %d", e.publicN, first+3)
	}
}

// Loading the checklist never makes the model generate: the LLM step shows
// the stored result of the last check an admin asked for, with its time,
// and asks for a check when there is none or the settings changed.
func TestSetupLLMStepNeverCallsTheModelOnLoad(t *testing.T) {
	e := newFullEnv(t, envConfig{publicURL: "http://" + publicHost})
	e.readyUntil(StepLLMEndpoint)
	ep := e.createEndpoint("good")
	llmStep := func() stepJSON {
		e.t.Helper()
		e.clock.Advance(time.Hour)
		return e.setup().Steps[slices.Index(stepOrder, StepLLMEndpoint)]
	}
	st := llmStep()
	if st.Status != stepTodo || !strings.Contains(st.Hint, "Press Check") || st.CheckedAt != nil {
		t.Fatalf("never checked: %+v", st)
	}
	if n := len(e.model.Requests()); n != 0 || e.model.ModelListings() != 0 {
		t.Fatalf("a page load called the model: %d chats, %d listings", n, e.model.ModelListings())
	}

	if v := e.verifyStep(StepLLMEndpoint); v.Status != stepDone || v.CheckedAt == nil {
		t.Fatalf("verify = %+v", v)
	}
	chats := len(e.model.Requests())
	if chats == 0 {
		t.Fatal("the verify route did not call the model")
	}
	for range 3 {
		if st := llmStep(); st.Status != stepDone || st.CheckedAt == nil {
			t.Fatalf("after a check: %+v", st)
		}
	}
	if n := len(e.model.Requests()); n != chats {
		t.Fatalf("page loads made %d model calls", n-chats)
	}

	e.call(http.MethodPatch, Prefix+"/llm-endpoints/"+ep.ID, `{"default_model":"other"}`, http.StatusOK, nil)
	if st := llmStep(); st.Status != stepTodo || !strings.Contains(st.Message, "changed") || !strings.Contains(st.Hint, "Press Check") {
		t.Fatalf("after a change: %+v", st)
	}
	// The endpoint's own verify route counts as a check too.
	e.call(http.MethodPost, Prefix+"/llm-endpoints/"+ep.ID+"/verify", "", http.StatusOK, nil)
	if st := llmStep(); st.Status != stepDone {
		t.Fatalf("after the endpoint's verify: %+v", st)
	}
	if n := len(e.model.Requests()); n != 2*chats {
		t.Fatalf("model calls = %d, want %d", n, 2*chats)
	}
}

// A request that hangs up while a check runs does not keep the result out
// of the cache, so reloading in a loop does not repeat the check.
func TestSetupCachesChecksOfCancelledRequests(t *testing.T) {
	e := newFullEnv(t, envConfig{publicURL: "http://" + publicHost})
	e.readyUntil(StepConnection)
	for range 5 {
		ctx, cancel := context.WithCancel(t.Context())
		// The client hangs up while the server probes its public URL.
		e.onPublic = cancel
		req := httptest.NewRequestWithContext(ctx, http.MethodGet, Prefix+"/setup", http.NoBody)
		e.h.ServeHTTP(httptest.NewRecorder(), req)
	}
	e.onPublic = nil
	// The detached checks finish on their own; the next load waits for or
	// reuses them instead of starting new ones.
	s := e.setup()
	if statuses(s) != "done,done,todo,todo,todo,blocked,blocked,blocked" {
		t.Fatalf("statuses = %s", statuses(s))
	}
	if e.publicN != 1 {
		t.Fatalf("public URL probed %d times, want 1", e.publicN)
	}
}

// Readers who are not admins never make the server call Oakestra, GitHub,
// the public URL or the model: they get what is cached or stored, and the
// stored results survive a restart.
func TestSetupNonAdminGetsOnlyCachedOrStoredResults(t *testing.T) {
	sm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/user/alice":
			_, _ = w.Write([]byte(`{"name":"alice","roles":["Admin"]}`))
		case "/api/user/bob":
			_, _ = w.Write([]byte(`{"name":"bob","roles":["Application_Provider"]}`))
		default:
			w.WriteHeader(http.StatusUnauthorized)
		}
	}))
	t.Cleanup(sm.Close)
	e := newFullEnv(t, envConfig{publicURL: "http://" + publicHost})
	e.readyUntil("done") // as an admin in none mode: checks the connection and the model
	e.opts.AuthMode, e.opts.Introspector = config.AdminAuthIntrospect, auth.NewIntrospector(sm.URL+"/api", sm.Client())

	// A restarted server: nothing cached, only what the database holds.
	e.h = New(e.opts).Handler()
	get := func(token string) setupJSON {
		t.Helper()
		code, raw := e.do(http.MethodGet, Prefix+"/setup", "", token)
		var s setupJSON
		if code != http.StatusOK || json.Unmarshal(raw, &s) != nil {
			t.Fatalf("GET /setup = %d %s", code, raw)
		}
		return s
	}
	calls := func() int {
		return e.publicN + len(e.model.Requests()) + e.model.ModelListings() + e.fake.Calls("VerifyConnection") +
			e.fake.Calls("VerifyRepository") + e.fake.Calls("Discover")
	}
	before := calls()
	s := get(jwt("bob"))
	if got := calls(); got != before {
		t.Fatalf("a non-admin page load made %d outbound calls", got-before)
	}
	if st := s.Steps[0]; st.Status != stepTodo || !strings.Contains(st.Hint, "administrator") {
		t.Fatalf("unchecked step for a non-admin: %+v", st)
	}

	// The admin's load checks for real; the non-admin then sees the cache.
	s = get(jwt("alice"))
	if statuses(s) != "done,done,done,done,done,todo,done,todo" {
		t.Fatalf("admin statuses = %s", statuses(s))
	}
	before = calls()
	if s := get(jwt("bob")); statuses(s) != "done,done,done,done,done,todo,done,todo" {
		t.Fatalf("non-admin after the admin = %s", statuses(s))
	}
	if got := calls(); got != before {
		t.Fatalf("a non-admin page load made %d outbound calls", got-before)
	}

	// Without a cache the stored connection, model and poll results stand
	// in for the steps that have them.
	e.h = New(e.opts).Handler()
	s = get(jwt("bob"))
	for _, id := range []string{StepConnection, StepAccess, StepLLMEndpoint, StepWorkflow} {
		st := s.Steps[slices.Index(stepOrder, id)]
		if st.Status == stepBlocked || (id == StepLLMEndpoint || id == StepWorkflow) && st.Status == stepDone {
			// Behind the unchecked Oakestra step, so ask the stored results
			// directly.
			continue
		}
		t.Fatalf("%s for a non-admin after a restart: %+v", id, st)
	}
	a := New(e.opts)
	for _, st := range a.setupSteps(t.Context()) {
		if st.stored == nil {
			continue
		}
		res, ok := st.stored(t.Context())
		if !ok || res.Status != stepDone || res.CheckedAt.IsZero() {
			t.Fatalf("stored %s = %+v, %v", st.id, res, ok)
		}
	}
	if got := calls(); got != before {
		t.Fatalf("stored results made %d outbound calls", got-before)
	}
}

func TestSetupVerifyRoute(t *testing.T) {
	e := newFullEnv(t, envConfig{publicURL: "http://" + publicHost})
	if code, raw := e.do(http.MethodPost, Prefix+"/setup/nope/verify", "", ""); code != http.StatusNotFound {
		t.Fatalf("unknown step = %d %s", code, raw)
	}
	// A later step cannot be verified before its predecessors are done.
	if st := e.verifyStep(StepLLMEndpoint); st.Status != stepBlocked {
		t.Fatalf("llm_endpoint = %+v", st)
	}
}

func TestSetupAuth(t *testing.T) {
	sm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/user/alice":
			_, _ = w.Write([]byte(`{"name":"alice","roles":["Admin"]}`))
		case "/api/user/bob":
			_, _ = w.Write([]byte(`{"name":"bob","roles":["Application_Provider"]}`))
		default:
			w.WriteHeader(http.StatusUnauthorized)
		}
	}))
	t.Cleanup(sm.Close)
	e := newFullEnv(t, envConfig{mode: config.AdminAuthIntrospect, in: auth.NewIntrospector(sm.URL+"/api", sm.Client())})
	tests := []struct {
		name, method, path, body, token string
		want                            int
	}{
		{"setup without token", http.MethodGet, "/setup", "", "", http.StatusUnauthorized},
		{"setup as user", http.MethodGet, "/setup", "", jwt("bob"), http.StatusOK},
		{"verify as user", http.MethodPost, "/setup/oakestra/verify", "", jwt("bob"), http.StatusForbidden},
		{"verify as admin", http.MethodPost, "/setup/oakestra/verify", "", jwt("alice"), http.StatusOK},
		{"settings as user", http.MethodGet, "/settings", "", jwt("bob"), http.StatusOK},
		{"patch settings as user", http.MethodPatch, "/settings", `{"max_concurrent_jobs":"3"}`, jwt("bob"), http.StatusForbidden},
		{"list endpoints as user", http.MethodGet, "/llm-endpoints", "", jwt("bob"), http.StatusOK},
		{"create endpoint as user", http.MethodPost, "/llm-endpoints", `{"name":"x"}`, jwt("bob"), http.StatusForbidden},
		{"patch endpoint as user", http.MethodPatch, "/llm-endpoints/l_x", `{"name":"x"}`, jwt("bob"), http.StatusForbidden},
		{"delete endpoint as user", http.MethodDelete, "/llm-endpoints/l_x", "", jwt("bob"), http.StatusForbidden},
		{"verify endpoint as user", http.MethodPost, "/llm-endpoints/l_x/verify", "", jwt("bob"), http.StatusForbidden},
		{"models as user", http.MethodGet, "/llm-endpoints/l_x/models", "", jwt("bob"), http.StatusForbidden},
		{"models as admin, missing", http.MethodGet, "/llm-endpoints/l_x/models", "", jwt("alice"), http.StatusNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, raw := e.do(tt.method, Prefix+tt.path, tt.body, tt.token)
			if code != tt.want {
				t.Fatalf("status = %d, want %d: %s", code, tt.want, raw)
			}
			if code >= 400 {
				errCode(t, raw)
			}
		})
	}
}

// A webhook or schedule workflow needs no forge, so the checklist is
// complete without any connection once the rest is done.
func TestSetupCompleteWithoutForge(t *testing.T) {
	e := newFullEnv(t, envConfig{publicURL: "http://" + publicHost})
	e.oak.AddCluster("c1", "127.0.0.1")
	if _, err := e.oak.AddNode("c1", oakestratest.NodeSpec{Name: "n1"}); err != nil {
		t.Fatal(err)
	}
	ep := e.createEndpoint("good")
	e.call(http.MethodPost, Prefix+"/llm-endpoints/"+ep.ID+"/verify", "", http.StatusOK, nil)
	e.addWebhookWorkflow("Alerts", true)
	e.dryRunDone()
	e.verifyStep(StepTestRun)

	s := e.setup()
	if !s.Complete || statuses(s) != "done,done,todo,todo,done,todo,done,done" {
		t.Fatalf("complete = %v, statuses = %s", s.Complete, statuses(s))
	}
	for _, id := range []string{StepConnection, StepAccess} {
		if st := s.Steps[slices.Index(stepOrder, id)]; !st.Optional || st.Status == stepBlocked {
			t.Fatalf("%s = %+v", id, st)
		}
	}
}

// An optional forge step that is not done leaves every later step
// verifiable, where a required one would block them.
func TestSetupOptionalForgeStepBlocksNothing(t *testing.T) {
	e := newFullEnv(t, envConfig{publicURL: "http://" + publicHost})
	e.readyUntil(StepConnection)
	if st := e.verifyStep(StepConnection); st.Status != stepTodo {
		t.Fatalf("connection = %+v", st)
	}
	if st := e.verifyStep(StepLLMEndpoint); st.Status != stepTodo || strings.Contains(st.Message, "first") {
		t.Fatalf("llm_endpoint behind an undone optional step = %+v", st)
	}
}

// dryRunDone stores a dry run that ended done, which is what the test run
// step looks for.
func (e *fullEnv) dryRunDone() {
	e.t.Helper()
	for _, q := range []string{
		// Deleted, so it is not one the workflow step counts.
		`INSERT INTO workflows (id, name, enabled, version, deleted_at, created_at, updated_at) VALUES ('w_dry', 'dry', 0, 1, 1, 1, 1)`,
		`INSERT INTO runs (id, workflow_id, version, item_kind, item_number, dedupe_key, state, dry_run, created_at, updated_at)
			VALUES ('u_dry', 'w_dry', 1, '', 0, 'dry', 'done', 1, 1, 1)`,
	} {
		if _, err := e.db.ExecContext(e.t.Context(), q); err != nil {
			e.t.Fatal(err)
		}
	}
}

// A failing check does not hide the finished steps after it.
func TestSetupShowsFinishedStepsBehindAFailure(t *testing.T) {
	e := newFullEnv(t, envConfig{publicURL: "http://127.0.0.1:8080"})
	e.oak.AddCluster("c1", "127.0.0.1")
	if _, err := e.oak.AddNode("c1", oakestratest.NodeSpec{Name: "n1"}); err != nil {
		t.Fatal(err)
	}
	ep := e.createEndpoint("good")
	e.call(http.MethodPost, Prefix+"/llm-endpoints/"+ep.ID+"/verify", "", http.StatusOK, nil)
	e.addWebhookWorkflow("Alerts", true)
	s := e.setup()
	if got := statuses(s); got != "done,failing,blocked,blocked,done,todo,done,todo" || s.Complete {
		t.Fatalf("statuses = %s, complete %v", got, s.Complete)
	}
	// Forcing a step behind the failure must not call the model.
	if st := e.verifyStep(StepLLMEndpoint); st.Status != stepBlocked {
		t.Fatalf("verify of a step behind a failure = %+v", st)
	}
}
