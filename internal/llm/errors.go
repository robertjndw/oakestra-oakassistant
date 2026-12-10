package llm

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// Kind classifies a failed request by what the caller should do about it.
type Kind int

const (
	// KindOther is a failure that is neither retryable nor otherwise known.
	KindOther Kind = iota
	// KindAuth means the endpoint rejected the credentials (401, 403).
	KindAuth
	// KindQuota means the account has no budget left (429 insufficient_quota,
	// 402). Retrying cannot help.
	KindQuota
	// KindModelNotFound means the endpoint does not serve the model.
	KindModelNotFound
	// KindContextLength means the prompt was larger than the model's window.
	KindContextLength
	// KindBadRequest is any other 400-class rejection of the request itself.
	KindBadRequest
	// KindTransient is worth retrying: network errors, timeouts, 5xx and
	// ordinary rate limits.
	KindTransient
	// KindJobLimit means the server's job proxy refused the request because
	// the job reached its token or request ceiling (CodeJobLimit).
	KindJobLimit
)

// CodeJobLimit is the error code the job proxy answers with when a job
// reached one of its own limits. It is not the endpoint's quota, and
// retrying cannot help.
const CodeJobLimit = "job_limit_reached"

func (k Kind) String() string {
	switch k {
	case KindAuth:
		return "auth"
	case KindQuota:
		return "quota"
	case KindModelNotFound:
		return "model_not_found"
	case KindContextLength:
		return "context_length"
	case KindBadRequest:
		return "bad_request"
	case KindTransient:
		return "transient"
	case KindJobLimit:
		return "job_limit"
	case KindOther:
		return "other"
	default:
		return "unknown"
	}
}

// Sentinels for errors.Is; an *Error matches the sentinel of its Kind.
var (
	ErrAuth          = &Error{Kind: KindAuth}
	ErrQuota         = &Error{Kind: KindQuota}
	ErrModelNotFound = &Error{Kind: KindModelNotFound}
	ErrContextLength = &Error{Kind: KindContextLength}
	ErrBadRequest    = &Error{Kind: KindBadRequest}
	ErrTransient     = &Error{Kind: KindTransient}
	ErrJobLimit      = &Error{Kind: KindJobLimit}
)

// Error is a failed call to the endpoint.
type Error struct {
	Kind Kind
	// Status is the HTTP status, 0 for failures before a response arrived.
	Status int
	// Code is the endpoint's machine-readable error code, if any.
	Code    string
	Message string
	// RetryAfter is the delay the endpoint asked for, if any.
	RetryAfter time.Duration
	// Err is the underlying transport error, if any.
	Err error
}

func (e *Error) Error() string {
	var b strings.Builder
	b.WriteString("llm: ")
	b.WriteString(e.Kind.String())
	if e.Status != 0 {
		fmt.Fprintf(&b, " (HTTP %d)", e.Status)
	}
	if e.Code != "" {
		b.WriteString(" [" + e.Code + "]")
	}
	if e.Message != "" {
		b.WriteString(": " + e.Message)
	}
	return b.String()
}

// Unwrap returns the transport error, if any.
func (e *Error) Unwrap() error { return e.Err }

// Is makes errors.Is(err, llm.ErrQuota) and friends work.
func (e *Error) Is(target error) bool {
	t, ok := target.(*Error)
	return ok && t.Status == 0 && t.Code == "" && t.Message == "" && t.Kind == e.Kind
}

// IsTransient reports whether err is worth retrying.
func IsTransient(err error) bool { return errors.Is(err, ErrTransient) }

// apiErrorBody covers the OpenAI shape {"error":{...}} and the vLLM shape
// {"object":"error","message":...,"type":...,"code":404}.
type apiErrorBody struct {
	Error *struct {
		Message string          `json:"message"`
		Type    string          `json:"type"`
		Code    json.RawMessage `json:"code"`
	} `json:"error"`
	Message string          `json:"message"`
	Type    string          `json:"type"`
	Code    json.RawMessage `json:"code"`
}

func codeString(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var n json.Number
	if json.Unmarshal(raw, &n) == nil {
		return n.String()
	}
	return ""
}

// classify turns an HTTP failure into an *Error. secret is scrubbed from the
// message because some gateways echo the offending key back.
func classify(status int, body []byte, retryAfter time.Duration, secret string) *Error {
	e := &Error{Status: status, RetryAfter: retryAfter}
	var typ string
	var b apiErrorBody
	if json.Unmarshal(body, &b) == nil {
		switch {
		case b.Error != nil:
			e.Message, typ, e.Code = b.Error.Message, b.Error.Type, codeString(b.Error.Code)
		default:
			e.Message, typ, e.Code = b.Message, b.Type, codeString(b.Code)
		}
	}
	if e.Message == "" {
		e.Message = strings.TrimSpace(string(body))
	}
	e.Message = truncate(Redact(e.Message, secret), 500)

	lower := strings.ToLower(e.Message)
	code := strings.ToLower(e.Code)
	typ = strings.ToLower(typ)
	switch {
	case code == CodeJobLimit:
		e.Kind = KindJobLimit
	case status == 401 || status == 403:
		e.Kind = KindAuth
	case status == 402 || code == "insufficient_quota" || typ == "insufficient_quota" ||
		(status == 429 && strings.Contains(lower, "exceeded your current quota")):
		e.Kind = KindQuota
	case code == "model_not_found" || (status == 404 && strings.Contains(lower, "model")):
		e.Kind = KindModelNotFound
	case code == "context_length_exceeded" || (status == 400 && (strings.Contains(lower, "context length") ||
		strings.Contains(lower, "maximum context") || strings.Contains(lower, "context window"))):
		e.Kind = KindContextLength
	case status == http.StatusNotImplemented:
		// vLLM answers 501 for a route the model cannot serve (a decision
		// checkpoint on /decisions, a model without a logprobs mode);
		// asking again gets the same answer.
		e.Kind = KindBadRequest
	case status == 429 || status == 408 || status == 425 || status >= 500:
		e.Kind = KindTransient
	case status >= 400 && status < 500:
		e.Kind = KindBadRequest
	default:
		e.Kind = KindOther
	}
	return e
}

// Redact replaces every secret in s with "***". Secrets shorter than four
// bytes are left alone, since masking them would garble the text without
// hiding anything.
func Redact(s string, secrets ...string) string {
	for _, sec := range secrets {
		if len(sec) >= 4 {
			s = strings.ReplaceAll(s, sec, "***")
		}
	}
	return s
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}
