package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	// DefaultMaxRetries applies when Config.MaxRetries is 0.
	DefaultMaxRetries = 3
	// DefaultTimeout bounds one attempt. Self-hosted models can be slow on a
	// long prompt, so it is generous.
	DefaultTimeout    = 5 * time.Minute
	defaultRetryDelay = time.Second
	maxRetryDelay     = 30 * time.Second
	maxResponseBytes  = 32 << 20
)

// Config says where the endpoint is and how to authenticate.
type Config struct {
	// BaseURL ends in /v1, for example http://10.0.0.5:8000/v1.
	BaseURL string
	// APIKey is sent as a bearer token. Empty sends no Authorization header.
	APIKey string
	// Model is the default model of chat requests that name none.
	Model string
	// Headers are added to every request.
	Headers map[string]string
	// MaxRetries is the number of retries after the first attempt, for
	// transient failures only. 0 means DefaultMaxRetries, negative disables.
	MaxRetries int
	// Timeout bounds each attempt; 0 means DefaultTimeout.
	Timeout time.Duration
	// HTTPClient replaces the default client; its own Timeout should stay
	// unset because Timeout is applied per attempt through the context.
	HTTPClient *http.Client
	// RetryDelay is the first backoff step, doubled per retry up to 30s.
	// 0 means one second.
	RetryDelay time.Duration
}

// Client calls one OpenAI-compatible endpoint. It is safe for concurrent use.
type Client struct {
	cfg  Config
	http *http.Client
}

// New returns a client for cfg.
func New(cfg Config) *Client {
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	switch {
	case cfg.MaxRetries == 0:
		cfg.MaxRetries = DefaultMaxRetries
	case cfg.MaxRetries < 0:
		cfg.MaxRetries = 0
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = DefaultTimeout
	}
	if cfg.RetryDelay <= 0 {
		cfg.RetryDelay = defaultRetryDelay
	}
	hc := cfg.HTTPClient
	if hc == nil {
		hc = &http.Client{}
	}
	return &Client{cfg: cfg, http: hc}
}

// Model is the default model name from the config.
func (c *Client) Model() string { return c.cfg.Model }

// Message is one chat message.
type Message struct {
	// Role is system, user, assistant or tool.
	Role    string
	Content string
	// ToolCalls are set on assistant messages that request tools.
	ToolCalls []ToolCall
	// ToolCallID answers the assistant tool call with this id (role tool).
	ToolCallID string
}

// ToolCall is one function call requested by the model.
type ToolCall struct {
	ID   string
	Name string
	// Arguments is the text the model produced. It may not be valid JSON.
	Arguments string
}

// ToolDef describes a function the model may call.
type ToolDef struct {
	Name        string
	Description string
	// Parameters is a JSON Schema object.
	Parameters json.RawMessage
}

// ChatRequest is one chat completion request.
type ChatRequest struct {
	// Model overrides Config.Model.
	Model       string
	Messages    []Message
	Tools       []ToolDef
	MaxTokens   int
	Temperature *float64
}

// Usage is the token count of one request.
type Usage struct {
	PromptTokens     int64
	CompletionTokens int64
	TotalTokens      int64
}

// Result is a finished chat completion.
type Result struct {
	Model        string
	Content      string
	Reasoning    string
	ToolCalls    []ToolCall
	FinishReason string
	// Usage is nil when the endpoint reported none.
	Usage    *Usage
	Duration time.Duration
}

type wireToolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type wireMessage struct {
	Role       string         `json:"role"`
	Content    string         `json:"content"`
	ToolCalls  []wireToolCall `json:"tool_calls,omitempty"`
	ToolCallID string         `json:"tool_call_id,omitempty"`
}

type wireTool struct {
	Type     string `json:"type"`
	Function struct {
		Name        string          `json:"name"`
		Description string          `json:"description,omitempty"`
		Parameters  json.RawMessage `json:"parameters,omitempty"`
	} `json:"function"`
}

type wireRequest struct {
	Model       string        `json:"model"`
	Messages    []wireMessage `json:"messages"`
	Tools       []wireTool    `json:"tools,omitempty"`
	MaxTokens   int           `json:"max_tokens,omitempty"`
	Temperature *float64      `json:"temperature,omitempty"`
}

type wireResponse struct {
	Model   string `json:"model"`
	Choices []struct {
		Message struct {
			Content   *string `json:"content"`
			Reasoning *string `json:"reasoning_content"`
			// Newer vLLM releases call it "reasoning".
			Reasoning2 *string `json:"reasoning"`
			ToolCalls  []struct {
				ID       string `json:"id"`
				Function struct {
					Name string `json:"name"`
					// Some servers send an object instead of a JSON string.
					Arguments json.RawMessage `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"message"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage *struct {
		PromptTokens     int64 `json:"prompt_tokens"`
		CompletionTokens int64 `json:"completion_tokens"`
		TotalTokens      int64 `json:"total_tokens"`
	} `json:"usage"`
}

// Chat runs one non-streaming completion, retrying transient failures.
func (c *Client) Chat(ctx context.Context, req ChatRequest) (*Result, error) {
	model := req.Model
	if model == "" {
		model = c.cfg.Model
	}
	wr := wireRequest{Model: model, MaxTokens: req.MaxTokens, Temperature: req.Temperature}
	for _, m := range req.Messages {
		wm := wireMessage{Role: m.Role, Content: m.Content, ToolCallID: m.ToolCallID}
		for _, tc := range m.ToolCalls {
			w := wireToolCall{ID: tc.ID, Type: "function"}
			w.Function.Name, w.Function.Arguments = tc.Name, tc.Arguments
			wm.ToolCalls = append(wm.ToolCalls, w)
		}
		wr.Messages = append(wr.Messages, wm)
	}
	for _, t := range req.Tools {
		w := wireTool{Type: "function"}
		w.Function.Name, w.Function.Description, w.Function.Parameters = t.Name, t.Description, t.Parameters
		wr.Tools = append(wr.Tools, w)
	}
	body, err := json.Marshal(wr)
	if err != nil {
		return nil, fmt.Errorf("llm: encode request: %w", err)
	}
	start := time.Now()
	var resp wireResponse
	_, err = c.do(ctx, http.MethodPost, "/chat/completions", body, func(raw []byte) error {
		resp = wireResponse{}
		if err := json.Unmarshal(raw, &resp); err != nil {
			return &Error{Kind: KindOther, Message: "response is not valid JSON: " + truncate(Redact(string(raw), c.cfg.APIKey), 200), Err: err}
		}
		// An empty choice list is a known failure mode of overloaded
		// gateways; the next attempt usually works.
		if len(resp.Choices) == 0 {
			return &Error{Kind: KindTransient, Message: "response has no choices"}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	res := &Result{Model: resp.Model, Duration: time.Since(start)}
	if resp.Usage != nil {
		u := Usage(*resp.Usage)
		res.Usage = &u
	}
	ch := resp.Choices[0]
	res.FinishReason = ch.FinishReason
	if ch.Message.Content != nil {
		res.Content = *ch.Message.Content
	}
	switch {
	case ch.Message.Reasoning != nil:
		res.Reasoning = *ch.Message.Reasoning
	case ch.Message.Reasoning2 != nil:
		res.Reasoning = *ch.Message.Reasoning2
	}
	for _, tc := range ch.Message.ToolCalls {
		res.ToolCalls = append(res.ToolCalls, ToolCall{ID: tc.ID, Name: tc.Function.Name, Arguments: argumentsText(tc.Function.Arguments)})
	}
	return res, nil
}

// argumentsText accepts both the standard JSON string and a bare JSON object.
func argumentsText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	if string(raw) == "null" {
		return ""
	}
	return string(raw)
}

// ListModels returns the model ids the endpoint serves, sorted. A settings
// health check uses it to prove URL and key work.
func (c *Client) ListModels(ctx context.Context) ([]string, error) {
	infos, err := c.ListModelInfo(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]string, len(infos))
	for i, m := range infos {
		out[i] = m.ID
	}
	return out, nil
}

// Model capabilities as servers such as the oakestra-openai-api addon
// report them in the model list.
const (
	CapabilityChat       = "chat"
	CapabilityDecisions  = "decisions"
	CapabilityEmbeddings = "embeddings"
)

// Model features as the same servers report them: what a model's requests
// may use beyond its routes.
const (
	// FeatureTools means the engine accepts tools in a chat request.
	FeatureTools = "tools"
	// FeatureReasoning means the model thinks before it answers, and those
	// tokens count against a request's max_tokens.
	FeatureReasoning = "reasoning"
)

// ModelInfo is one entry of the model list.
type ModelInfo struct {
	ID string
	// Capabilities is what the server says the model serves (CapabilityChat,
	// CapabilityDecisions); nil when it says nothing, which most servers do
	// and which then means "unknown", not "none".
	Capabilities []string
	// Features is what the server says the model's requests may use
	// (FeatureTools, FeatureReasoning); nil when it says nothing. An empty
	// list is not proof of absence either: the openai-api addon reports
	// none for "auto", whatever model that ends up at.
	Features []string
}

// ListModelInfo is ListModels with each model's capabilities and features,
// sorted by id.
func (c *Client) ListModelInfo(ctx context.Context) ([]ModelInfo, error) {
	raw, err := c.do(ctx, http.MethodGet, "/models", nil, nil)
	if err != nil {
		return nil, err
	}
	var resp struct {
		Data []struct {
			ID           string   `json:"id"`
			Capabilities []string `json:"capabilities"`
			Features     []string `json:"features"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, &Error{Kind: KindOther, Message: "model list is not valid JSON", Err: err}
	}
	out := make([]ModelInfo, 0, len(resp.Data))
	for _, m := range resp.Data {
		out = append(out, ModelInfo{ID: m.ID, Capabilities: m.Capabilities, Features: m.Features})
	}
	slices.SortFunc(out, func(a, b ModelInfo) int { return strings.Compare(a.ID, b.ID) })
	return out, nil
}

// do performs a request with the retry policy and returns the body of a 2xx.
// check, if set, inspects that body and may turn it into a (retryable) error.
func (c *Client) do(ctx context.Context, method, path string, body []byte, check func([]byte) error) ([]byte, error) {
	var lastErr error
	for attempt := 0; ; attempt++ {
		raw, err := c.once(ctx, method, path, body)
		if err == nil && check != nil {
			err = check(raw)
		}
		if err == nil {
			return raw, nil
		}
		lastErr = err
		if ctx.Err() != nil {
			return nil, fmt.Errorf("llm: %w", ctx.Err())
		}
		if !IsTransient(err) || attempt >= c.cfg.MaxRetries {
			return nil, lastErr
		}
		if err := sleep(ctx, c.backoff(attempt, lastErr)); err != nil {
			return nil, fmt.Errorf("llm: %w", err)
		}
	}
}

func (c *Client) backoff(attempt int, err error) time.Duration {
	d := min(c.cfg.RetryDelay<<attempt, maxRetryDelay)
	if e, ok := errors.AsType[*Error](err); ok && e.RetryAfter > 0 {
		d = min(max(d, e.RetryAfter), 2*time.Minute)
	}
	return d
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func (c *Client) once(ctx context.Context, method, path string, body []byte) ([]byte, error) {
	actx, cancel := context.WithTimeout(ctx, c.cfg.Timeout)
	defer cancel()
	var rdr io.Reader
	if body != nil {
		rdr = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(actx, method, c.cfg.BaseURL+path, rdr)
	if err != nil {
		return nil, &Error{Kind: KindOther, Message: "build request: " + err.Error(), Err: err}
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.cfg.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.cfg.APIKey)
	}
	for k, v := range c.cfg.Headers {
		req.Header.Set(k, v)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		// The transport error text can contain the URL but never headers.
		return nil, &Error{Kind: KindTransient, Message: truncate(Redact(err.Error(), c.cfg.APIKey), 300), Err: err}
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, &Error{Kind: KindTransient, Status: resp.StatusCode, Message: "read response: " + err.Error(), Err: err}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, classify(resp.StatusCode, raw, parseRetryAfter(resp.Header.Get("Retry-After")), c.cfg.APIKey)
	}
	return raw, nil
}

func parseRetryAfter(v string) time.Duration {
	if v == "" {
		return 0
	}
	if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n >= 0 {
		return time.Duration(n) * time.Second
	}
	if t, err := http.ParseTime(v); err == nil {
		return max(0, time.Until(t))
	}
	return 0
}
