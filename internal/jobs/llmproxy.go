package jobs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/httpx"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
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
// real API key, the resolved model and the job's limits enforced. The
// upstream request is rebuilt from proxyFields; its output tokens are
// clamped to what is left under the job's token ceiling, and a request
// that names no cap gets the job's max_completion_tokens. When the model's
// context window is known, the cap also leaves room for the prompt in it.
// An answer without usage is charged an estimate of its own size. The key
// exists only in the outgoing request; it is scrubbed from whatever comes
// back.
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
	lim := m.limitsOf(ctx, j)
	budget := max(1, lim.TokenCeiling-j.LLMPromptTokens-j.LLMCompletionTokens)
	// The ceiling is far larger than any window, and vLLM rejects
	// max_tokens that does not fit next to the prompt, so the ceiling alone
	// is not a usable cap.
	limitFor := func(window int64) int64 {
		if c := outputCap(window, body); c > 0 {
			return min(budget, c)
		}
		return budget
	}
	def := int64(lim.MaxCompletionTokens)
	limit := clampOutput(req, limitFor(m.contextWindow(ctx, target)), def)
	out, err := json.Marshal(req)
	if err != nil {
		openAIError(w, http.StatusBadRequest, "invalid_request_error", "the request could not be re-encoded")
		return
	}
	if !m.takeRequest(ctx, w, j, lim) {
		return
	}
	status, resp, ok := m.forward(ctx, w, target, http.MethodPost, "/chat/completions", out)
	if !ok {
		return
	}
	// Behind a gateway, /models often has no window, but vLLM names it when
	// it rejects the cap. Remember it and retry once. The retry does not
	// count as another request because the rejected one used no tokens.
	if status == http.StatusBadRequest {
		if window := windowFromError(resp); window > 0 && limitFor(window) < limit {
			m.windows.learn(windowKey(target), window, m.now())
			clampOutput(req, limitFor(window), def)
			if out, err = json.Marshal(req); err != nil {
				openAIError(w, http.StatusBadRequest, "invalid_request_error", "the request could not be re-encoded")
				return
			}
			if status, resp, ok = m.forward(ctx, w, target, http.MethodPost, "/chat/completions", out); !ok {
				return
			}
		}
	}
	if status >= 200 && status < 300 {
		var usage struct {
			Usage *struct {
				PromptTokens     int64 `json:"prompt_tokens"`
				CompletionTokens int64 `json:"completion_tokens"`
			} `json:"usage"`
		}
		// An endpoint that does not report usage must not make the job's
		// token ceiling unlimited. Charging the cap would end a job after a
		// few requests for output it never got, so the answer is charged
		// its own size, by the same high estimate as the input.
		prompt, completion := inputEstimate(out), inputEstimate(resp)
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

// takeRequest counts one request against the job's ceilings in a single
// guarded update, so concurrent requests cannot overshoot them. Over a
// ceiling answers llm.CodeJobLimit, naming which one, so the runner
// neither retries nor mistakes it for the endpoint's quota.
func (m *Manager) takeRequest(ctx context.Context, w http.ResponseWriter, j Job, lim Limits) bool {
	res, err := m.o.DB.ExecContext(ctx, `UPDATE jobs SET llm_requests = llm_requests + 1, updated_at = ?
		WHERE id = ? AND llm_requests < ? AND llm_prompt_tokens + llm_completion_tokens < ?`,
		store.Millis(m.now()), j.ID, lim.RequestCeiling, lim.TokenCeiling)
	if err != nil {
		openAIError(w, http.StatusServiceUnavailable, "server_error", "the job's limits could not be checked")
		return false
	}
	if n, _ := res.RowsAffected(); n == 0 {
		msg := fmt.Sprintf("the job reached its token ceiling of %d tokens", lim.TokenCeiling)
		if cur, err := getJob(ctx, m.o.DB, j.ID); err == nil && cur.LLMRequests >= lim.RequestCeiling {
			msg = fmt.Sprintf("the job reached its request ceiling of %d requests", lim.RequestCeiling)
		}
		openAIError(w, http.StatusTooManyRequests, llm.CodeJobLimit, msg)
		return false
	}
	return true
}

// clampOutput sets the request's output cap: max_tokens and
// max_completion_tokens are lowered to limit where they ask for more (or
// are not a positive number), and max_tokens is set to def, at most limit,
// when the request has neither (def 0: limit). It returns the cap the
// request ends up with.
func clampOutput(req map[string]json.RawMessage, limit, def int64) int64 {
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
		if def > 0 {
			limit = min(limit, def)
		}
		req["max_tokens"], _ = json.Marshal(limit)
	}
	return limit
}

// errBadURL and errUnreadable tell forward which error to answer with.
var (
	errBadURL     = errors.New("invalid LLM endpoint URL")
	errUnreadable = errors.New("unreadable LLM endpoint answer")
)

// forward sends one request upstream and returns the scrubbed answer. ok
// is false when it already wrote an error.
func (m *Manager) forward(ctx context.Context, w http.ResponseWriter, cfg llm.Config, method, path string, body []byte) (status int, answer []byte, ok bool) {
	status, answer, err := m.do(ctx, cfg, method, path, body)
	switch {
	case err == nil:
		return status, answer, true
	case errors.Is(err, errBadURL):
		openAIError(w, http.StatusBadGateway, "server_error", "the LLM endpoint URL is invalid")
	case errors.Is(err, errUnreadable):
		openAIError(w, http.StatusBadGateway, "server_error", "the LLM endpoint's answer could not be read")
	case ctx.Err() != nil:
	default:
		// The transport error names the URL, which is not secret, but it
		// is not the runner's business either.
		m.log.Warn("jobs: LLM endpoint unreachable", "err", err)
		openAIError(w, http.StatusBadGateway, "server_error", "the LLM endpoint could not be reached")
	}
	return 0, nil, false
}

// do sends one request upstream with the endpoint's key and headers and
// returns the scrubbed answer.
func (m *Manager) do(ctx context.Context, cfg llm.Config, method, path string, body []byte) (status int, answer []byte, err error) {
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(cfg.BaseURL, "/")+path, rd)
	if err != nil {
		return 0, nil, errBadURL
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
		return 0, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxProxyResponse))
	if err != nil {
		return 0, nil, errUnreadable
	}
	// Some gateways echo the key they rejected.
	return resp.StatusCode, []byte(llm.Redact(string(raw), cfg.APIKey)), nil
}

// maxDecideRequest caps a decide request body: the input and 64 short
// questions fit easily.
const maxDecideRequest = 256 << 10

// proxyDecide forwards one decide request to the decision model the job
// was given at launch, with the same guarantees as proxyChat: the request
// is rebuilt from the validated questions, the model is forced, the key is
// injected and scrubbed from the answer, and the request counts against
// the job's ceilings. Only the normalised answers go back, never the
// upstream body.
func (m *Manager) proxyDecide(w http.ResponseWriter, r *http.Request, j Job) {
	ctx := r.Context()
	if j.DecisionModel == "" {
		openAIError(w, http.StatusNotFound, "model_not_found", "the job has no decision model")
		return
	}
	var in jobapi.DecideRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxDecideRequest))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		openAIError(w, http.StatusBadRequest, "invalid_request_error", "the request is not a decide request or larger than the proxy accepts")
		return
	}
	if err := in.Validate(); err != nil {
		openAIError(w, http.StatusBadRequest, "invalid_request_error", err.Error())
		return
	}
	target, ok := m.decisionTargetFor(ctx, w, j)
	if !ok {
		return
	}
	req := llm.DecideRequest{Model: target.Model, Input: in.Input, Questions: make([]llm.DecisionQuestion, len(in.Questions))}
	for i, q := range in.Questions {
		lq := llm.DecisionQuestion{ID: q.ID, Type: q.Type, Instructions: q.Instructions, Yes: q.Yes, No: q.No, Levels: q.Levels}
		for _, o := range q.Options {
			lq.Options = append(lq.Options, llm.DecisionOption{Name: o.Name, Description: o.Description})
		}
		req.Questions[i] = lq
	}
	path, body, err := llm.EncodeDecideRequest(target.API, req)
	if err != nil {
		m.log.Warn("jobs: cannot encode a decide request", "job", j.ID, "err", err)
		openAIError(w, http.StatusBadGateway, "server_error", "the decision model's route is not known")
		return
	}
	if !m.takeRequest(ctx, w, j, m.limitsOf(ctx, j)) {
		return
	}
	start := m.now()
	status, raw, ok := m.forward(ctx, w, target.Config, http.MethodPost, path, body)
	if !ok {
		return
	}
	if status < 200 || status >= 300 {
		// The upstream body is not passed on: the runner only needs to know
		// that it should fall back, and the status says enough for the event.
		openAIError(w, status, "upstream_error", fmt.Sprintf("the decision model answered HTTP %d", status))
		return
	}
	resp, err := llm.ParseDecideResponse(raw, req.Questions)
	if err != nil {
		openAIError(w, http.StatusBadGateway, "upstream_error", "the decision model's answer could not be read")
		return
	}
	// An engine that reports no usage is charged an estimate, as chat is,
	// so decide requests cannot bypass the token budget.
	prompt, completion := resp.Usage.InputTokens, resp.Usage.OutputTokens
	if prompt <= 0 && completion <= 0 {
		prompt, completion = inputEstimate(body), int64(len(req.Questions))
	}
	_, err = m.o.DB.ExecContext(ctx, `UPDATE jobs SET llm_prompt_tokens = llm_prompt_tokens + ?,
		llm_completion_tokens = llm_completion_tokens + ?, updated_at = ? WHERE id = ?`,
		max(0, prompt), max(0, completion), store.Millis(m.now()), j.ID)
	if err != nil {
		m.log.Warn("jobs: cannot record decision usage", "job", j.ID, "err", err)
	}
	out := jobapi.DecideResponse{Model: target.Model, Answers: map[string]jobapi.DecisionAnswer{},
		DurationMillis: m.now().Sub(start).Milliseconds()}
	for id, a := range resp.Answers {
		out.Answers[id] = jobapi.DecisionAnswer{Choice: a.Choice, Yes: a.Yes, Score: a.Score,
			Probabilities: a.Probabilities, Confidence: a.Confidence}
	}
	enc, err := json.Marshal(out)
	if err != nil {
		openAIError(w, http.StatusBadGateway, "server_error", "the decision model's answer could not be encoded")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	// forward scrubbed the raw answer already; option names are echoed
	// from it, so the encoded answer is scrubbed again.
	_, _ = w.Write([]byte(llm.Redact(string(enc), target.Config.APIKey)))
}

// decisionTargetFor re-resolves the decision model the job was given at
// launch. ok is false when it already answered.
func (m *Manager) decisionTargetFor(ctx context.Context, w http.ResponseWriter, j Job) (*llm.DecisionTarget, bool) {
	dr, ok := m.o.LLM.(DecisionResolver)
	if !ok {
		openAIError(w, http.StatusNotFound, "model_not_found", "the job's decision model is not configured any more")
		return nil, false
	}
	target, err := dr.DecisionTargetFor(ctx, j.DecisionEndpointID, j.DecisionModel)
	if errors.Is(err, llm.ErrNoDecisionModel) {
		openAIError(w, http.StatusNotFound, "model_not_found", "the job's decision model is not configured any more")
		return nil, false
	}
	if err != nil || target == nil {
		m.log.Warn("jobs: cannot resolve the decision model for the proxy", "job", j.ID, "err", err)
		openAIError(w, http.StatusServiceUnavailable, "server_error", "the decision model configuration could not be read")
		return nil, false
	}
	target.Config.Model = target.Model
	return target, true
}
