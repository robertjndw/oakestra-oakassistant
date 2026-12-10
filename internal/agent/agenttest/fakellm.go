package agenttest

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
)

// Call is one scripted tool call.
type Call struct {
	Name string
	// Args is sent verbatim, so tests can script malformed JSON.
	Args string
}

// Turn is one scripted model reply.
type Turn struct {
	Text      string
	Reasoning string
	ToolCalls []Call
	// ArgsAsObject sends tool call arguments as a JSON object instead of a
	// string, as some servers do. Args must then be valid JSON.
	ArgsAsObject bool
	// Status, when non-zero, answers with this HTTP status and an error body
	// instead of a completion.
	Status int
	// ErrCode and ErrMessage fill the error body.
	ErrCode    string
	ErrMessage string
	// RetryAfter is sent as the Retry-After header of an error.
	RetryAfter string
	// PromptTokens overrides the reported prompt token count (default is an
	// estimate from the request size), for context budget tests.
	PromptTokens int
	// Block holds the request until the client gives up.
	Block bool
}

// ToolTurn is a turn that calls one tool.
func ToolTurn(name, args string) Turn { return Turn{ToolCalls: []Call{{Name: name, Args: args}}} }

// FinishTurn is a turn that calls the finish tool with args.
func FinishTurn(args string) Turn { return ToolTurn("finish", args) }

// TextTurn is a turn that only talks.
func TextTurn(text string) Turn { return Turn{Text: text} }

// Request is a chat request as received.
type Request struct {
	Model     string            `json:"model"`
	MaxTokens int               `json:"max_tokens"`
	Messages  []json.RawMessage `json:"messages"`
	Tools     []struct {
		Function struct {
			Name        string          `json:"name"`
			Description string          `json:"description"`
			Parameters  json.RawMessage `json:"parameters"`
		} `json:"function"`
	} `json:"tools"`
	// Header is the HTTP request header.
	Header http.Header `json:"-"`
}

// Message is a decoded entry of Request.Messages.
type Message struct {
	Role       string `json:"role"`
	Content    string `json:"content"`
	ToolCallID string `json:"tool_call_id"`
	ToolCalls  []struct {
		ID       string `json:"id"`
		Function struct {
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		} `json:"function"`
	} `json:"tool_calls"`
}

// Decoded returns the messages of the request.
func (r Request) Decoded() []Message {
	out := make([]Message, 0, len(r.Messages))
	for _, raw := range r.Messages {
		var m Message
		_ = json.Unmarshal(raw, &m)
		out = append(out, m)
	}
	return out
}

// ToolNames lists the tools offered in the request.
func (r Request) ToolNames() []string {
	out := make([]string, 0, len(r.Tools))
	for _, t := range r.Tools {
		out = append(out, t.Function.Name)
	}
	return out
}

// LastToolContent is the content of the last tool message, or "".
func (r Request) LastToolContent() string {
	msgs := r.Decoded()
	for _, m := range slices.Backward(msgs) {
		if m.Role == "tool" {
			return m.Content
		}
	}
	return ""
}

// Server is a scripted chat completions server.
type Server struct {
	HTTP *httptest.Server
	// Fallback answers requests past the end of the script.
	Fallback Turn
	// Respond, when set, decides every reply instead of the script.
	Respond func(req Request, index int) Turn
	// Models is what GET /v1/models lists.
	Models []string
	// RequireKey, when set, makes every request without this bearer token
	// fail with 401.
	RequireKey string
	// MaxRecorded, when positive, keeps only about that many of the latest
	// requests, so a long-running server does not grow without bound.
	MaxRecorded int
	// Decide, when set, answers POST /v1/systemone and /v1/decisions; without
	// it both answer 404, like a server that serves no decision model.
	Decide func(DecideRequest) DecideTurn
	// DecisionModels are listed by GET /v1/models with the capability
	// "decisions" (and the Models with "chat") when set.
	DecisionModels []string

	mu           sync.Mutex
	decideStatus int
	decides      []DecideRequest
	script       []Turn
	next         int
	requests     []Request
	count        int
	listings     int
}

// New starts a server that is closed when the test ends.
func New(t testing.TB, script ...Turn) *Server {
	t.Helper()
	s := NewServer(script...)
	s.HTTP = httptest.NewServer(s.Handler())
	t.Cleanup(s.HTTP.Close)
	return s
}

// NewServer returns a server that is not listening, for a process that
// mounts Handler itself (cmd/oas-fakeforge). HTTP stays nil, so BaseURL
// is only for servers made by New.
func NewServer(script ...Turn) *Server {
	return &Server{script: script, Fallback: TextTurn("done"), Models: []string{"fake-model"}}
}

// Handler serves /v1/models, /v1/chat/completions, and with Decide set
// /v1/systemone and /v1/decisions.
func (s *Server) Handler() http.Handler { return http.HandlerFunc(s.serve) }

// BaseURL is the OpenAI base URL, ending in /v1.
func (s *Server) BaseURL() string { return s.HTTP.URL + "/v1" }

// Requests returns every chat request received so far.
func (s *Server) Requests() []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Request(nil), s.requests...)
}

// ModelListings counts GET /v1/models calls.
func (s *Server) ModelListings() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.listings
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	if s.RequireKey != "" && r.Header.Get("Authorization") != "Bearer "+s.RequireKey {
		writeError(w, Turn{Status: http.StatusUnauthorized, ErrCode: "invalid_api_key", ErrMessage: "Incorrect API key provided: " + strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")})
		return
	}
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/v1/models":
		s.mu.Lock()
		s.listings++
		models, deciders := s.Models, s.DecisionModels
		s.mu.Unlock()
		data := make([]map[string]any, 0, len(models)+len(deciders))
		for _, m := range models {
			entry := map[string]any{"id": m, "object": "model"}
			if len(deciders) > 0 {
				entry["capabilities"] = []string{"chat"}
			}
			data = append(data, entry)
		}
		for _, m := range deciders {
			data = append(data, map[string]any{"id": m, "object": "model", "capabilities": []string{"decisions"}})
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"object": "list", "data": data})
	case r.Method == http.MethodPost && r.URL.Path == "/v1/chat/completions":
		s.chat(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/v1/systemone":
		s.decide(w, r, "systemone")
	case r.Method == http.MethodPost && r.URL.Path == "/v1/decisions":
		s.decide(w, r, "decisions")
	default:
		http.NotFound(w, r)
	}
}

func (s *Server) chat(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	var req Request
	if err := json.Unmarshal(body, &req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	req.Header = r.Header.Clone()

	s.mu.Lock()
	idx := s.count
	s.count++
	s.requests = append(s.requests, req)
	if s.MaxRecorded > 0 && len(s.requests) > s.MaxRecorded {
		s.requests = slices.Clone(s.requests[len(s.requests)-s.MaxRecorded/2:])
	}
	var turn Turn
	switch {
	case s.Respond != nil:
		turn = s.Respond(req, idx)
	case s.next < len(s.script):
		turn = s.script[s.next]
		s.next++
	default:
		turn = s.Fallback
	}
	s.mu.Unlock()

	if turn.Block {
		<-r.Context().Done()
		return
	}
	if turn.Status != 0 {
		writeError(w, turn)
		return
	}
	prompt := turn.PromptTokens
	if prompt == 0 {
		prompt = 50 + len(body)/4
	}
	msg := map[string]any{"role": "assistant", "content": turn.Text}
	if turn.Reasoning != "" {
		msg["reasoning_content"] = turn.Reasoning
	}
	finish := "stop"
	if len(turn.ToolCalls) > 0 {
		finish = "tool_calls"
		calls := make([]map[string]any, len(turn.ToolCalls))
		for i, c := range turn.ToolCalls {
			var args any = c.Args
			if turn.ArgsAsObject {
				args = json.RawMessage(c.Args)
			}
			calls[i] = map[string]any{
				"id": fmt.Sprintf("call_%d_%d", idx, i), "type": "function",
				"function": map[string]any{"name": c.Name, "arguments": args},
			}
		}
		msg["tool_calls"] = calls
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"id": fmt.Sprintf("chatcmpl-%d", idx), "object": "chat.completion", "created": 1, "model": req.Model,
		"choices": []any{map[string]any{"index": 0, "message": msg, "finish_reason": finish}},
		"usage":   map[string]any{"prompt_tokens": prompt, "completion_tokens": 10, "total_tokens": prompt + 10},
	})
}

func writeError(w http.ResponseWriter, t Turn) {
	msg := t.ErrMessage
	if msg == "" {
		msg = "scripted failure"
	}
	if t.RetryAfter != "" {
		w.Header().Set("Retry-After", t.RetryAfter)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(t.Status)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"message": msg, "type": "scripted_error", "code": t.ErrCode}})
}
