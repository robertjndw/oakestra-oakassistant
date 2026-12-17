package integrations

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Outcome says what a failed call means for the outside service, so a
// caller can decide whether sending again could do something twice.
type Outcome int

// The outcomes of a failed call.
const (
	// NotSent: nothing reached the service (a refused request, an address
	// the guard refused, no connection). Sending again is safe.
	NotSent Outcome = iota + 1
	// Unknown: the request may have reached the service, but no usable
	// answer came back (a timeout after connecting, a broken connection,
	// an answer too large to read). Sending again may repeat it.
	Unknown
	// Answered: the service answered with a status that is not success, or
	// a chat service reported that it did not post. Error.Status has it.
	Answered
)

func (o Outcome) String() string {
	switch o {
	case NotSent:
		return "not_sent"
	case Unknown:
		return "unknown"
	case Answered:
		return "answered"
	default:
		return "invalid"
	}
}

// Causes an *Error unwraps to, besides context.Canceled and
// context.DeadlineExceeded.
var (
	// ErrInvalidRequest: the request was refused before anything was sent.
	ErrInvalidRequest = errors.New("integrations: invalid request")
	// ErrAddressRefused: the service's address is one the guard does not
	// allow.
	ErrAddressRefused = errors.New("integrations: address refused")
	// ErrUnreachable: no connection could be made.
	ErrUnreachable = errors.New("integrations: service unreachable")
	// ErrTimeout: the call ran out of time.
	ErrTimeout = errors.New("integrations: timed out")
	// ErrConnection: the connection broke after it was made.
	ErrConnection = errors.New("integrations: connection failed")
	// ErrResponseTooLarge: the answer was over the size cap.
	ErrResponseTooLarge = errors.New("integrations: response too large")
	// ErrStatus: the service answered with a status that is not success.
	ErrStatus = errors.New("integrations: unsuccessful status")
	// ErrRejected: a chat service answered success but did not post.
	ErrRejected = errors.New("integrations: message rejected")
)

// Error is a failed call. Its text is a sentence for people: it names the
// integration but never a URL, credential or raw transport error, since a
// chat kind's URL is itself the secret.
type Error struct {
	Outcome Outcome
	// Status is the HTTP status when one was received, else 0.
	Status int
	// RetryAfter is how long the service asked to wait, 0 when it did not.
	RetryAfter time.Duration
	// Code is a chat service's short failure code, such as
	// channel_not_found, reduced to letters, digits and underscores.
	Code  string
	msg   string
	cause error
}

func (e *Error) Error() string { return e.msg }

// Unwrap returns one of the package's causes or a context error, never a
// transport error that might quote an address.
func (e *Error) Unwrap() error { return e.cause }

func newError(o Outcome, cause error, format string, args ...any) *Error {
	return &Error{Outcome: o, cause: cause, msg: fmt.Sprintf(format, args...)}
}

// OutcomeOf returns the outcome of an error from this package. Any other
// error counts as Unknown, the outcome that never invites a second send.
func OutcomeOf(err error) Outcome {
	if e, ok := errors.AsType[*Error](err); ok {
		return e.Outcome
	}
	return Unknown
}

// maxRetryAfter bounds what a service can ask for, so a hostile or broken
// answer cannot park a caller for days.
const maxRetryAfter = time.Hour

// parseRetryAfter reads a Retry-After header: seconds or an HTTP date.
func parseRetryAfter(h http.Header, now time.Time) time.Duration {
	v := strings.TrimSpace(h.Get("Retry-After"))
	if v == "" {
		return 0
	}
	var d time.Duration
	if n, err := strconv.ParseFloat(v, 64); err == nil {
		if n <= 0 || n != n {
			return 0
		}
		if n > maxRetryAfter.Seconds() {
			return maxRetryAfter
		}
		d = time.Duration(n * float64(time.Second))
	} else if t, err := http.ParseTime(v); err == nil {
		d = t.Sub(now)
	}
	return min(max(d, 0), maxRetryAfter)
}

// cleanCode keeps a service's failure code safe to show: letters, digits
// and underscores, at most 64 of them; anything else makes it "".
func cleanCode(s string) string {
	s = strings.TrimSpace(s)
	if s == "" || len(s) > 64 {
		return ""
	}
	for i := range len(s) {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '_':
		default:
			return ""
		}
	}
	return s
}
