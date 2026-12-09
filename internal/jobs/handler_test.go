package jobs

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/agent/agenttest"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
)

func TestJobTokenAuth(t *testing.T) {
	h := newHarness(t, nil)
	setSetting(t, h.db, store.SettingMaxConcurrentJobs, 5)
	setSetting(t, h.db, store.SettingMaxConcurrentJobsPerRepo, 5)
	a, startA := h.start(h.enqueue(h.addPull(forge.PullRequest{}), false).ID)
	b, startB := h.start(h.enqueue(h.addPull(forge.PullRequest{}), false).ID)
	c, sessC := h.launch(h.enqueue(h.addPull(forge.PullRequest{}), false).ID)
	done, tokDone := h.launch(h.enqueue(h.addPull(forge.PullRequest{}), false).ID)
	if err := h.client(done.ID, tokDone).PostResult(t.Context(), completed(validResult)); err != nil {
		t.Fatal(err)
	}
	h.tick()
	h.tick()
	h.wantState(done.ID, StateDone)

	spec := func(id string) string { return jobapi.PathPrefix + id + jobapi.RouteSpec }
	events := func(id string) string { return jobapi.PathPrefix + id + jobapi.RouteEvents }
	tests := []struct {
		name   string
		method string
		path   string
		token  string
		want   int
	}{
		{"start token gets the spec", http.MethodGet, spec(a.ID), startA, http.StatusOK},
		{"no token", http.MethodGet, spec(b.ID), "", http.StatusUnauthorized},
		{"wrong token", http.MethodGet, spec(b.ID), "oasjob_wrong", http.StatusUnauthorized},
		{"another job's token", http.MethodGet, spec(b.ID), startA, http.StatusUnauthorized},
		{"token of an ended job", http.MethodGet, spec(done.ID), tokDone, http.StatusUnauthorized},
		{"unknown job", http.MethodGet, spec("j_nope"), startA, http.StatusUnauthorized},
		{"start token is only for the spec", http.MethodPost, events(b.ID), startB, http.StatusUnauthorized},
		{"start token reaches no LLM", http.MethodGet, jobapi.PathPrefix + b.ID + jobapi.RouteLLM + "/models", startB, http.StatusUnauthorized},
		{"session token posts events", http.MethodPost, events(c.ID), sessC, http.StatusNoContent},
		{"session token gets no second spec", http.MethodGet, spec(c.ID), sessC, http.StatusUnauthorized},
		{"llm proxy needs the job's own session", http.MethodGet, jobapi.PathPrefix + a.ID + jobapi.RouteLLM + "/models", sessC, http.StatusUnauthorized},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := ""
			if tt.method == http.MethodPost {
				body = `{"message":"hi"}`
			}
			status, resp := h.call(tt.method, tt.path, tt.token, body)
			if status != tt.want {
				t.Fatalf("status = %d, want %d: %s", status, tt.want, resp)
			}
			if status == http.StatusUnauthorized && !strings.Contains(resp, "invalid or expired job token") {
				t.Errorf("body = %s", resp)
			}
		})
	}
}

// TestStartTokenIsSingleUse covers a reader of the service definition who
// races the runner: whoever comes second with the start token stops the
// job, so a forged result is never published and the runner fails loudly.
func TestStartTokenIsSingleUse(t *testing.T) {
	for _, attackerFirst := range []bool{true, false} {
		t.Run(map[bool]string{true: "attacker first", false: "runner first"}[attackerFirst], func(t *testing.T) {
			h := newHarness(t, nil)
			j, start := h.start(h.enqueue(h.addPull(forge.PullRequest{}), false).ID)
			first, second := h.client(j.ID, start), h.client(j.ID, start)
			s, err := first.Spec(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if s.Repo.CloneToken == "" || first.Token() == start {
				t.Fatalf("first spec: clone token %v, session %v", s.Repo.CloneToken != "", first.Token() != start)
			}
			if attackerFirst {
				forged := completed(validResult)
				forged.Transcript.RunTool = true
				if err := first.PostResult(t.Context(), forged); err != nil {
					t.Fatal(err)
				}
			}
			_, err = second.Spec(t.Context())
			se, ok := errors.AsType[*jobapi.StatusError](err)
			if !ok || se.Status != http.StatusConflict {
				t.Fatalf("second spec: %v", err)
			}
			got := h.wantState(j.ID, StateFailed)
			if !strings.Contains(got.Error, "start token was used twice") {
				t.Errorf("error = %q", got.Error)
			}
			evs, _ := h.m.Events(t.Context(), j.ID)
			if len(evs) == 0 || !strings.Contains(evs[len(evs)-1].Message, "the job was stopped as a precaution") {
				t.Errorf("events = %+v", evs)
			}
			if err := first.PostEvent(t.Context(), "still here"); err == nil {
				t.Error("the session survived the stop")
			}
			h.tick()
			h.tick()
			h.wantState(j.ID, StateFailed)
			if len(h.forge.Reviews(repoA, j.Number)) != 0 {
				t.Error("a review was published")
			}
			if h.serviceExists(j.ServiceID) {
				t.Error("the service of the stopped job still exists")
			}
		})
	}
}

func TestResultAcceptedOnceAndSchemaChecked(t *testing.T) {
	t.Run("second result is refused", func(t *testing.T) {
		h := newHarness(t, nil)
		j, tok := h.launch(h.enqueue(h.addPull(forge.PullRequest{}), false).ID)
		body, _ := json.Marshal(completed(validResult))
		path := jobapi.PathPrefix + j.ID + jobapi.RouteResult
		if status, resp := h.call(http.MethodPost, path, tok, string(body)); status != http.StatusNoContent {
			t.Fatalf("first result: %d %s", status, resp)
		}
		if status, _ := h.call(http.MethodPost, path, tok, string(body)); status != http.StatusUnauthorized {
			t.Errorf("second result with the same token: %d, want 401", status)
		}
		if got := h.job(j.ID); got.Outcome != jobapi.StatusCompleted || len(got.Result) == 0 {
			t.Errorf("stored outcome %q", got.Outcome)
		}
	})
	t.Run("invalid result fails the job", func(t *testing.T) {
		h := newHarness(t, nil)
		j, tok := h.launch(h.enqueue(h.addPull(forge.PullRequest{}), false).ID)
		body, _ := json.Marshal(completed(`{"verdict":"approve","summary":"ok","findings":[]}`))
		status, resp := h.call(http.MethodPost, jobapi.PathPrefix+j.ID+jobapi.RouteResult, tok, string(body))
		if status != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d: %s", status, resp)
		}
		got := h.wantState(j.ID, StateFailed)
		if got.ErrorKind != jobapi.ErrorInvalidResult || !strings.Contains(got.Error, "schema") {
			t.Errorf("error %q kind %q", got.Error, got.ErrorKind)
		}
	})
	t.Run("bad status and oversized body", func(t *testing.T) {
		h := newHarness(t, nil)
		j, tok := h.launch(h.enqueue(h.addPull(forge.PullRequest{}), false).ID)
		path := jobapi.PathPrefix + j.ID + jobapi.RouteResult
		if status, _ := h.call(http.MethodPost, path, tok, `{"status":"maybe"}`); status != http.StatusUnprocessableEntity {
			t.Errorf("unknown status: %d", status)
		}
		huge := `{"status":"completed","result":"` + strings.Repeat("x", jobapi.MaxResultBytes) + `"}`
		if status, _ := h.call(http.MethodPost, path, tok, huge); status != http.StatusBadRequest {
			t.Errorf("oversized result: %d", status)
		}
		h.wantState(j.ID, StateRunning)
	})
}

func TestEventsAreCapped(t *testing.T) {
	h := newHarness(t, nil)
	j, tok := h.launch(h.enqueue(h.addPull(forge.PullRequest{}), false).ID)
	path := jobapi.PathPrefix + j.ID + jobapi.RouteEvents
	long := strings.Repeat("y", 3*jobapi.MaxEventBytes)
	if status, _ := h.call(http.MethodPost, path, tok, `{"message":"`+long+`"}`); status != http.StatusNoContent {
		t.Fatalf("long event: %d", status)
	}
	evs, _ := h.m.Events(t.Context(), j.ID)
	if len(evs) != 1 || len(evs[0].Message) > jobapi.MaxEventBytes+len("runner: ") {
		t.Fatalf("stored event of %d bytes", len(evs[0].Message))
	}
	if status, _ := h.call(http.MethodPost, path, tok, `{"message":"`+strings.Repeat("z", 5*jobapi.MaxEventBytes)+`"}`); status != http.StatusBadRequest {
		t.Errorf("event over the body cap: %d", status)
	}
	for range jobapi.MaxEvents {
		_, _ = h.call(http.MethodPost, path, tok, `{"message":"tick"}`)
	}
	if status, _ := h.call(http.MethodPost, path, tok, `{"message":"one more"}`); status != http.StatusTooManyRequests {
		t.Errorf("event over the count cap: %d", status)
	}
}

func TestLLMProxy(t *testing.T) {
	h := newHarness(t, []agenttest.Turn{agenttest.TextTurn("hello")})
	j, tok := h.launch(h.enqueue(h.addPull(forge.PullRequest{}), false).ID)
	path := jobapi.PathPrefix + j.ID + jobapi.RouteLLM + "/chat/completions"
	req := `{"model":"gpt-something-expensive","messages":[{"role":"user","content":"hi"}]}`

	status, body := h.call(http.MethodPost, path, tok, req)
	if status != http.StatusOK || !strings.Contains(body, "hello") {
		t.Fatalf("chat: %d %s", status, body)
	}
	reqs := h.llmSrv.Requests()
	if len(reqs) != 1 {
		t.Fatalf("upstream requests = %d", len(reqs))
	}
	if reqs[0].Model != "forced-model" {
		t.Errorf("upstream model = %q, want the forced model", reqs[0].Model)
	}
	if got := reqs[0].Header.Get("Authorization"); got != "Bearer "+secretKey {
		t.Errorf("upstream auth = %q, want the endpoint key", got)
	}
	if strings.Contains(body, secretKey) {
		t.Error("the key reached the runner")
	}
	j = h.job(j.ID)
	if j.LLMRequests != 1 || j.LLMPromptTokens == 0 || j.LLMCompletionTokens != 10 {
		t.Errorf("usage = %d requests, %d+%d tokens", j.LLMRequests, j.LLMPromptTokens, j.LLMCompletionTokens)
	}

	if status, body := h.call(http.MethodPost, path, tok, `{"stream":true,"messages":[]}`); status != http.StatusBadRequest {
		t.Errorf("streaming: %d %s", status, body)
	}
	status, body = h.call(http.MethodGet, jobapi.PathPrefix+j.ID+jobapi.RouteLLM+"/models", tok, "")
	if status != http.StatusOK || !strings.Contains(body, "forced-model") || strings.Contains(body, "fake-model") {
		t.Errorf("models: %d %s", status, body)
	}
}

func TestLLMProxyScrubsEchoedKey(t *testing.T) {
	h := newHarness(t, nil)
	j, tok := h.launch(h.enqueue(h.addPull(forge.PullRequest{}), false).ID)
	// The fake endpoint rejects any other key and quotes the one it got,
	// as some gateways do; make it quote the real key.
	h.llmSrv.RequireKey = "something-else"
	status, body := h.call(http.MethodPost, jobapi.PathPrefix+j.ID+jobapi.RouteLLM+"/chat/completions", tok,
		`{"messages":[{"role":"user","content":"hi"}]}`)
	if status != http.StatusUnauthorized {
		t.Fatalf("status = %d: %s", status, body)
	}
	if strings.Contains(body, secretKey) || !strings.Contains(body, "***") {
		t.Errorf("echoed key not scrubbed: %s", body)
	}
	if strings.Contains(h.logText(), secretKey) {
		t.Error("the key reached the log")
	}
}

func TestLLMProxyBudget(t *testing.T) {
	tests := []struct {
		name    string
		setting string
		value   int
		allowed int
	}{
		{"request budget", store.SettingJobRequestBudget, 2, 2},
		{"token budget", store.SettingJobTokenBudget, 1, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t, nil)
			setSetting(t, h.db, tt.setting, tt.value)
			j, tok := h.launch(h.enqueue(h.addPull(forge.PullRequest{}), false).ID)
			path := jobapi.PathPrefix + j.ID + jobapi.RouteLLM + "/chat/completions"
			for i := range tt.allowed {
				if status, body := h.call(http.MethodPost, path, tok, `{"messages":[]}`); status != http.StatusOK {
					t.Fatalf("request %d: %d %s", i, status, body)
				}
			}
			status, body := h.call(http.MethodPost, path, tok, `{"messages":[]}`)
			if status != http.StatusTooManyRequests || !strings.Contains(body, "insufficient_quota") {
				t.Errorf("over budget: %d %s", status, body)
			}
			if n := len(h.llmSrv.Requests()); n != tt.allowed {
				t.Errorf("upstream requests = %d, want %d", n, tt.allowed)
			}
		})
	}
}

func TestSpecSkipCancelsClosedPull(t *testing.T) {
	h := newHarness(t, nil)
	pr := h.addPull(forge.PullRequest{})
	j, tok := h.start(h.enqueue(pr, false).ID)
	h.forge.UpdatePull(repoA, pr.Number, func(p *forge.PullRequest) { p.State = forge.StateClosed })
	if _, err := h.client(j.ID, tok).Spec(t.Context()); err == nil {
		t.Fatal("spec of a closed pull request succeeded")
	}
	h.tick()
	j = h.wantState(j.ID, StateCancelled)
	if !strings.Contains(j.Error, "closed") || h.serviceExists(j.ServiceID) {
		t.Errorf("error %q, service exists %v", j.Error, h.serviceExists(j.ServiceID))
	}
}

// upstream is an LLM endpoint that records raw request bodies and answers
// every chat with a fixed body.
func upstream(t *testing.T, answer string) (url string, bodies func() []map[string]any) {
	t.Helper()
	var mu sync.Mutex
	var got []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m map[string]any
		_ = json.NewDecoder(r.Body).Decode(&m)
		mu.Lock()
		got = append(got, m)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, answer)
	}))
	t.Cleanup(srv.Close)
	return srv.URL, func() []map[string]any {
		mu.Lock()
		defer mu.Unlock()
		return append([]map[string]any(nil), got...)
	}
}

func TestLLMProxyRebuildsRequest(t *testing.T) {
	h := newHarness(t, nil)
	setSetting(t, h.db, store.SettingJobTokenBudget, 5000)
	base, bodies := upstream(t, `{"choices":[{"message":{"role":"assistant","content":"ok"}}],
		"usage":{"prompt_tokens":100,"completion_tokens":50}}`)
	h.llm.base = base
	j, tok := h.launch(h.enqueue(h.addPull(forge.PullRequest{}), false).ID)
	path := jobapi.PathPrefix + j.ID + jobapi.RouteLLM + "/chat/completions"

	status, resp := h.call(http.MethodPost, path, tok, `{"model":"expensive","stream":1,"n":64,"max_tokens":10000000,
		"models":["expensive/model"],"logprobs":true,"temperature":0.2,"seed":7,
		"messages":[{"role":"user","content":"hi"}]}`)
	if status != http.StatusOK {
		t.Fatalf("chat: %d %s", status, resp)
	}
	got := bodies()[0]
	for _, k := range []string{"stream", "n", "models", "logprobs"} {
		if _, ok := got[k]; ok {
			t.Errorf("%s reached the endpoint: %v", k, got)
		}
	}
	if got["model"] != "forced-model" || got["temperature"] != 0.2 || got["seed"] != float64(7) || got["messages"] == nil {
		t.Errorf("upstream request = %v", got)
	}
	if got["max_tokens"] != float64(5000) {
		t.Errorf("max_tokens = %v, want the remaining budget 5000", got["max_tokens"])
	}

	// 150 tokens are used now; a request without a cap gets the rest.
	if status, resp := h.call(http.MethodPost, path, tok, `{"messages":[]}`); status != http.StatusOK {
		t.Fatalf("second chat: %d %s", status, resp)
	}
	if got := bodies()[1]["max_tokens"]; got != float64(4850) {
		t.Errorf("max_tokens = %v, want 4850", got)
	}
}

func TestLLMProxyChargesAnswersWithoutUsage(t *testing.T) {
	h := newHarness(t, nil)
	setSetting(t, h.db, store.SettingJobTokenBudget, 1000)
	base, _ := upstream(t, `{"choices":[{"message":{"role":"assistant","content":"ok"}}]}`)
	h.llm.base = base
	j, tok := h.launch(h.enqueue(h.addPull(forge.PullRequest{}), false).ID)
	path := jobapi.PathPrefix + j.ID + jobapi.RouteLLM + "/chat/completions"
	if status, resp := h.call(http.MethodPost, path, tok, `{"messages":[],"max_tokens":300}`); status != http.StatusOK {
		t.Fatalf("chat: %d %s", status, resp)
	}
	got := h.job(j.ID)
	if got.LLMCompletionTokens != 300 || got.LLMPromptTokens <= 0 {
		t.Errorf("charged %d+%d tokens, want the 300 asked for plus an input estimate", got.LLMPromptTokens, got.LLMCompletionTokens)
	}
	for range 5 {
		_, _ = h.call(http.MethodPost, path, tok, `{"messages":[]}`)
	}
	if status, body := h.call(http.MethodPost, path, tok, `{"messages":[]}`); status != http.StatusTooManyRequests {
		t.Errorf("an endpoint without usage reports kept the budget open: %d %s", status, body)
	}
}

func TestLLMProxyRefusesNonObjects(t *testing.T) {
	h := newHarness(t, nil)
	j, tok := h.launch(h.enqueue(h.addPull(forge.PullRequest{}), false).ID)
	path := jobapi.PathPrefix + j.ID + jobapi.RouteLLM + "/chat/completions"
	for _, body := range []string{`null`, `[]`, `"x"`, `{`} {
		if status, resp := h.call(http.MethodPost, path, tok, body); status != http.StatusBadRequest {
			t.Errorf("%s: %d %s", body, status, resp)
		}
	}
	if n := len(h.llmSrv.Requests()); n != 0 {
		t.Errorf("upstream requests = %d", n)
	}
}
