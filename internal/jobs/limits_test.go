package jobs

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/featurekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
)

func TestFactsFromModels(t *testing.T) {
	const list = `{"data":[
		{"id":"plain","capabilities":["chat"],"features":["tools"],"max_model_len":40000},
		{"id":"thinker","features":["reasoning","tools"],"max_model_len":350336},
		{"id":"auto","features":[],"max_model_len":40000},
		{"id":"bare"}]}`
	tests := []struct {
		model     string
		window    int64
		reasoning bool
	}{
		{"plain", 40000, false},
		{"thinker", 350336, true},
		{"auto", 40000, false},
		{"bare", 0, false},
		{"absent", 0, false},
	}
	for _, tt := range tests {
		if w, r := factsFromModels([]byte(list), tt.model); w != tt.window || r != tt.reasoning {
			t.Errorf("factsFromModels(%s) = %d, %t, want %d, %t", tt.model, w, r, tt.window, tt.reasoning)
		}
	}
}

func TestJobLimits(t *testing.T) {
	tests := []struct {
		name    string
		feature string
		s       limitSettings
		window  int64
		reason  bool
		want    Limits
	}{
		{"review, unknown window", featurekit.PRReviewID, limitSettings{}, 0, false,
			Limits{MaxSteps: 80, MaxCompletionTokens: 8192, ContextTokens: 32000, TokenCeiling: 80 * 40192, RequestCeiling: 176}},
		{"review, large window", featurekit.PRReviewID, limitSettings{}, 350336, false,
			Limits{MaxSteps: 80, MaxCompletionTokens: 8192, ContextTokens: 64000, TokenCeiling: 80 * 72192, RequestCeiling: 176}},
		{"review, mid window", featurekit.PRReviewID, limitSettings{}, 40000, false,
			Limits{MaxSteps: 80, MaxCompletionTokens: 8192, ContextTokens: 31808, TokenCeiling: 80 * 40000, RequestCeiling: 176}},
		{"triage, small window", featurekit.IssueTriageID, limitSettings{}, 16000, false,
			Limits{MaxSteps: 25, MaxCompletionTokens: 4000, ContextTokens: 12000, TokenCeiling: 25 * 16000, RequestCeiling: 66}},
		{"enrichment default", featurekit.BugEnrichmentID, limitSettings{maxSteps: map[string]int{featurekit.PRReviewID: 10}}, 0, false,
			Limits{MaxSteps: 60, MaxCompletionTokens: 8192, ContextTokens: 32000, TokenCeiling: 60 * 40192, RequestCeiling: 136}},
		{"steps setting", featurekit.PRReviewID, limitSettings{maxSteps: map[string]int{featurekit.PRReviewID: 120}}, 0, false,
			Limits{MaxSteps: 120, MaxCompletionTokens: 8192, ContextTokens: 32000, TokenCeiling: 120 * 40192, RequestCeiling: 256}},
		{"token ceiling setting", featurekit.PRReviewID, limitSettings{tokenBudget: 350000}, 350336, false,
			Limits{MaxSteps: 80, MaxCompletionTokens: 8192, ContextTokens: 64000, TokenCeiling: 350000, RequestCeiling: 176}},
		{"reasoning model, large window", featurekit.PRReviewID, limitSettings{}, 350336, true,
			Limits{MaxSteps: 80, MaxCompletionTokens: 32768, ContextTokens: 64000, TokenCeiling: 80 * 96768, RequestCeiling: 176}},
		{"reasoning model, small window", featurekit.IssueTriageID, limitSettings{}, 16000, true,
			Limits{MaxSteps: 25, MaxCompletionTokens: 4000, ContextTokens: 12000, TokenCeiling: 25 * 16000, RequestCeiling: 66}},
		{"unknown feature", "make_coffee", limitSettings{}, 0, false,
			Limits{MaxSteps: 40, MaxCompletionTokens: 8192, ContextTokens: 32000, TokenCeiling: 40 * 40192, RequestCeiling: 96}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := jobLimits(tt.feature, "", tt.s, tt.window, tt.reason); got != tt.want {
				t.Errorf("jobLimits = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestIncompleteReason(t *testing.T) {
	lim := Limits{MaxSteps: 80, TokenCeiling: 5_800_000, RequestCeiling: 176, ContextTokens: 64000, MaxCompletionTokens: 8192}
	transcript := json.RawMessage(`{"steps":41,"tool_calls":50,"prompt_tokens":1,"completion_tokens":1,"duration_ms":1}`)
	tests := []struct {
		name  string
		job   Job
		want  string
		retry bool
	}{
		{"steps", Job{Feature: featurekit.PRReviewID, ErrorKind: jobapi.ErrorSteps, Limits: lim},
			"The review was not finished after 80 steps. Raise the steps for pull request reviews under Settings, then retry.", false},
		{"steps of triage", Job{Feature: featurekit.IssueTriageID, ErrorKind: jobapi.ErrorSteps, Limits: Limits{MaxSteps: 25}},
			"The triage was not finished after 25 steps. Raise the steps for issue triage under Settings, then retry.", false},
		{"tokens", Job{Feature: featurekit.PRReviewID, ErrorKind: jobapi.ErrorBudget, Limits: lim, LLMRequests: 41, Transcript: transcript},
			"The job reached its safety ceiling of 5.8M tokens after 41 steps. This usually means the model went in circles; " +
				"if the task really needs more, raise the token ceiling under Settings, then retry.", false},
		{"requests", Job{Feature: featurekit.PRReviewID, ErrorKind: jobapi.ErrorBudget, Limits: lim, LLMRequests: 176, Transcript: transcript},
			"The job reached its safety ceiling of 176 LLM requests after 41 steps. " +
				"This usually means requests kept failing or the model went in circles.", false},
		{"quota", Job{ErrorKind: jobapi.ErrorQuota},
			"The LLM endpoint has no quota left. Add quota or pick another endpoint, then retry the job.", false},
		{"bad request", Job{ErrorKind: jobapi.ErrorRequest},
			"The LLM endpoint rejected a request as invalid. The job's events have the details.", false},
		{"transient", Job{ErrorKind: jobapi.ErrorTransient}, "The LLM endpoint kept failing (network trouble or overload).", true},
	}
	// The steps sentence names the work as the job's owner words it
	// (Wording); these are the words a review and a triage owner use.
	words := map[string][2]string{
		featurekit.PRReviewID:    {"review", "pull request reviews"},
		featurekit.IssueTriageID: {"triage", "issue triage"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := words[tt.job.Feature]
			got, retry := incompleteReason(tt.job, w[0], w[1])
			if got != tt.want || retry != tt.retry {
				t.Errorf("incompleteReason = %q, %v; want %q, %v", got, retry, tt.want, tt.retry)
			}
		})
	}
}

func TestHumanTokens(t *testing.T) {
	for n, want := range map[int64]string{950: "950", 1000: "1K", 706_800: "706.8K", 999_960: "1M", 5_800_000: "5.8M"} {
		if got := humanTokens(n); got != want {
			t.Errorf("humanTokens(%d) = %q, want %q", n, got, want)
		}
	}
}

// specLimits fetches the job's spec with its start token and returns the
// limits it carries.
func specLimits(t *testing.T, h *harness, id string) jobapi.Limits {
	t.Helper()
	j, tok := h.start(id)
	spec, err := h.client(j.ID, tok).Spec(t.Context())
	if err != nil {
		t.Fatalf("spec: %v", err)
	}
	return spec.Limits
}

func TestLimitsFixedAtLaunch(t *testing.T) {
	h := newHarness(t, nil)
	pr := h.addPull(forge.PullRequest{})
	j := h.enqueue(pr, false)
	got := specLimits(t, h, j.ID)
	stored := h.job(j.ID).Limits
	if got.MaxSteps != 80 || got.ContextTokens != stored.ContextTokens || got.MaxCompletionTokens != stored.MaxCompletionTokens ||
		got.MaxTotalTokens != stored.TokenCeiling || stored.RequestCeiling != 176 {
		t.Fatalf("spec limits %+v, stored %+v", got, stored)
	}

	// A settings change does not reach the job that runs.
	setSetting(t, h.db, store.SettingJobMaxSteps, map[string]int{featurekit.PRReviewID: 7})
	setSetting(t, h.db, store.SettingJobTokenBudget, 5000)
	tok := h.session(h.job(j.ID))
	path := jobapi.PathPrefix + j.ID + jobapi.RouteLLM + "/chat/completions"
	if status, body := h.call(http.MethodPost, path, tok, `{"messages":[]}`); status != http.StatusOK {
		t.Fatalf("chat: %d %s", status, body)
	}
	if h.job(j.ID).Limits != stored {
		t.Errorf("limits moved under a running job: %+v", h.job(j.ID).Limits)
	}

	// An automatic retry keeps them; earlier attempts' tokens count.
	env := jobapi.ResultEnvelope{Status: jobapi.StatusIncomplete, ErrorKind: jobapi.ErrorTransient, Stop: "llm_error"}
	if err := h.client(j.ID, tok).PostResult(t.Context(), env); err != nil {
		t.Fatal(err)
	}
	h.tick()
	h.wantState(j.ID, StateQueued)
	h.clock.Advance(2 * h.m.o.RetryBackoff)
	used := h.job(j.ID)
	got = specLimits(t, h, j.ID)
	if h.job(j.ID).Limits != stored || got.MaxSteps != 80 ||
		got.MaxTotalTokens != stored.TokenCeiling-used.LLMPromptTokens-used.LLMCompletionTokens {
		t.Errorf("after an automatic retry: spec %+v, stored %+v", got, h.job(j.ID).Limits)
	}

	// A manual retry takes the new settings.
	if _, err := h.m.Cancel(t.Context(), j.ID, "test"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.m.Retry(t.Context(), j.ID); err != nil {
		t.Fatal(err)
	}
	if h.job(j.ID).Limits.Set() {
		t.Error("a manual retry kept the old limits")
	}
	got = specLimits(t, h, j.ID)
	if l := h.job(j.ID).Limits; l.MaxSteps != 7 || l.TokenCeiling != 5000 || l.RequestCeiling != 30 || got.MaxSteps != 7 || got.MaxTotalTokens != 5000 {
		t.Errorf("after a manual retry: spec %+v, stored %+v", got, l)
	}
}

func TestLimitsOfJobLaunchedWithout(t *testing.T) {
	h := newHarness(t, nil)
	j, tok := h.launch(h.enqueue(h.addPull(forge.PullRequest{}), false).ID)
	// As a job launched before limits were stored.
	if _, err := h.db.ExecContext(t.Context(), `UPDATE jobs SET limits = '' WHERE id = ?`, j.ID); err != nil {
		t.Fatal(err)
	}
	path := jobapi.PathPrefix + j.ID + jobapi.RouteLLM + "/chat/completions"
	if status, body := h.call(http.MethodPost, path, tok, `{"messages":[]}`); status != http.StatusOK {
		t.Fatalf("chat: %d %s", status, body)
	}
	if l := h.job(j.ID).Limits; l.MaxSteps != 80 || l.RequestCeiling != 176 {
		t.Errorf("derived limits = %+v", l)
	}
}

func TestStepsFailureSaysWhatToChange(t *testing.T) {
	h := newHarness(t, nil)
	j, tok := h.launch(h.enqueue(h.addPull(forge.PullRequest{}), false).ID)
	env := jobapi.ResultEnvelope{Status: jobapi.StatusIncomplete, ErrorKind: jobapi.ErrorSteps, Stop: "max_steps",
		Detail: "no result after 80 steps", Transcript: jobapi.Transcript{Steps: 80}}
	if err := h.client(j.ID, tok).PostResult(t.Context(), env); err != nil {
		t.Fatal(err)
	}
	h.tick()
	j = h.wantState(j.ID, StateFailed)
	if !strings.Contains(j.Error, "not finished after 80 steps") || !strings.Contains(j.Error, "pull request reviews") {
		t.Errorf("error = %q", j.Error)
	}
}
