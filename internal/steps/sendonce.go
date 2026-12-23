package steps

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
)

// sendState is the claim of a call to an outside service: which attempt of
// the step made it, whether a call may be on its way, and its result once
// it came back.
type sendState struct {
	Attempt int             `json:"attempt"`
	Pending bool            `json:"pending,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	// Unkept says the call was answered but its result was too large to
	// keep in the claim.
	Unkept bool `json:"unkept,omitempty"`
}

// maxKeptResult bounds a result kept in the claim, below MaxClaimBytes.
const maxKeptResult = 12 << 10

// SendOnce makes an action's one call to an outside service (an HTTP
// integration, a chat service) so that a crash or a retry never makes it
// twice when it must not be: the claim says a call is pending before it is
// made and keeps its result after, so a repeated Run returns the kept
// result instead of calling again. A pending call without a result, found
// after a crash, is made again only when repeatable (a GET); otherwise the
// step fails with a sentence. A person's retry of the step (a new
// Info.Attempt) makes the call afresh.
//
// Errors of send are judged by their outcome (OutcomeOf): nothing sent is
// retried, or fails the step at once when the error is Permanent; a 429 or
// 503 the service answered with Retry-After is retried after that time; a
// 500, 502, 503 or 504 is retried when repeatable, since such trouble often
// passes; any other answer fails the step; an unknown outcome is retried
// only when repeatable. what names the call in sentences, such as "The request to
// billing".
func SendOnce[T any](ctx context.Context, env Env, claim *Claim, repeatable bool, what string, send func(ctx context.Context) (T, error)) (T, error) {
	var zero T
	var st sendState
	tried, err := claim.Load(&st)
	if err != nil {
		return zero, err
	}
	if tried && st.Attempt == env.Step.Attempt {
		switch {
		case len(st.Result) > 0:
			var out T
			if err := json.Unmarshal(st.Result, &out); err != nil {
				return zero, Fail(what+" was answered, but its result could not be read back.", err)
			}
			return out, nil
		case st.Unkept && !repeatable:
			return zero, Fail(what+" was answered before the server stopped, but its answer was too large to keep, and it is not sent twice. Retry the step to send it again.", nil)
		case st.Pending && !repeatable:
			return zero, Fail(what+" may have reached the service before the server stopped, and it is not sent twice in case it was carried out. Check the service; retrying the step sends it again.", nil)
		}
	}
	st = sendState{Attempt: env.Step.Attempt, Pending: true}
	if err := claim.Save(ctx, st); err != nil {
		return zero, err
	}
	out, err := send(ctx)
	if err == nil {
		st.Pending = false
		if raw, merr := json.Marshal(out); merr == nil && len(raw) <= maxKeptResult {
			st.Result = raw
		} else {
			st.Unkept = true
		}
		if err := claim.Save(ctx, st); err != nil {
			return zero, err
		}
		return out, nil
	}
	if ctx.Err() != nil {
		return zero, err
	}
	notSent := func() error {
		st.Pending = false
		return claim.Save(ctx, st)
	}
	if errors.Is(err, ErrNoIntegration) || errors.Is(err, ErrDryRun) {
		return zero, Fail(what+" has no service to go to.", err)
	}
	ie, _ := errors.AsType[*IntegrationError](err)
	msg := what + " failed."
	if ie != nil && ie.Msg != "" {
		msg = sentence(ie.Msg)
	}
	switch OutcomeOf(err) {
	case NotSent:
		if serr := notSent(); serr != nil {
			return zero, serr
		}
		if ie.Permanent {
			return zero, Fail(msg, err)
		}
		return zero, Retry(msg, err)
	case Answered:
		if ie.RetryAfter > 0 && (ie.Status == http.StatusTooManyRequests || ie.Status == http.StatusServiceUnavailable) {
			// The service said it did not take the call and when to come
			// back; only then is a write sent again.
			if serr := notSent(); serr != nil {
				return zero, serr
			}
			return zero, Retry(msg, &forge.RateLimitError{RetryAt: env.now().Add(ie.RetryAfter)})
		}
		if repeatable && unavailable(ie.Status) {
			return zero, Retry(msg, err)
		}
		return zero, Fail(msg, err)
	case Unknown:
	}
	if repeatable {
		return zero, Retry(msg, err)
	}
	return zero, Fail(strings.TrimSuffix(msg, ".")+"; it may or may not have been carried out, so it is not sent again. Check the service; retrying the step sends it again.", err)
}

func unavailable(status int) bool {
	switch status {
	case http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	}
	return false
}

func (env Env) now() time.Time {
	if env.Now != nil {
		return env.Now()
	}
	return time.Now()
}

func sentence(s string) string {
	s = strings.TrimSpace(s)
	if s != "" && !strings.HasSuffix(s, ".") {
		s += "."
	}
	return s
}
