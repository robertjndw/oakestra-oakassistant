package llm

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/store"
)

// Check is one self-check of an endpoint. It has the same JSON shape as
// forge.Check, so the setup checklist renders both alike. It is defined here
// and not imported from forge because the runner image links this package,
// and pulling the forge layer into it would drag that layer into every job
// container; internal/api is the one place that sees both and converts.
type Check struct {
	ID      string `json:"id"`
	OK      bool   `json:"ok"`
	Message string `json:"message"`
	Hint    string `json:"hint,omitempty"`
}

// Check ids, in the order Verify reports them.
const (
	CheckEndpoint    = "endpoint"
	CheckModel       = "model"
	CheckChat        = "chat"
	CheckToolCalling = "tool_calling"
)

const (
	// verifyTimeout bounds each request of a verification. A cold local
	// model can take a while to answer its first request.
	verifyTimeout = 60 * time.Second
	// maxListedModels caps the models named in a hint.
	maxListedModels = 10
)

// Verify checks the stored endpoint id with its default model and every
// kit override. Only a missing endpoint or a database failure is an
// error; every problem with the endpoint itself is a failed Check. A
// decisions-only endpoint is never asked to chat, so it gets only the
// endpoint and model checks, for its decision model; VerifyDecision tests
// that model's answers.
func (s *EndpointStore) Verify(ctx context.Context, id string) ([]Check, error) {
	e, sealed, err := s.getSealed(ctx, s.db, id)
	if err != nil {
		return nil, err
	}
	var checks []Check
	cfg, err := s.config(e, sealed, "")
	switch {
	case errors.Is(err, store.ErrUnseal):
		checks = []Check{{ID: CheckEndpoint, Message: "The saved API key cannot be decrypted, most likely because OAS_SECRET_KEY was changed.",
			Hint: "Edit the model server and enter the API key again."},
			skipped(CheckModel), skipped(CheckChat), skipped(CheckToolCalling)}
	case err != nil:
		return nil, err
	case !e.ServesChat():
		checks = verifyDecisionsOnly(ctx, cfg, e.DecisionModel)
	default:
		models := []string{e.DefaultModel}
		for _, m := range e.KitModels {
			models = append(models, m)
		}
		checks = VerifyConfig(ctx, cfg, models)
	}
	// A check cut short by the caller says nothing about the endpoint and
	// must not replace a real result.
	if ctx.Err() == nil {
		if err := s.recordVerification(ctx, e.ID, fingerprint(e, sealed), checks); err != nil {
			return nil, err
		}
	}
	return checks, nil
}

// Verification is the stored outcome of an endpoint's last Verify.
type Verification struct {
	Checks []Check
	At     time.Time
	// Current is false when the address, key or models changed after the
	// check, so the result describes settings that are gone.
	Current bool
}

type storedVerification struct {
	Checks []Check `json:"checks"`
	At     int64   `json:"at"`
	Config string  `json:"config"`
}

// fingerprint identifies what a verification checked. The sealed key is
// enough to notice a new key without opening it.
func fingerprint(e Endpoint, sealed string) string {
	h := sha256.Sum256([]byte(e.BaseURL + "\x00" + sealed + "\x00" + e.DefaultModel + "\x00" + encodeModels(e.KitModels)))
	return hex.EncodeToString(h[:])
}

func (s *EndpointStore) recordVerification(ctx context.Context, id, config string, checks []Check) error {
	raw, err := json.Marshal(storedVerification{Checks: checks, At: store.Millis(time.Now()), Config: config})
	if err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE llm_endpoints SET last_verification = ? WHERE id = ?`, string(raw), id); err != nil {
		return fmt.Errorf("llm: save verification: %w", err)
	}
	return nil
}

// LastVerification returns the stored result of the last Verify of
// endpoint id; ok is false when it was never verified.
func (s *EndpointStore) LastVerification(ctx context.Context, id string) (v Verification, ok bool, err error) {
	var raw string
	err = s.db.QueryRowContext(ctx, `SELECT last_verification FROM llm_endpoints WHERE id = ?`, id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return Verification{}, false, ErrEndpointNotFound
	}
	if err != nil {
		return Verification{}, false, fmt.Errorf("llm: get verification: %w", err)
	}
	if raw == "" {
		return Verification{}, false, nil
	}
	var sv storedVerification
	if err := json.Unmarshal([]byte(raw), &sv); err != nil {
		return Verification{}, false, fmt.Errorf("llm: decode verification of %s: %w", id, err)
	}
	e, sealed, err := s.getSealed(ctx, s.db, id)
	if err != nil {
		return Verification{}, false, err
	}
	return Verification{Checks: sv.Checks, At: store.FromMillis(sv.At), Current: sv.Config == fingerprint(e, sealed)}, true, nil
}

// VerifyConfig runs the four checks against cfg: the address answers
// /models with the key, every model in models is listed (cfg.Model is
// always included), a short chat works, and a request offering a tool gets
// a tool call back. Later checks are reported as skipped while an earlier
// one fails, because they would only repeat its symptom. Messages never
// contain the key or the endpoint's raw error text.
func VerifyConfig(ctx context.Context, cfg Config, models []string) []Check {
	cfg.MaxRetries, cfg.Timeout = -1, verifyTimeout
	c := New(cfg)

	infos, err := c.ListModelInfo(ctx)
	if err != nil {
		return []Check{ExplainListError(cfg.BaseURL, err), skipped(CheckModel), skipped(CheckChat), skipped(CheckToolCalling)}
	}
	listed := make([]string, len(infos))
	for i, m := range infos {
		listed[i] = m.ID
	}
	out := []Check{{ID: CheckEndpoint, OK: true, Message: fmt.Sprintf("The server at %s answered and accepted the API key.", hostOf(cfg.BaseURL))}}

	want := dedupe(append([]string{cfg.Model}, models...))
	if m := missingModel(want, listed); m != nil {
		return append(out, *m, skipped(CheckChat), skipped(CheckToolCalling))
	}
	if m := notChatModel(want, infos); m != nil {
		return append(out, *m, skipped(CheckChat), skipped(CheckToolCalling))
	}
	out = append(out, Check{ID: CheckModel, OK: true, Message: "Every chosen model (" + strings.Join(want, ", ") + ") is available on the server."})

	_, err = c.Chat(ctx, ChatRequest{
		Messages:  []Message{{Role: "user", Content: "Reply with the single word: ok"}},
		MaxTokens: 64,
	})
	if err != nil {
		return append(out, explainChat(cfg.Model, err), skipped(CheckToolCalling))
	}
	out = append(out, Check{ID: CheckChat, OK: true, Message: "The model answered a short test question."})

	return append(out, c.checkTools(ctx, cfg.Model))
}

// verifyDecisionsOnly is Verify's endpoint and model checks for an
// endpoint without a chat model.
func verifyDecisionsOnly(ctx context.Context, cfg Config, decisionModel string) []Check {
	cfg.MaxRetries, cfg.Timeout = -1, verifyTimeout
	listed, err := New(cfg).ListModels(ctx)
	if err != nil {
		return []Check{ExplainListError(cfg.BaseURL, err), skipped(CheckModel)}
	}
	out := []Check{{ID: CheckEndpoint, OK: true, Message: fmt.Sprintf("The server at %s answered and accepted the API key.", hostOf(cfg.BaseURL))}}
	if m := missingModel([]string{decisionModel}, listed); m != nil {
		return append(out, *m)
	}
	return append(out, Check{ID: CheckModel, OK: true,
		Message: "The decision model " + quoteModels([]string{decisionModel}) + " is available on the server. This model server serves only decisions, so it is never asked to chat."})
}

func (c *Client) checkTools(ctx context.Context, model string) Check {
	res, err := c.Chat(ctx, ChatRequest{
		Messages: []Message{{Role: "user", Content: "Call the ping tool now. Do not answer in text."}},
		Tools: []ToolDef{{
			Name:        "ping",
			Description: "Call this tool to show that tool calling works.",
			Parameters:  json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`),
		}},
		MaxTokens: 256,
	})
	switch {
	case err == nil && len(res.ToolCalls) > 0:
		return Check{ID: CheckToolCalling, OK: true, Message: "The model can call tools, which the assistant needs to read repository files."}
	case err == nil:
		return Check{ID: CheckToolCalling, Message: "The model answered in plain text instead of calling the test tool. The assistant cannot work with a model that does not call tools.",
			Hint: toolHint(model)}
	}
	if e, ok := errors.AsType[*Error](err); ok && e.Kind == KindBadRequest {
		return Check{ID: CheckToolCalling, Message: "The server refused a request that offers tools to the model.", Hint: toolHint(model)}
	}
	return explainChat(model, err)
}

func toolHint(model string) string {
	return "Tool calling has to be switched on where the model is served. For vLLM, start the server with --enable-auto-tool-choice and a --tool-call-parser that matches the model family (for example hermes, llama3_json or mistral). " +
		"Other servers have a similar setting, and some models, such as the older base models, cannot call tools at all. Pick a model that is described as supporting tool or function calling (checked: " + model + ")."
}

func skipped(id string) Check {
	return Check{ID: id, Message: "Skipped until the checks above pass."}
}

// ExplainListError turns a failed model listing into the plain-language
// check Verify reports for its first step; the admin API's models routes
// use it for their own listings.
func ExplainListError(baseURL string, err error) Check {
	host := hostOf(baseURL)
	c := Check{ID: CheckEndpoint}
	e, ok := errors.AsType[*Error](err)
	switch {
	case !ok:
		c.Message = "The check was interrupted before the server at " + host + " answered."
		c.Hint = "Run the check again."
	case e.Kind == KindAuth:
		c.Message = fmt.Sprintf("The server at %s rejected the API key.", host)
		c.Hint = "Edit the model server and enter the API key again. Check for a missing or extra character, and that the key belongs to this server. If the server needs no key, leave the field empty."
	case e.Status == 404 || e.Status == 405 || (e.Kind == KindOther && e.Status == 0):
		c.Message = fmt.Sprintf("The server at %s is reachable, but the address does not look like an OpenAI-compatible API (it has no model list there).", host)
		c.Hint = pathHint(baseURL)
	case e.Status >= 500:
		c.Message = fmt.Sprintf("The server at %s is reachable but reports an internal error (HTTP %d).", host, e.Status)
		c.Hint = "Check that the model server finished starting and look at its log. If it was just started, wait a minute and check again."
	case e.Status == 0 && isTimeout(err):
		c.Message = fmt.Sprintf("The server at %s did not answer in time.", host)
		c.Hint = "Check that the host name and port are right and that no firewall drops the traffic. A model server that is still loading its model can also be slow to answer."
	case e.Status == 0:
		c.Message = fmt.Sprintf("The server at %s cannot be reached.", host)
		c.Hint = unreachableHint(baseURL)
	default:
		c.Message = fmt.Sprintf("The server at %s answered the model list request with an unexpected error (HTTP %d).", host, e.Status)
		c.Hint = pathHint(baseURL)
	}
	return c
}

func pathHint(baseURL string) string {
	h := "The base URL normally ends in /v1, for example http://10.0.0.5:8000/v1."
	if u, err := url.Parse(baseURL); err == nil && !strings.HasSuffix(strings.TrimRight(u.Path, "/"), "/v1") {
		h = "The base URL does not end in /v1, which OpenAI-compatible servers (vLLM, Ollama, the Oakestra OpenAI API addon) usually need, for example http://10.0.0.5:8000/v1. Try adding it, or check the path your provider documents."
	}
	return h
}

func unreachableHint(baseURL string) string {
	h := "Check the host name and port in the base URL, that the model server is running, and that this machine is allowed to reach it (firewall, network)."
	if u, err := url.Parse(baseURL); err == nil {
		switch u.Hostname() {
		case "localhost", "127.0.0.1", "::1":
			h += " The address points to localhost, which here means the assistant's own container, not the machine with the model. Use the machine's network address instead."
		}
	}
	return h
}

func missingModel(want, listed []string) *Check {
	var missing []string
	for _, m := range want {
		if m != "" && !slices.Contains(listed, m) {
			missing = append(missing, m)
		}
	}
	if slices.Contains(want, "") {
		return &Check{ID: CheckModel, Message: "No model name is set for this model server.", Hint: availableHint(listed)}
	}
	if len(missing) == 0 {
		return nil
	}
	noun := "The model"
	if len(missing) > 1 {
		noun = "The models"
	}
	return &Check{ID: CheckModel,
		Message: fmt.Sprintf("%s %s is not offered by the server.", noun, quoteModels(missing)),
		Hint:    "Change the model name on the model server to one the server offers. " + availableHint(listed)}
}

// notChatModel fails the model check for a chosen model the server lists
// without the chat capability, such as an embedding model: the chat check
// would fail too, but with the engine's error instead of the reason. A
// server that reports no capabilities is not judged.
func notChatModel(want []string, infos []ModelInfo) *Check {
	var chat []string
	for _, m := range infos {
		if m.Capabilities == nil || slices.Contains(m.Capabilities, CapabilityChat) {
			chat = append(chat, m.ID)
		}
	}
	for _, m := range infos {
		if !slices.Contains(want, m.ID) || m.Capabilities == nil || slices.Contains(m.Capabilities, CapabilityChat) {
			continue
		}
		serves := "nothing the assistant can use"
		if len(m.Capabilities) > 0 {
			serves = "only " + strings.Join(m.Capabilities, " and ")
		}
		return &Check{ID: CheckModel,
			Message: fmt.Sprintf("The model %s serves %s on this server, not chat.", quoteModels([]string{m.ID}), serves),
			Hint:    "Pick a language model for the model server. " + availableHint(chat)}
	}
	return nil
}

func availableHint(listed []string) string {
	if len(listed) == 0 {
		return "The server lists no models at all; check that a model is loaded."
	}
	shown := listed
	more := ""
	if len(shown) > maxListedModels {
		more = fmt.Sprintf(" and %d more", len(shown)-maxListedModels)
		shown = shown[:maxListedModels]
	}
	return "Available models: " + strings.Join(shown, ", ") + more + "."
}

func explainChat(model string, err error) Check {
	c := Check{ID: CheckChat}
	e, ok := errors.AsType[*Error](err)
	switch {
	case !ok:
		c.Message = "The check was interrupted before the model answered."
		c.Hint = "Run the check again."
	case e.Kind == KindAuth:
		c.Message = "The server accepted the key for the model list but rejected it for chat."
		c.Hint = "Check that the API key is allowed to use chat requests and the model " + quoteModels([]string{model}) + "."
	case e.Kind == KindQuota:
		c.Message = "The provider says the quota or credit of this account is used up."
		c.Hint = "Add credit or raise the limit with the provider, or use another key."
	case e.Kind == KindModelNotFound:
		c.Message = "The server does not know the model " + quoteModels([]string{model}) + " when asked to chat."
		c.Hint = "Choose a model from the list the server offers."
	case e.Status == 0 && isTimeout(err):
		c.Message = "The model did not answer in time."
		c.Hint = "The model may still be loading or is too slow for this hardware. Wait a moment and check again, or pick a smaller model."
	case e.Status == 0:
		c.Message = "The connection to the server broke while the model was answering."
		c.Hint = "Check that the model server is running and has enough memory, then check again."
	case e.Status >= 500:
		c.Message = fmt.Sprintf("The model server reported an internal error while answering (HTTP %d).", e.Status)
		c.Hint = "Look at the model server's log. Out-of-memory errors are common; a smaller model may help."
	default:
		c.Message = fmt.Sprintf("The server refused the test question (HTTP %d).", e.Status)
		c.Hint = "Check that the model " + quoteModels([]string{model}) + " is a language model; plain text-completion models cannot be used."
	}
	return c
}

func isTimeout(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	ne, ok := errors.AsType[net.Error](err)
	return ok && ne.Timeout()
}

// hostOf is host[:port] of a base URL, never userinfo or path.
func hostOf(baseURL string) string {
	if u, err := url.Parse(baseURL); err == nil && u.Host != "" {
		return u.Host
	}
	return "the configured address"
}

func quoteModels(ms []string) string {
	q := make([]string, len(ms))
	for i, m := range ms {
		q[i] = `"` + m + `"`
	}
	return strings.Join(q, ", ")
}

func dedupe(in []string) []string {
	out := slices.Clone(in)
	slices.Sort(out)
	return slices.Compact(out)
}
