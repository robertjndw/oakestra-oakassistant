package llm_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/agent/agenttest"
	"github.com/robertjndw/oakestra-oakassistant/internal/llm"
)

func newClient(srv *agenttest.Server, mut func(*llm.Config)) *llm.Client {
	cfg := llm.Config{BaseURL: srv.BaseURL(), Model: "m", RetryDelay: time.Millisecond, Timeout: 5 * time.Second}
	if mut != nil {
		mut(&cfg)
	}
	return llm.New(cfg)
}

func userMsg() llm.ChatRequest {
	return llm.ChatRequest{Messages: []llm.Message{{Role: "user", Content: "hi"}}}
}

func TestChatToolCall(t *testing.T) {
	tests := []struct {
		name     string
		turn     agenttest.Turn
		wantArgs string
	}{
		{"string arguments", agenttest.ToolTurn("read_file", `{"path":"a"}`), `{"path":"a"}`},
		{"object arguments", agenttest.Turn{ToolCalls: []agenttest.Call{{Name: "read_file", Args: `{"path":"a"}`}}, ArgsAsObject: true}, `{"path":"a"}`},
		{"malformed arguments pass through", agenttest.ToolTurn("read_file", `{"path":`), `{"path":`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tc.turn.Reasoning = "thinking"
			srv := agenttest.New(t, tc.turn)
			res, err := newClient(srv, nil).Chat(t.Context(), llm.ChatRequest{
				Messages: []llm.Message{{Role: "user", Content: "hi"}},
				Tools:    []llm.ToolDef{{Name: "read_file", Parameters: []byte(`{"type":"object"}`)}},
			})
			if err != nil {
				t.Fatal(err)
			}
			if len(res.ToolCalls) != 1 || res.ToolCalls[0].Name != "read_file" || res.ToolCalls[0].Arguments != tc.wantArgs {
				t.Fatalf("tool calls = %+v", res.ToolCalls)
			}
			if res.Reasoning != "thinking" || res.Usage == nil || res.Usage.PromptTokens == 0 {
				t.Fatalf("reasoning/usage = %q %+v", res.Reasoning, res.Usage)
			}
			if got := srv.Requests()[0].ToolNames(); !slices.Equal(got, []string{"read_file"}) {
				t.Fatalf("tools sent = %v", got)
			}
		})
	}
}

func TestAuthorizationHeader(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "sk-from-env")
	tests := []struct {
		name, key, want string
	}{
		{"no key sends no header", "", ""},
		{"key sent as bearer", "sk-test-123", "Bearer sk-test-123"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := agenttest.New(t, agenttest.TextTurn("ok"))
			c := newClient(srv, func(c *llm.Config) { c.APIKey = tc.key; c.Headers = map[string]string{"X-Job": "j1"} })
			if _, err := c.Chat(t.Context(), userMsg()); err != nil {
				t.Fatal(err)
			}
			h := srv.Requests()[0].Header
			if got := h.Get("Authorization"); got != tc.want {
				t.Fatalf("Authorization = %q, want %q", got, tc.want)
			}
			if h.Get("X-Job") != "j1" {
				t.Fatalf("custom header missing: %v", h)
			}
		})
	}
}

func TestErrorClassification(t *testing.T) {
	tests := []struct {
		name    string
		turn    agenttest.Turn
		want    error
		retried bool
	}{
		{"401 is auth", agenttest.Turn{Status: 401, ErrCode: "invalid_api_key"}, llm.ErrAuth, false},
		{"403 is auth", agenttest.Turn{Status: 403}, llm.ErrAuth, false},
		{"429 insufficient_quota is quota", agenttest.Turn{Status: 429, ErrCode: "insufficient_quota"}, llm.ErrQuota, false},
		{"429 plain is transient", agenttest.Turn{Status: 429, ErrCode: "rate_limit_exceeded"}, llm.ErrTransient, true},
		{"429 job limit of the proxy", agenttest.Turn{Status: 429, ErrCode: llm.CodeJobLimit, ErrMessage: "the job reached its token ceiling"}, llm.ErrJobLimit, false},
		{"404 model", agenttest.Turn{Status: 404, ErrCode: "model_not_found", ErrMessage: "no such model"}, llm.ErrModelNotFound, false},
		{"404 vllm wording", agenttest.Turn{Status: 404, ErrMessage: "The model `x` does not exist."}, llm.ErrModelNotFound, false},
		{"400 context", agenttest.Turn{Status: 400, ErrMessage: "This model's maximum context length is 8192 tokens"}, llm.ErrContextLength, false},
		{"400 other", agenttest.Turn{Status: 400, ErrMessage: "bad field"}, llm.ErrBadRequest, false},
		{"500 transient", agenttest.Turn{Status: 500}, llm.ErrTransient, true},
		{"503 transient", agenttest.Turn{Status: 503}, llm.ErrTransient, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := agenttest.New(t)
			srv.Fallback = tc.turn
			_, err := newClient(srv, func(c *llm.Config) { c.MaxRetries = 2 }).Chat(t.Context(), userMsg())
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want kind %v", err, tc.want)
			}
			wantReqs := 1
			if tc.retried {
				wantReqs = 3
			}
			if got := len(srv.Requests()); got != wantReqs {
				t.Fatalf("requests = %d, want %d", got, wantReqs)
			}
		})
	}
}

func TestRetryRecovers(t *testing.T) {
	srv := agenttest.New(t, agenttest.Turn{Status: 503}, agenttest.Turn{Status: 429, RetryAfter: "0"}, agenttest.TextTurn("finally"))
	res, err := newClient(srv, nil).Chat(t.Context(), userMsg())
	if err != nil {
		t.Fatal(err)
	}
	if res.Content != "finally" || len(srv.Requests()) != 3 {
		t.Fatalf("content = %q after %d requests", res.Content, len(srv.Requests()))
	}
}

func TestRetriesDisabled(t *testing.T) {
	srv := agenttest.New(t)
	srv.Fallback = agenttest.Turn{Status: 500}
	_, err := newClient(srv, func(c *llm.Config) { c.MaxRetries = -1 }).Chat(t.Context(), userMsg())
	if !llm.IsTransient(err) || len(srv.Requests()) != 1 {
		t.Fatalf("err = %v, requests = %d", err, len(srv.Requests()))
	}
}

func TestRetryStopsWhenContextEnds(t *testing.T) {
	srv := agenttest.New(t)
	srv.Fallback = agenttest.Turn{Status: 503}
	c := newClient(srv, func(c *llm.Config) { c.RetryDelay = time.Hour; c.MaxRetries = 5 })
	ctx, stop := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer stop()
	_, err := c.Chat(ctx, userMsg())
	if err == nil || llm.IsTransient(err) {
		t.Fatalf("want a context error, got %v", err)
	}
}

func TestAttemptTimeoutIsTransient(t *testing.T) {
	srv := agenttest.New(t, agenttest.Turn{Block: true}, agenttest.TextTurn("ok"))
	c := newClient(srv, func(c *llm.Config) { c.Timeout = 50 * time.Millisecond })
	res, err := c.Chat(t.Context(), userMsg())
	if err != nil || res.Content != "ok" {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
}

func TestErrorMessageDoesNotLeakKey(t *testing.T) {
	srv := agenttest.New(t)
	srv.RequireKey = "sk-right-key"
	_, err := newClient(srv, func(c *llm.Config) { c.APIKey = "sk-wrong-key" }).Chat(t.Context(), userMsg())
	if !errors.Is(err, llm.ErrAuth) {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(err.Error(), "sk-wrong-key") {
		t.Fatalf("error leaks the key: %v", err)
	}
}

func TestNetworkErrorIsTransient(t *testing.T) {
	ts := httptest.NewServer(http.NotFoundHandler())
	url := ts.URL + "/v1"
	ts.Close()
	c := llm.New(llm.Config{BaseURL: url, MaxRetries: -1})
	if _, err := c.Chat(t.Context(), userMsg()); !llm.IsTransient(err) {
		t.Fatalf("err = %v", err)
	}
}

func TestListModels(t *testing.T) {
	srv := agenttest.New(t)
	srv.Models = []string{"b", "a"}
	got, err := newClient(srv, nil).ListModels(t.Context())
	if err != nil || !slices.Equal(got, []string{"a", "b"}) {
		t.Fatalf("got %v, err %v", got, err)
	}

	srv.RequireKey = "k"
	if _, err := newClient(srv, nil).ListModels(t.Context()); !errors.Is(err, llm.ErrAuth) {
		t.Fatalf("err = %v", err)
	}
}

func TestEmptyChoicesIsRetried(t *testing.T) {
	var calls atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			_, _ = w.Write([]byte(`{"choices":[]}`))
			return
		}
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":null},"finish_reason":"stop"}]}`))
	}))
	defer ts.Close()
	c := llm.New(llm.Config{BaseURL: ts.URL, RetryDelay: time.Millisecond})
	res, err := c.Chat(t.Context(), userMsg())
	if err != nil || res.Content != "" || calls.Load() != 2 {
		t.Fatalf("res = %+v, err = %v, calls = %d", res, err, calls.Load())
	}
}
