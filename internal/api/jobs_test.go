package api

import (
	"bytes"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/config"
	"github.com/robertjndw/oakestra-oakassistant/internal/features"
	"github.com/robertjndw/oakestra-oakassistant/internal/features/prreview"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge/forgetest"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobs"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
)

// newJobsEnv is newEnv with the job system: a Manager that is never
// ticked, so jobs stay where the routes put them. Pull request review is
// always registered; impls adds more features.
func newJobsEnv(t *testing.T, impls ...features.Feature) (*testEnv, forge.Repository, *features.Registry) {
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
	reg := features.Builtin(append([]features.Feature{prreview.New()}, impls...)...)
	m := jobs.New(jobs.Options{DB: db, Repos: forges, Forges: factory, Features: reg})
	a := New(Options{DB: db, Forges: forges, Factory: factory, AuthMode: config.AdminAuthNone, Features: reg, Jobs: m})
	return &testEnv{t: t, h: a.Handler(), db: db, fake: fake, forges: forges, factory: factory}, repo, reg
}

func TestJobRoutes(t *testing.T) {
	e, repo, reg := newJobsEnv(t)
	setMode := func(m features.Mode) {
		t.Helper()
		if err := reg.SetModes(t.Context(), e.db, repo.ID, map[string]features.Mode{features.PRReview: m}); err != nil {
			t.Fatal(err)
		}
	}
	setMode(features.ModeOff)
	pr := e.fake.AddPull(repo.Repo, forge.PullRequest{Title: "Add things", Author: forge.User{Login: "alice"}})
	body := func(feature string, n int, dry bool) string {
		return fmt.Sprintf(`{"repository_id":%q,"feature":%q,"number":%d,"dry_run":%v}`, repo.ID, feature, n, dry)
	}

	code, raw := e.do(http.MethodPost, Prefix+"/jobs", body("pr_review", pr.Number, false), "")
	if code != http.StatusConflict || errCode(t, raw) != "invalid_state" {
		t.Fatalf("trigger of an off feature = %d %s", code, raw)
	}
	var dry jobJSON
	e.call(http.MethodPost, Prefix+"/jobs", body("pr_review", pr.Number, true), http.StatusCreated, &dry)
	if !dry.DryRun || dry.State != jobs.StateQueued || dry.Subject.Kind != "pull" || dry.Subject.Title != "Add things" {
		t.Errorf("dry run job = %+v", dry)
	}

	setMode(features.ModeSuggest)
	var first, again jobJSON
	e.call(http.MethodPost, Prefix+"/jobs", body("pr_review", pr.Number, false), http.StatusCreated, &first)
	e.call(http.MethodPost, Prefix+"/jobs", body("pr_review", pr.Number, false), http.StatusOK, &again)
	if again.ID != first.ID || first.Mode != features.ModeSuggest {
		t.Errorf("second trigger made %s (first %s), mode %s", again.ID, first.ID, first.Mode)
	}

	var list []jobJSON
	e.call(http.MethodGet, Prefix+"/jobs?repository_id="+repo.ID+"&state=queued", "", http.StatusOK, &list)
	if len(list) != 2 {
		t.Errorf("listed %d jobs", len(list))
	}
	e.call(http.MethodGet, Prefix+"/jobs?repository_id=r_other", "", http.StatusOK, &list)
	if len(list) != 0 {
		t.Errorf("other repository listed %d jobs", len(list))
	}

	var detail jobDetailJSON
	e.call(http.MethodGet, Prefix+"/jobs/"+first.ID, "", http.StatusOK, &detail)
	if detail.ID != first.ID || detail.Events == nil {
		t.Errorf("detail = %+v", detail)
	}

	var cancelled jobJSON
	e.call(http.MethodPost, Prefix+"/jobs/"+first.ID+"/cancel", "", http.StatusOK, &cancelled)
	if cancelled.State != jobs.StateCancelled || !strings.Contains(cancelled.Error, "Cancelled") {
		t.Errorf("cancelled = %+v", cancelled)
	}
	code, raw = e.do(http.MethodPost, Prefix+"/jobs/"+first.ID+"/cancel", "", "")
	if code != http.StatusConflict || errCode(t, raw) != "invalid_state" {
		t.Errorf("second cancel = %d %s", code, raw)
	}
	var retried jobJSON
	e.call(http.MethodPost, Prefix+"/jobs/"+first.ID+"/retry", "", http.StatusOK, &retried)
	if retried.ID != first.ID || retried.State != jobs.StateQueued {
		t.Errorf("retried = %+v", retried)
	}
	code, _ = e.do(http.MethodPost, Prefix+"/jobs/"+first.ID+"/retry", "", "")
	if code != http.StatusConflict {
		t.Errorf("retry of a queued job = %d", code)
	}

	tests := []struct {
		name, method, path, body string
		want                     int
	}{
		{"unknown job", http.MethodGet, Prefix + "/jobs/j_missing", "", http.StatusNotFound},
		{"retry unknown", http.MethodPost, Prefix + "/jobs/j_missing/retry", "", http.StatusNotFound},
		{"bad state filter", http.MethodGet, Prefix + "/jobs?state=sleeping", "", http.StatusUnprocessableEntity},
		{"unknown feature", http.MethodPost, Prefix + "/jobs", body("make_coffee", 1, false), http.StatusUnprocessableEntity},
		{"planned feature", http.MethodPost, Prefix + "/jobs", body("issue_triage", 1, true), http.StatusUnprocessableEntity},
		{"missing number", http.MethodPost, Prefix + "/jobs", body("pr_review", 0, false), http.StatusUnprocessableEntity},
		{"unknown pull", http.MethodPost, Prefix + "/jobs", body("pr_review", 99, false), http.StatusNotFound},
		{"unknown repository", http.MethodPost, Prefix + "/jobs", `{"repository_id":"r_x","feature":"pr_review","number":1}`, http.StatusNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if code, raw := e.do(tt.method, tt.path, tt.body, ""); code != tt.want {
				t.Errorf("%s %s = %d, want %d: %s", tt.method, tt.path, code, tt.want, raw)
			}
		})
	}
}

func TestJobViewLimitsAndErrorKind(t *testing.T) {
	e, repo, reg := newJobsEnv(t)
	if err := reg.SetModes(t.Context(), e.db, repo.ID, map[string]features.Mode{features.PRReview: features.ModeSuggest}); err != nil {
		t.Fatal(err)
	}
	pr := e.fake.AddPull(repo.Repo, forge.PullRequest{Title: "Add things", Author: forge.User{Login: "alice"}})
	var j jobJSON
	e.call(http.MethodPost, Prefix+"/jobs", fmt.Sprintf(`{"repository_id":%q,"feature":"pr_review","number":%d}`, repo.ID, pr.Number),
		http.StatusCreated, &j)
	if code, raw := e.do(http.MethodGet, Prefix+"/jobs/"+j.ID, "", ""); code != http.StatusOK ||
		strings.Contains(string(raw), `"limits"`) || strings.Contains(string(raw), `"error_kind"`) ||
		strings.Contains(string(raw), `"phase"`) {
		t.Fatalf("a queued job shows limits, an error kind or a phase: %d %s", code, raw)
	}

	if _, err := e.db.ExecContext(t.Context(), `UPDATE jobs SET state = 'failed', error_kind = 'steps', phase = 'implement',
		limits = '{"max_steps":80,"token_ceiling":5800000,"request_ceiling":176,"context_tokens":64000,"max_completion_tokens":8192}',
		transcript = '{"steps":80,"tool_calls":90,"prompt_tokens":1,"completion_tokens":2,"duration_ms":3}' WHERE id = ?`, j.ID); err != nil {
		t.Fatal(err)
	}
	want := jobs.Limits{MaxSteps: 80, TokenCeiling: 5_800_000, RequestCeiling: 176, ContextTokens: 64000, MaxCompletionTokens: 8192}
	var list []jobJSON
	e.call(http.MethodGet, Prefix+"/jobs", "", http.StatusOK, &list)
	var detail jobDetailJSON
	e.call(http.MethodGet, Prefix+"/jobs/"+j.ID, "", http.StatusOK, &detail)
	for name, got := range map[string]jobJSON{"list": list[0], "detail": detail.jobJSON} {
		if got.ErrorKind != "steps" || got.Limits == nil || *got.Limits != want || got.LLMUsage.Steps != 80 || got.Phase != "implement" {
			t.Errorf("%s: error_kind %q, limits %+v, steps %d, phase %q", name, got.ErrorKind, got.Limits, got.LLMUsage.Steps, got.Phase)
		}
	}
}

func TestJobRoutesWithoutJobSystem(t *testing.T) {
	e := newEnv(t, config.AdminAuthNone, nil)
	if code, _ := e.do(http.MethodGet, Prefix+"/jobs", "", ""); code != http.StatusServiceUnavailable {
		t.Errorf("list without a job system = %d", code)
	}
}
