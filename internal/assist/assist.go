package assist

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/llm"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// Limits of one turn. The message limits are checked before any model call.
const (
	MaxMessages     = 20
	MaxMessageBytes = 32 << 10
	MaxQuestions    = 5
	// MaxAttempts is the number of model calls one turn may make: the first
	// answer and up to two repairs.
	MaxAttempts = 3
)

// Kit is the name the model is resolved for, so an endpoint's
// kit_models can name a model for the assistant.
const Kit = "assistant"

// Marker opens every system prompt the assistant sends. The fake model of
// the standalone stack (agenttest.Demo) recognises an assistant request by
// it; a test keeps the two in step.
const Marker = "You write workflow definitions for OakAssistant"

// Default deadlines. A local model can take minutes for a long answer, so
// one call gets most of a turn; the turn's own deadline bounds the repairs
// together, and a candidate found before it passes is still answered.
const (
	DefaultCallTimeout = 150 * time.Second
	DefaultTurnTimeout = 5 * time.Minute
)

// Endpoints is what the assistant needs of the model server store
// (*llm.EndpointStore).
type Endpoints interface {
	Resolve(ctx context.Context, endpointID, modelOverride, kit string) (llm.Resolved, error)
}

// ValidateFunc judges a definition as a save would, without storing it:
// problems are what a save would refuse, warnings what it would let pass,
// and an error is trouble on the way (a forge that does not answer).
type ValidateFunc func(ctx context.Context, d *workflow.Definition) (workflow.Problems, []string, error)

// Options configure New.
type Options struct {
	Endpoints Endpoints
	Catalog   *workflow.Catalog
	Validate  ValidateFunc
	Logger    *slog.Logger
	// HTTPClient carries the model calls; nil uses a plain client.
	HTTPClient *http.Client
	// CallTimeout bounds one model call, TurnTimeout the whole turn; zero
	// takes the defaults.
	CallTimeout time.Duration
	TurnTimeout time.Duration
}

// Assistant drafts workflow definitions with a language model.
type Assistant struct {
	o Options
}

// New returns an Assistant.
func New(o Options) *Assistant {
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	if o.CallTimeout <= 0 {
		o.CallTimeout = DefaultCallTimeout
	}
	if o.TurnTimeout <= 0 {
		o.TurnTimeout = DefaultTurnTimeout
	}
	return &Assistant{o: o}
}

// Message is one entry of the conversation: the admin's words (user) or
// what the assistant said before (assistant).
type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// Roles of a Message.
const (
	RoleUser      = "user"
	RoleAssistant = "assistant"
)

// Integration is an integration's name and whether it takes chat messages
// (Slack, Mattermost, Discord) rather than HTTP requests.
type Integration struct {
	Name string
	Kind string
	Chat bool
}

// Names are what a definition may name: accounts (connections),
// repository references (account:owner/name) and integrations. Names
// only: never an address, a configuration or a secret.
type Names struct {
	Accounts     []string
	Repositories []string
	Integrations []Integration
}

// Request is one turn: the conversation so far, oldest first and ending
// with the admin's message, and the workflow as it is now, if there is one.
type Request struct {
	Messages   []Message
	Definition *workflow.Definition
	Names      Names
}

// Question is something the assistant needs to know. Assumption is what
// the draft assumes meanwhile, Options are short answers to pick from, and
// Path the trigger or step it is about (triggers[0], steps[2]).
type Question struct {
	Topic      string   `json:"topic"`
	Question   string   `json:"question"`
	Assumption string   `json:"assumption,omitempty"`
	Options    []string `json:"options,omitempty"`
	Path       string   `json:"path,omitempty"`
}

// Reply is the outcome of a turn. Definition is nil when the model only
// asked; otherwise Problems are what a save would refuse in it (empty when
// it is valid). Questions, Problems and Warnings are never nil.
type Reply struct {
	Message    string
	Definition *workflow.Definition
	Questions  []Question
	Problems   workflow.Problems
	Warnings   []string
	// Attempts is the number of model calls the turn made.
	Attempts int
	// Model is the model that answered.
	Model string
}

// RequestError is a request the assistant refuses before any model call;
// Msg is a sentence for the admin.
type RequestError struct{ Msg string }

func (e *RequestError) Error() string { return e.Msg }

// ModelError is a model that could not be asked or gave nothing usable;
// Msg is a sentence for the admin without an upstream body or a key, Err
// the cause for the log.
type ModelError struct {
	Msg string
	Err error
}

func (e *ModelError) Error() string {
	if e.Err != nil {
		return e.Msg + ": " + e.Err.Error()
	}
	return e.Msg
}

func (e *ModelError) Unwrap() error { return e.Err }

// CheckMessages applies the limits of a conversation.
func CheckMessages(ms []Message) error {
	switch {
	case len(ms) == 0:
		return &RequestError{"Write what the workflow should do."}
	case len(ms) > MaxMessages:
		return &RequestError{fmt.Sprintf("The conversation has more than %d messages; start a new one.", MaxMessages)}
	}
	total := 0
	for i, m := range ms {
		if m.Role != RoleUser && m.Role != RoleAssistant {
			return &RequestError{fmt.Sprintf("Message %d has the role %q; only user and assistant are allowed.", i+1, clip(m.Role, 40))}
		}
		if strings.TrimSpace(m.Content) == "" {
			return &RequestError{fmt.Sprintf("Message %d is empty.", i+1)}
		}
		total += len(m.Content)
	}
	if total > MaxMessageBytes {
		return &RequestError{fmt.Sprintf("The conversation is longer than %d KiB; start a new one.", MaxMessageBytes>>10)}
	}
	if ms[len(ms)-1].Role != RoleUser {
		return &RequestError{"The last message must be the admin's."}
	}
	return nil
}

// candidate is an answer whose definition decoded, with what Validate
// said about it.
type candidate struct {
	reply    parsed
	def      *workflow.Definition
	problems workflow.Problems
	warnings []string
	// nameOnly is true when every problem is a name the server knows
	// better than the model: another round would only make one up.
	nameOnly bool
}

// Turn asks the model for a workflow, validates what it drafts and lets it
// repair its draft, at most MaxAttempts calls in all. A draft that is still
// invalid after the last call is answered with its problems, not as an
// error. Nothing is stored.
func (a *Assistant) Turn(ctx context.Context, req Request) (Reply, error) {
	if err := CheckMessages(req.Messages); err != nil {
		return Reply{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, a.o.TurnTimeout)
	defer cancel()
	res, err := a.o.Endpoints.Resolve(ctx, "", "", Kit)
	if err != nil {
		return Reply{}, fmt.Errorf("assist: %w", err)
	}
	msgs, err := a.messages(req)
	if err != nil {
		return Reply{}, err
	}
	cfg := res.Config
	cfg.HTTPClient, cfg.Timeout, cfg.MaxRetries = a.o.HTTPClient, a.o.CallTimeout, 1
	c := llm.New(cfg)

	model := res.Model
	var best *candidate
	var asked *parsed
	attempts := 0
	for attempts < MaxAttempts {
		attempts++
		out, err := a.chat(ctx, c, res.Model, msgs)
		if err != nil {
			a.o.Logger.WarnContext(ctx, "assist: the model did not answer", "model", res.Model, "attempt", attempts,
				"err", llm.Redact(err.Error(), res.Config.APIKey))
			if best != nil || asked != nil {
				// What an earlier call gave is still worth more than an error.
				break
			}
			return Reply{}, modelError(err, res.Model)
		}
		model = cmp.Or(out.Model, res.Model)
		msgs = append(msgs, llm.Message{Role: RoleAssistant, Content: clip(out.Content, maxEcho)})
		p, perr := parseReply(out.Content)
		if perr != nil {
			msgs = append(msgs, llm.Message{Role: RoleUser, Content: formatCorrection})
			continue
		}
		if !p.hasDefinition() {
			return a.reply(Reply{Message: p.message, Attempts: attempts, Model: model}, p.questions, req.Names), nil
		}
		d, derr := p.decode()
		if derr != nil {
			if len(p.questions) > 0 {
				q := p
				asked = &q
			}
			msgs = append(msgs, llm.Message{Role: RoleUser, Content: correction(derr)})
			continue
		}
		ps, warnings, err := a.o.Validate(ctx, d)
		if err != nil {
			return Reply{}, fmt.Errorf("assist: %w", err)
		}
		best = &candidate{reply: p, def: d, problems: ps, warnings: warnings,
			nameOnly: len(ps) > 0 && len(nameProblems(a.o.Catalog, d, ps)) == len(ps)}
		if len(ps) == 0 || best.nameOnly {
			break
		}
		msgs = append(msgs, llm.Message{Role: RoleUser, Content: correction(ps)})
	}
	switch {
	case best != nil:
		r := Reply{Message: best.reply.message, Definition: best.def, Problems: best.problems, Warnings: best.warnings,
			Attempts: attempts, Model: model}
		return a.reply(r, best.reply.questions, req.Names), nil
	case asked != nil:
		return a.reply(Reply{Message: asked.message, Attempts: attempts, Model: model}, asked.questions, req.Names), nil
	}
	return Reply{}, &ModelError{Msg: fmt.Sprintf("The model %q did not answer with a workflow the assistant could read, "+
		"even after %d tries. Try again, rephrase the request, or choose a stronger model on the Models page.", model, attempts)}
}

// reply finishes r: the server's questions about names first (the checks
// know better than the model which names exist), then the model's that are
// not about the same place, at most MaxQuestions, and no nil lists.
func (a *Assistant) reply(r Reply, modelQs []Question, names Names) Reply {
	qs := []Question{}
	if r.Definition != nil {
		qs = append(qs, serverQuestions(a.o.Catalog, r.Definition, r.Problems, names)...)
	}
	taken := map[string]bool{}
	for _, q := range qs {
		taken[q.Path] = true
	}
	for _, q := range modelQs {
		if q.Path != "" && taken[q.Path] {
			continue
		}
		qs = append(qs, q)
	}
	if len(qs) > MaxQuestions {
		qs = qs[:MaxQuestions]
	}
	r.Questions = qs
	r.Message = sanitize(r.Message, maxMessage)
	if strings.TrimSpace(r.Message) == "" {
		// The client sends this back as the assistant's turn, and
		// CheckMessages refuses an empty one.
		r.Message = "I need to know a few things first."
		if r.Definition != nil {
			r.Message = "Here is the workflow."
		}
	}
	if r.Problems == nil {
		r.Problems = workflow.Problems{}
	}
	if r.Warnings == nil {
		r.Warnings = []string{}
	}
	return r
}

// modelError words a failed model call by its kind, never with the
// upstream body.
func modelError(err error, model string) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return &ModelError{Msg: "The model did not answer in time. Try again, or choose a faster model on the Models page.", Err: err}
	}
	e, ok := errors.AsType[*llm.Error](err)
	if !ok {
		return &ModelError{Msg: "The model could not be asked.", Err: err}
	}
	var msg string
	switch {
	case e.Kind == llm.KindAuth:
		msg = "The model server refused the API key. Check the key on the Models page."
	case e.Kind == llm.KindQuota:
		msg = "The model provider says the quota or credit of this account is used up."
	case e.Kind == llm.KindModelNotFound:
		msg = fmt.Sprintf("The model server does not know the model %q. Choose another model on the Models page.", model)
	case e.Kind == llm.KindContextLength:
		msg = "The conversation is too long for the model's context window. Start a new conversation, or choose a model with a larger window."
	case e.Kind == llm.KindTransient && e.Status == 0:
		msg = "The model server could not be reached or did not answer in time. Check that it is running and try again."
	case e.Kind == llm.KindTransient && e.Status == http.StatusTooManyRequests:
		msg = "The model server is busy (HTTP 429). Try again in a moment."
	case e.Kind == llm.KindTransient:
		msg = fmt.Sprintf("The model server reported an error (HTTP %d). Try again in a moment.", e.Status)
	case e.Status != 0:
		msg = fmt.Sprintf("The model server refused the request (HTTP %d). Check that %q is a language model.", e.Status, model)
	default:
		msg = "The model server's answer could not be read."
	}
	return &ModelError{Msg: msg, Err: err}
}
