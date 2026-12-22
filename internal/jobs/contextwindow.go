package jobs

import (
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/llm"
)

// windowTTL is how long a context window, or the fact that it is unknown,
// is trusted. A redeployed engine can come back with another window, for
// example when vLLM sizes it from the KV cache memory it was given.
const windowTTL = 5 * time.Minute

// windowLookupTimeout keeps a slow /models from holding up the chat
// request that needs the window.
const windowLookupTimeout = 5 * time.Second

// windowFields are the model object fields that carry the context window:
// vLLM and SGLang report max_model_len, OpenRouter context_length, others
// one of the rest. OpenAI itself reports none.
var windowFields = []string{"max_model_len", "context_length", "context_window", "max_context_length"}

// windowErrors find the window in an engine's rejection, for endpoints
// whose /models does not report it (many gateways in front of vLLM list
// only ids). vLLM says "max_tokens=N cannot be
// greater than max_model_len=M" or "This model's maximum context length is
// M tokens".
var windowErrors = []*regexp.Regexp{
	regexp.MustCompile(`max_model_len[=\s:]+(\d+)`),
	regexp.MustCompile(`maximum context length is (\d+) tokens`),
}

type windowEntry struct {
	tokens int64 // 0: unknown
	// reasoning is set when /models lists the model with the reasoning
	// capability.
	reasoning bool
	until     time.Time
}

// windowCache holds context windows by endpoint and model.
type windowCache struct {
	mu sync.Mutex
	m  map[string]windowEntry
}

func windowKey(cfg llm.Config) string { return cfg.BaseURL + "\x00" + cfg.Model }

func (c *windowCache) get(key string, now time.Time) (windowEntry, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.m[key]
	if !ok || now.After(e.until) {
		return windowEntry{}, false
	}
	return e, true
}

func (c *windowCache) put(key string, e windowEntry, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil {
		c.m = map[string]windowEntry{}
	}
	e.until = now.Add(windowTTL)
	c.m[key] = e
}

// learn stores a window read from an engine's rejection. What /models
// said about the model's features still holds, so it is kept.
func (c *windowCache) learn(key string, tokens int64, now time.Time) {
	e, _ := c.get(key, now)
	e.tokens = tokens
	c.put(key, e, now)
}

// contextWindow returns the model's context window in tokens, 0 when the
// endpoint does not say. Lookups that fail are cached as unknown too, so
// an endpoint without the information is asked once per windowTTL, not
// once per chat request.
func (m *Manager) contextWindow(ctx context.Context, cfg llm.Config) int64 {
	return m.modelFacts(ctx, cfg).tokens
}

// modelFacts returns what the endpoint's /models says about the model: its
// context window and whether it reasons. Both are zero when the endpoint
// does not say.
func (m *Manager) modelFacts(ctx context.Context, cfg llm.Config) windowEntry {
	key := windowKey(cfg)
	if e, ok := m.windows.get(key, m.now()); ok {
		return e
	}
	ctx, cancel := context.WithTimeout(ctx, windowLookupTimeout)
	defer cancel()
	var e windowEntry
	if status, raw, err := m.do(ctx, cfg, http.MethodGet, "/models", nil); err == nil && status >= 200 && status < 300 {
		e.tokens, e.reasoning = factsFromModels(raw, cfg.Model)
	}
	m.windows.put(key, e, m.now())
	return e
}

// factsFromModels reads the window of model from a /models answer, and
// whether its features list names reasoning (the openai-api addon reports
// it for engines started with a reasoning parser).
func factsFromModels(raw []byte, model string) (window int64, reasoning bool) {
	var list struct {
		Data []map[string]json.RawMessage `json:"data"`
	}
	if json.Unmarshal(raw, &list) != nil {
		return 0, false
	}
	for _, d := range list.Data {
		var id string
		if json.Unmarshal(d["id"], &id) != nil || id != model {
			continue
		}
		var features []string
		if json.Unmarshal(d["features"], &features) == nil {
			reasoning = slices.Contains(features, llm.FeatureReasoning)
		}
		for _, f := range windowFields {
			var n int64
			if json.Unmarshal(d[f], &n) == nil && n > 0 {
				return n, reasoning
			}
		}
		return 0, reasoning
	}
	return 0, false
}

// windowFromError reads the window from a rejected request's body, 0 when
// it names none.
func windowFromError(raw []byte) int64 {
	for _, re := range windowErrors {
		if s := re.FindSubmatch(raw); s != nil {
			if n, err := strconv.ParseInt(string(s[1]), 10, 64); err == nil && n > 0 {
				return n
			}
		}
	}
	return 0
}

// outputCap is the most output tokens a request of this size may ask for
// in a window of window tokens: engines such as vLLM reject a request
// whose prompt plus max_tokens exceeds the window. 0 means no cap.
// inputEstimate errs high, so the cap errs low, which costs at most some
// output room and never a rejection.
func outputCap(window int64, body []byte) int64 {
	if window <= 0 {
		return 0
	}
	return max(1, window-inputEstimate(body))
}
