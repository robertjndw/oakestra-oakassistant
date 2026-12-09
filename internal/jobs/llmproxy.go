package jobs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/httpx"
	"github.com/robertjndw/oakestra-oakassistant/internal/llm"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
)

// Proxy limits. A chat request carries the whole history, which the agent
// keeps near the context window, so the cap is generous.
const (
	maxProxyRequest  = 8 << 20
	maxProxyResponse = 32 << 20
)

// openAIError writes an error in the OpenAI shape, so the runner's llm
// client classifies it like an answer of the endpoint itself.
func openAIError(w http.ResponseWriter, status int, code, msg string) {
	httpx.WriteJSON(w, status, map[string]any{"error": map[string]any{"message": msg, "type": code, "code": code}})
}

// proxyFields are the request fields the proxy passes upstream. Anything
// else (n, stream, logprobs, provider routing such as models or
// transforms, ...) could multiply the cost of one request or reach models
// other than the resolved one, so it is dropped.
var proxyFields = []string{"messages", "tools", "tool_choice", "temperature", "top_p", "response_format",
	"max_tokens", "max_completion_tokens", "stop", "seed"}

// inputEstimate is a deliberately high token count for a request body:
// JSON-encoded chat text rarely packs more than three bytes per token.
func inputEstimate(body []byte) int64 { return int64(len(body))/3 + 1 }

// proxyChat forwards one chat completion to the job's endpoint with the
// real API key, the resolved model and the job's budget enforced. The
// upstream request is rebuilt from proxyFields, its output tokens are
// clamped to what is left of the budget, and an answer without usage is
// charged a conservative estimate. The key exists only in the outgoing
// request; it is scrubbed from whatever comes back.
func (m *Manager) proxyChat(w http.ResponseWriter, r *http.Request, j Job) {
	ctx := r.Context()
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxProxyRequest))
	if err != nil {
		openAIError(w, http.StatusRequestEntityTooLarge, "request_too_large", "the request is larger than the proxy accepts")
		return
	}
	var in map[string]json.RawMessage
	if err := json.Unmarshal(body, &in); err != nil || in == nil {
		openAIError(w, http.StatusBadRequest, "invalid_request_error", "the request is not a JSON object")
		return
	}
	if s, ok := in["stream"]; ok && strings.TrimSpace(string(s)) == "true" {
		openAIError(w, http.StatusBadRequest, "invalid_request_error", "streaming is not supported by the job proxy")
		return
	}
	target, ok := m.resolveFor(ctx, w, j)
	if !ok {
		return
	}
	req := map[string]json.RawMessage{}
	for _, k := range proxyFields {
		if v, ok := in[k]; ok {
			req[k] = v
		}
	}
	req["model"], _ = json.Marshal(target.Model)
	rt := m.runtime(ctx)
	limit := max(1, rt.tokenBudget-j.LLMPromptTokens-j.LLMCompletionTokens)
	clamped := false
	for _, k := range []string{"max_tokens", "max_completion_tokens"} {
		raw, ok := req[k]
		if !ok {
			continue
		}
		var n int64
		if json.Unmarshal(raw, &n) != nil || n <= 0 || n > limit {
			n = limit
		}
		req[k], _ = json.Marshal(n)
		limit, clamped = n, true
	}
	if !clamped {
		req["max_tokens"], _ = json.Marshal(limit)
	}
	out, err := json.Marshal(req)
	if err != nil {
		openAIError(w, http.StatusBadRequest, "invalid_request_error", "the request could not be re-encoded")
		return
	}
	if !m.takeRequest(ctx, w, j) {
		return
	}
	status, resp, ok := m.forward(ctx, w, target, http.MethodPost, "/chat/completions", out)
	if !ok {
		return
	}
	if status >= 200 && status < 300 {
		var usage struct {
			Usage *struct {
				PromptTokens     int64 `json:"prompt_tokens"`
				CompletionTokens int64 `json:"completion_tokens"`
			} `json:"usage"`
		}
		// An endpoint that does not report usage must not make the job's
		// token budget unlimited.
		prompt, completion := inputEstimate(out), limit
		if json.Unmarshal(resp, &usage) == nil && usage.Usage != nil {
			prompt, completion = max(0, usage.Usage.PromptTokens), max(0, usage.Usage.CompletionTokens)
		}
		_, err := m.o.DB.ExecContext(ctx, `UPDATE jobs SET llm_prompt_tokens = llm_prompt_tokens + ?,
			llm_completion_tokens = llm_completion_tokens + ?, updated_at = ? WHERE id = ?`,
			prompt, completion, store.Millis(m.now()), j.ID)
		if err != nil {
			m.log.Warn("jobs: cannot record LLM usage", "job", j.ID, "err", err)
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(resp)
}

// proxyModels answers with the one model the job may use, after checking
// that the endpoint answers with the key.
func (m *Manager) proxyModels(w http.ResponseWriter, r *http.Request, j Job) {
	target, ok := m.resolveFor(r.Context(), w, j)
	if !ok {
		return
	}
	status, resp, ok := m.forward(r.Context(), w, target, http.MethodGet, "/models", nil)
	if !ok {
		return
	}
	if status < 200 || status >= 300 {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write(resp)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"object": "list",
		"data": []map[string]any{{"id": target.Model, "object": "model"}}})
}

func (m *Manager) resolveFor(ctx context.Context, w http.ResponseWriter, j Job) (llm.Config, bool) {
	res, err := m.o.LLM.Resolve(ctx, j.LLMEndpointID, j.Model, j.Feature)
	if err != nil {
		if errors.Is(err, llm.ErrNoEndpoint) {
			openAIError(w, http.StatusNotFound, "model_not_found", "the job's LLM endpoint is not configured any more")
			return llm.Config{}, false
		}
		m.log.Warn("jobs: cannot resolve LLM endpoint for proxy", "job", j.ID, "err", err)
		openAIError(w, http.StatusServiceUnavailable, "server_error", "the LLM endpoint configuration could not be read")
		return llm.Config{}, false
	}
	cfg := res.Config
	cfg.Model = res.Model
	return cfg, true
}

// takeRequest counts one request against the job's budget in a single
// guarded update, so concurrent requests cannot overshoot it. Over budget
// answers as an exhausted quota, which the runner does not retry.
func (m *Manager) takeRequest(ctx context.Context, w http.ResponseWriter, j Job) bool {
	rt := m.runtime(ctx)
	res, err := m.o.DB.ExecContext(ctx, `UPDATE jobs SET llm_requests = llm_requests + 1, updated_at = ?
		WHERE id = ? AND llm_requests < ? AND llm_prompt_tokens + llm_completion_tokens < ?`,
		store.Millis(m.now()), j.ID, rt.requestBudget, rt.tokenBudget)
	if err != nil {
		openAIError(w, http.StatusServiceUnavailable, "server_error", "the job's LLM budget could not be checked")
		return false
	}
	if n, _ := res.RowsAffected(); n == 0 {
		openAIError(w, http.StatusTooManyRequests, "insufficient_quota", "the job used up its LLM budget")
		return false
	}
	return true
}

// forward sends one request upstream and returns the scrubbed answer. ok
// is false when it already wrote an error.
func (m *Manager) forward(ctx context.Context, w http.ResponseWriter, cfg llm.Config, method, path string, body []byte) (status int, answer []byte, ok bool) {
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(cfg.BaseURL, "/")+path, rd)
	if err != nil {
		openAIError(w, http.StatusBadGateway, "server_error", "the LLM endpoint URL is invalid")
		return 0, nil, false
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range cfg.Headers {
		req.Header.Set(k, v)
	}
	if cfg.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+cfg.APIKey)
	}
	resp, err := m.o.LLMClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return 0, nil, false
		}
		// The transport error names the URL, which is not secret, but it
		// is not the runner's business either.
		m.log.Warn("jobs: LLM endpoint unreachable", "err", err)
		openAIError(w, http.StatusBadGateway, "server_error", "the LLM endpoint could not be reached")
		return 0, nil, false
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxProxyResponse))
	if err != nil {
		openAIError(w, http.StatusBadGateway, "server_error", "the LLM endpoint's answer could not be read")
		return 0, nil, false
	}
	return resp.StatusCode, scrub(raw, cfg.APIKey), true
}

// scrub removes the key from an upstream answer; some gateways echo the
// key they rejected.
func scrub(raw []byte, key string) []byte {
	if len(key) < 4 {
		return raw
	}
	return bytes.ReplaceAll(raw, []byte(key), []byte("***"))
}
