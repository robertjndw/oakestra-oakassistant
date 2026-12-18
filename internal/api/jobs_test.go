package api

import (
	"net/http"
	"strings"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/config"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobs"
)

// enqueue puts a job straight into the job system, as an owner would.
func (e *flowEnv) enqueue(key string, s forge.Subject) jobs.Job {
	e.t.Helper()
	j, _, err := e.m.Enqueue(e.t.Context(), jobs.Enqueue{Owner: "engine", Key: key, RepositoryID: e.repo.ID,
		Kit: "review", Subject: s, Title: "Add things"})
	if err != nil {
		e.t.Fatal(err)
	}
	return j
}

func TestJobRoutes(t *testing.T) {
	e := newFlowEnv(t)
	first := e.enqueue("k1", forge.PullSubject(1))
	e.enqueue("k2", forge.PullSubject(2))

	var list []jobJSON
	e.call(http.MethodGet, Prefix+"/jobs?repository_id="+e.repo.ID+"&state=queued", "", http.StatusOK, &list)
	if len(list) != 2 {
		t.Errorf("listed %d jobs", len(list))
	}
	e.call(http.MethodGet, Prefix+"/jobs?repository_id=r_other", "", http.StatusOK, &list)
	if len(list) != 0 {
		t.Errorf("other repository listed %d jobs", len(list))
	}

	var detail jobDetailJSON
	e.call(http.MethodGet, Prefix+"/jobs/"+first.ID, "", http.StatusOK, &detail)
	if detail.ID != first.ID || detail.Events == nil || detail.Subject == nil || detail.Subject.Kind != "pull" {
		t.Errorf("detail = %+v", detail)
	}

	var cancelled jobJSON
	e.call(http.MethodPost, Prefix+"/jobs/"+first.ID+"/cancel", "", http.StatusOK, &cancelled)
	if cancelled.State != jobs.StateCancelled || !strings.Contains(cancelled.Error, "Cancelled") {
		t.Errorf("cancelled = %+v", cancelled)
	}
	code, raw := e.do(http.MethodPost, Prefix+"/jobs/"+first.ID+"/cancel", "", "")
	if code != http.StatusConflict || errCode(t, raw) != "invalid_state" {
		t.Errorf("second cancel = %d %s", code, raw)
	}

	tests := []struct {
		name, method, path, body string
		want                     int
	}{
		{"unknown job", http.MethodGet, Prefix + "/jobs/j_missing", "", http.StatusNotFound},
		{"bad state filter", http.MethodGet, Prefix + "/jobs?state=sleeping", "", http.StatusUnprocessableEntity},
		// A step is retried through its run, so the job route and the
		// manual job start are gone.
		{"retry is gone", http.MethodPost, Prefix + "/jobs/" + first.ID + "/retry", "", http.StatusNotFound},
		{"manual job start is gone", http.MethodPost, Prefix + "/jobs", `{"repository_id":"r","feature":"review","number":1}`, http.StatusNotFound},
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
	e := newFlowEnv(t)
	j := e.enqueue("k1", forge.PullSubject(1))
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
	if code, _ := e.do(http.MethodGet, Prefix+"/workflows", "", ""); code != http.StatusServiceUnavailable {
		t.Errorf("workflows without an engine = %d", code)
	}
}

func TestJobWithoutItemHasNoSubject(t *testing.T) {
	e := newFlowEnv(t)
	j := e.enqueue("k1", forge.Subject{})
	if code, raw := e.do(http.MethodGet, Prefix+"/jobs/"+j.ID, "", ""); code != http.StatusOK ||
		!strings.Contains(string(raw), `"subject":null`) {
		t.Fatalf("a job without an item: %d %s", code, raw)
	}
}
