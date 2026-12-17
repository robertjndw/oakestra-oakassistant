package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/auth"
	"github.com/robertjndw/oakestra-oakassistant/internal/config"
	"github.com/robertjndw/oakestra-oakassistant/internal/engine"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge/forgetest"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobs"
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

// flowEnv is testEnv with the job system and the workflow engine over the
// real step types, on a fake forge with one connection ("fake") and one
// repository (oak/app). Neither the jobs nor the engine are ticked, so runs
// and jobs stay where the routes put them unless a test ticks.
type flowEnv struct {
	*testEnv
	repo forge.Repository
	conn forge.Connection
	eng  *engine.Engine
	m    *jobs.Manager
	now  time.Time

	mu    sync.Mutex
	clock time.Time
}

// advance moves the env's clock, so rows created after it sort after the
// ones before.
func (e *flowEnv) advance(d time.Duration) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.clock = e.clock.Add(d)
}

func newFlowEnv(t *testing.T) *flowEnv {
	t.Helper()
	return newFlowEnvAuth(t, config.AdminAuthNone, nil)
}

func newFlowEnvAuth(t *testing.T, mode config.AdminAuthMode, in *auth.Introspector) *flowEnv {
	t.Helper()
	db, err := store.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	box, err := store.NewSecretBox(bytes.Repeat([]byte{7}, store.SecretKeyLen))
	if err != nil {
		t.Fatal(err)
	}
	fake := forgetest.New("oak-bot[bot]")
	r := forge.Repo{Owner: "oak", Name: "app"}
	fake.AddRepo(r)
	fake.SetDefaultBranch(r, forge.Branch{Name: "main", SHA: "0000000000000000000000000000000000000001"})
	forges := forge.NewStore(db, box)
	factory := forge.NewFactory(forges, nil, nil, forgetest.Driver(fake))
	conn, err := forges.CreateConnection(t.Context(), forge.ConnectionInput{Name: "fake", Kind: forgetest.Kind,
		BaseURL: "https://forge.example/api", Secret: []byte("token")})
	if err != nil {
		t.Fatal(err)
	}
	repo, err := forges.CreateRepository(t.Context(), forge.Repository{ConnectionID: conn.ID, Repo: r, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	fe := &flowEnv{repo: repo, conn: conn, now: now, clock: now}
	clock := func() time.Time {
		fe.mu.Lock()
		defer fe.mu.Unlock()
		return fe.clock
	}
	m := jobs.New(jobs.Options{DB: db, Repos: forges, Forges: factory, Now: clock})
	reg := steps.NewRegistry(workflow.Builtin())
	for _, err := range []error{review.Register(reg), triagestep.Register(reg, ""), enrichstep.Register(reg),
		agentstep.Register(reg), fixstep.Register(reg, ""), forgeact.Register(reg)} {
		if err != nil {
			t.Fatal(err)
		}
	}
	eng := engine.New(engine.Options{DB: db, Jobs: m, Repos: forges, Forges: factory, Steps: reg, Now: clock})
	a := New(Options{DB: db, Forges: forges, Factory: factory, AuthMode: mode, Introspector: in, Jobs: m,
		Engine: eng, FeatureOutcomes: m, Now: clock})
	fe.testEnv = &testEnv{t: t, h: a.Handler(), db: db, fake: fake, forges: forges, factory: factory}
	fe.eng, fe.m = eng, m
	return fe
}

// template is a built-in template's YAML with the env's repository filled
// in, as an admin would save it.
func (e *flowEnv) template(id string) string {
	e.t.Helper()
	tp, ok := workflow.LookupTemplate(id)
	if !ok {
		e.t.Fatalf("no template %s", id)
	}
	return strings.Replace(string(tp.YAML), "repositories: []", "repositories: [fake:oak/app]", 1)
}

// createWorkflow saves the YAML as a new workflow through the API.
func (e *flowEnv) createWorkflow(yaml string) savedJSON {
	e.t.Helper()
	var s savedJSON
	e.call(http.MethodPost, Prefix+"/workflows", mustJSON(map[string]any{"yaml": yaml}), http.StatusCreated, &s)
	return s
}

// example records a request and its answer for the API contract when
// OAS_API_EXAMPLES names a directory; it changes nothing otherwise.
func (e *flowEnv) example(name, method, path, body string) (code int, raw []byte) {
	e.t.Helper()
	code, raw = e.do(method, path, body, "")
	dir := os.Getenv("OAS_API_EXAMPLES")
	if dir == "" {
		return code, raw
	}
	var pretty bytes.Buffer
	if json.Indent(&pretty, raw, "", "  ") != nil {
		pretty.Reset()
		pretty.Write(raw)
	}
	var req bytes.Buffer
	if body != "" && json.Indent(&req, []byte(body), "", "  ") != nil {
		req.Reset()
		req.WriteString(body)
	}
	out := "### " + name + "\n\n" + method + " " + path + "\n"
	if req.Len() > 0 {
		out += "\n```json\n" + req.String() + "\n```\n"
	}
	out += "\n" + http.StatusText(code) + " (" + itoa(code) + ")\n\n```\n" + pretty.String() + "\n```\n\n"
	f, err := os.OpenFile(dir+"/examples.md", os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if _, err := f.WriteString(out); err != nil {
		e.t.Fatal(err)
	}
	return code, raw
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

// handler is the env's handler for tests that need raw responses.
func (e *flowEnv) raw(method, path, body, contentType string) *httptest.ResponseRecorder {
	e.t.Helper()
	req := httptest.NewRequestWithContext(e.t.Context(), method, path, strings.NewReader(body))
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return rec
}
