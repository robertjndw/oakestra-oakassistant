package jobs

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/agent/agenttest"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
	"github.com/robertjndw/oakestra-oakassistant/internal/llm"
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
			if len(evs) == 0 || !strings.Contains(evs[len(evs)-1].Message, "the step was stopped as a precaution") {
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
	base := Limits{MaxSteps: 5, ContextTokens: 32000, MaxCompletionTokens: 8192}
	tests := []struct {
		name     string
		requests int
		tokens   int64
		allowed  int
		names    string
	}{
		{"request ceiling", 2, 1 << 30, 2, "request ceiling of 2"},
		{"token ceiling", 100, 1, 1, "token ceiling of 1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t, nil)
			j, tok := h.launch(h.enqueue(h.addPull(forge.PullRequest{}), false).ID)
			l := base
			l.RequestCeiling, l.TokenCeiling = tt.requests, tt.tokens
			setLimits(t, h.db, j.ID, l)
			path := jobapi.PathPrefix + j.ID + jobapi.RouteLLM + "/chat/completions"
			for i := range tt.allowed {
				if status, body := h.call(http.MethodPost, path, tok, `{"messages":[]}`); status != http.StatusOK {
					t.Fatalf("request %d: %d %s", i, status, body)
				}
			}
			status, body := h.call(http.MethodPost, path, tok, `{"messages":[]}`)
			// Not the endpoint's quota: the runner must tell the two apart.
			if status != http.StatusTooManyRequests || !strings.Contains(body, llm.CodeJobLimit) ||
				!strings.Contains(body, tt.names) || strings.Contains(body, "insufficient_quota") {
				t.Errorf("over the ceiling: %d %s", status, body)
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

// upstream is an LLM endpoint that records raw chat request bodies and
// answers every chat with a fixed body; /models lists no window.
func upstream(t *testing.T, answer string) (url string, bodies func() []map[string]any) {
	t.Helper()
	var mu sync.Mutex
	var got []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet {
			_, _ = io.WriteString(w, `{"object":"list","data":[]}`)
			return
		}
		var m map[string]any
		_ = json.NewDecoder(r.Body).Decode(&m)
		mu.Lock()
		got = append(got, m)
		mu.Unlock()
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

// vllmUpstream is a vLLM-like endpoint with a context window of window
// tokens. With listWindow, /models reports it as max_model_len; otherwise
// /models lists only the id, as a gateway in front of vLLM does, and the
// window shows only in the rejection of a cap that is too large.
func vllmUpstream(t *testing.T, window int, listWindow bool) (url string, caps func() []float64) {
	t.Helper()
	var mu sync.Mutex
	var got []float64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet {
			model := map[string]any{"id": "forced-model", "object": "model"}
			if listWindow {
				model["max_model_len"] = window
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"object": "list", "data": []any{
				map[string]any{"id": "other-model", "max_model_len": 1}, model}})
			return
		}
		var m map[string]any
		_ = json.NewDecoder(r.Body).Decode(&m)
		n, _ := m["max_tokens"].(float64)
		mu.Lock()
		got = append(got, n)
		mu.Unlock()
		if int(n) > window {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = fmt.Fprintf(w, `{"error":{"message":"max_tokens=%d cannot be greater than max_model_len=%d. Please request fewer output tokens.","type":"BadRequestError","param":"max_tokens","code":400}}`, int(n), window)
			return
		}
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"ok"}}],"usage":{"prompt_tokens":10,"completion_tokens":5}}`)
	}))
	t.Cleanup(srv.Close)
	return srv.URL, func() []float64 {
		mu.Lock()
		defer mu.Unlock()
		return append([]float64(nil), got...)
	}
}

func TestLLMProxyCapsOutputToListedWindow(t *testing.T) {
	h := newHarness(t, nil)
	setSetting(t, h.db, store.SettingJobTokenBudget, 400000)
	base, caps := vllmUpstream(t, 350336, true)
	h.llm.base = base
	j, tok := h.launch(h.enqueue(h.addPull(forge.PullRequest{}), false).ID)
	path := jobapi.PathPrefix + j.ID + jobapi.RouteLLM + "/chat/completions"

	for _, body := range []string{`{"messages":[{"role":"user","content":"hi"}]}`,
		`{"messages":[],"max_tokens":10000000}`, `{"messages":[],"max_tokens":300}`} {
		if status, resp := h.call(http.MethodPost, path, tok, body); status != http.StatusOK {
			t.Fatalf("chat %s: %d %s", body, status, resp)
		}
	}
	got := caps()
	if len(got) != 3 {
		t.Fatalf("upstream saw %d chats, want 3 without retries: %v", len(got), got)
	}
	if got[0] != maxCompletionTokens {
		t.Errorf("max_tokens = %v, want the job's output cap %d for a request without one", got[0], maxCompletionTokens)
	}
	if n := got[1]; n >= 350336 || n < 350336-100 {
		t.Errorf("max_tokens = %v, want just under the window", n)
	}
	if got[2] != 300 {
		t.Errorf("max_tokens = %v, want the 300 asked for", got[2])
	}
}

func TestLLMProxyLearnsWindowFromRejection(t *testing.T) {
	h := newHarness(t, nil)
	setSetting(t, h.db, store.SettingJobTokenBudget, 400000)
	base, caps := vllmUpstream(t, 350336, false)
	h.llm.base = base
	j, tok := h.launch(h.enqueue(h.addPull(forge.PullRequest{}), false).ID)
	path := jobapi.PathPrefix + j.ID + jobapi.RouteLLM + "/chat/completions"

	if status, resp := h.call(http.MethodPost, path, tok, `{"messages":[{"role":"user","content":"hi"}],"max_tokens":10000000}`); status != http.StatusOK {
		t.Fatalf("chat: %d %s", status, resp)
	}
	got := caps()
	if len(got) != 2 || got[0] != 400000 || got[1] >= 350336 || got[1] < 350336-100 {
		t.Fatalf("upstream caps = %v, want 400000, then a retry within the window", got)
	}
	if n := h.job(j.ID).LLMRequests; n != 1 {
		t.Errorf("llm_requests = %d, want 1: the rejected attempt used no tokens", n)
	}

	// The window is remembered: the next chat fits at once.
	if status, resp := h.call(http.MethodPost, path, tok, `{"messages":[]}`); status != http.StatusOK {
		t.Fatalf("second chat: %d %s", status, resp)
	}
	if got := caps(); len(got) != 3 || got[2] >= 350336 {
		t.Errorf("upstream caps = %v, want one more chat within the window", got)
	}
}

func TestWindowFromError(t *testing.T) {
	for body, want := range map[string]int64{
		`max_tokens=400000 cannot be greater than max_model_len=350336.`:                         350336,
		`This model's maximum context length is 8192 tokens. However, you requested 9000 tokens`: 8192,
		`{"error":{"message":"rate limited"}}`:                                                   0,
	} {
		if got := windowFromError([]byte(body)); got != want {
			t.Errorf("windowFromError(%q) = %d, want %d", body, got, want)
		}
	}
}

func TestLLMProxyChargesAnswersWithoutUsage(t *testing.T) {
	h := newHarness(t, nil)
	setSetting(t, h.db, store.SettingJobTokenBudget, 1000)
	const answer = `{"choices":[{"message":{"role":"assistant","content":"ok"}}]}`
	base, _ := upstream(t, answer)
	h.llm.base = base
	j, tok := h.launch(h.enqueue(h.addPull(forge.PullRequest{}), false).ID)
	path := jobapi.PathPrefix + j.ID + jobapi.RouteLLM + "/chat/completions"
	if status, resp := h.call(http.MethodPost, path, tok, `{"messages":[],"max_tokens":300}`); status != http.StatusOK {
		t.Fatalf("chat: %d %s", status, resp)
	}
	got := h.job(j.ID)
	// The answer's own size, not the 300 asked for: a cap the model never
	// used would end the job after a few requests.
	if want := inputEstimate([]byte(answer)); got.LLMCompletionTokens != want || got.LLMPromptTokens <= 0 {
		t.Errorf("charged %d+%d tokens, want an input estimate plus %d", got.LLMPromptTokens, got.LLMCompletionTokens, want)
	}
	for i := range 100 {
		status, body := h.call(http.MethodPost, path, tok, `{"messages":[]}`)
		if status == http.StatusTooManyRequests {
			if !strings.Contains(body, "token ceiling") {
				t.Errorf("over the ceiling: %s", body)
			}
			return
		}
		if status != http.StatusOK {
			t.Fatalf("chat %d: %d %s", i, status, body)
		}
	}
	t.Error("an endpoint without usage reports kept the token ceiling open")
}

func TestLLMProxyDefaultOutputCap(t *testing.T) {
	tests := []struct {
		name   string
		window int
		want   float64
	}{
		{"large window", 350336, maxCompletionTokens},
		{"small window", 16000, 4000},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t, nil)
			base, caps := vllmUpstream(t, tt.window, true)
			h.llm.base = base
			j, tok := h.launch(h.enqueue(h.addPull(forge.PullRequest{}), false).ID)
			path := jobapi.PathPrefix + j.ID + jobapi.RouteLLM + "/chat/completions"
			if status, resp := h.call(http.MethodPost, path, tok, `{"messages":[{"role":"user","content":"hi"}]}`); status != http.StatusOK {
				t.Fatalf("chat: %d %s", status, resp)
			}
			if got := caps(); len(got) != 1 || got[0] != tt.want {
				t.Errorf("max_tokens = %v, want %v", got, tt.want)
			}
		})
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
