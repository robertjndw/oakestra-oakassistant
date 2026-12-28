package notify

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
)

type fake struct {
	sent []string
	err  error
}

func (f *fake) Lookup(_ context.Context, name string) (steps.IntegrationInfo, error) {
	switch name {
	case "chat":
		return steps.IntegrationInfo{Name: "chat", Kind: "slack", Chat: true}, nil
	case "api":
		return steps.IntegrationInfo{Name: "api", Kind: "http"}, nil
	}
	return steps.IntegrationInfo{}, steps.ErrNoIntegration
}

func (f *fake) Request(context.Context, string, steps.HTTPRequest) (steps.HTTPResponse, error) {
	return steps.HTTPResponse{}, errors.New("not http")
}

func (f *fake) Send(_ context.Context, _, text string) error {
	if f.err != nil {
		return f.err
	}
	f.sent = append(f.sent, text)
	return nil
}

type memClaim struct{ raw json.RawMessage }

func (m *memClaim) claim() *steps.Claim {
	return steps.NewClaim(m.raw, func(_ context.Context, raw json.RawMessage) error { m.raw = raw; return nil })
}

func env(f steps.Integrations, name, text string) steps.Env {
	return steps.Env{Run: steps.Run{ID: "run1"}, Step: steps.Info{ID: "s", Path: "steps[0]", Attempt: 1}, Integrations: f,
		Inputs: map[string]any{"integration": name, "text": text}}
}

func TestSendOnce(t *testing.T) {
	f := &fake{}
	m := &memClaim{}
	res, err := Send{}.Run(t.Context(), env(f, "chat", "Hello"), m.claim())
	if err != nil || res.Outputs["sent"] != true || len(f.sent) != 1 {
		t.Fatalf("send: %v, %v, %v", err, res.Outputs, f.sent)
	}
	if _, err := (Send{}).Run(t.Context(), env(f, "chat", "Hello"), m.claim()); err != nil || len(f.sent) != 1 {
		t.Fatalf("replay: %v, sent %d times", err, len(f.sent))
	}
}

func TestSendErrors(t *testing.T) {
	for _, tc := range []struct {
		name, integ, text string
		err               error
		want              string
	}{
		{"http integration", "api", "x", nil, "fail"},
		{"unknown", "nobody", "x", nil, "fail"},
		{"empty text", "chat", "  ", nil, "skip"},
		{"not sent", "chat", "x", &steps.IntegrationError{Outcome: steps.NotSent, Msg: "down"}, "retry"},
		{"unknown outcome", "chat", "x", &steps.IntegrationError{Outcome: steps.Unknown, Msg: "timed out"}, "fail"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Send{}.Run(t.Context(), env(&fake{err: tc.err}, tc.integ, tc.text), (&memClaim{}).claim())
			got := "ok"
			if _, ok := errors.AsType[*steps.FailError](err); ok {
				got = "fail"
			} else if _, ok := errors.AsType[*steps.RetryError](err); ok {
				got = "retry"
			} else if _, ok := errors.AsType[*steps.SkipError](err); ok {
				got = "skip"
			}
			if got != tc.want {
				t.Errorf("got %s (%v), want %s", got, err, tc.want)
			}
		})
	}
}

// A message that may have gone out before a crash is not sent again.
func TestSendPendingIsNotResent(t *testing.T) {
	raw, _ := json.Marshal(map[string]any{"attempt": 1, "pending": true})
	f := &fake{}
	_, err := Send{}.Run(t.Context(), env(f, "chat", "x"), (&memClaim{raw: raw}).claim())
	if _, ok := errors.AsType[*steps.FailError](err); !ok || len(f.sent) != 0 {
		t.Fatalf("%v, sent %d", err, len(f.sent))
	}
}

func TestSendDryRun(t *testing.T) {
	f := &fake{}
	e := env(steps.ReadOnlyIntegrations(f), "chat", "Hello")
	e.Run.DryRun = true
	res, err := Send{}.Run(t.Context(), e, (&memClaim{}).claim())
	if err != nil || len(f.sent) != 0 || res.Preview == nil || res.Preview.Body != "Hello" {
		t.Fatalf("%v, %d sent, %+v", err, len(f.sent), res.Preview)
	}
}

type cutting struct{ *fake }

func (cutting) Lookup(context.Context, string) (steps.IntegrationInfo, error) {
	return steps.IntegrationInfo{Name: "chat", Kind: "discord", Chat: true, MessageCut: func(s string) int {
		if len(s) > 2000 {
			return 2000
		}
		return 0
	}}, nil
}

func TestSendSaysWhatWasCut(t *testing.T) {
	const want = "Discord takes at most 2000 characters"
	m, f := &memClaim{}, cutting{&fake{}}
	e := env(f, "chat", strings.Repeat("x", 3000))
	dry := e
	dry.Run.DryRun = true
	for _, x := range []struct {
		env steps.Env
		m   *memClaim
	}{{e, m}, {e, m}, {dry, &memClaim{}}} {
		res, err := Send{}.Run(t.Context(), x.env, x.m.claim())
		if err != nil || !strings.Contains(res.Note, want) || len(res.Preview.Notes) != 1 {
			t.Errorf("dry %v: %v, note %q, preview notes %v", x.env.Run.DryRun, err, res.Note, res.Preview.Notes)
		}
	}
	res, err := Send{}.Run(t.Context(), env(f, "chat", "short"), (&memClaim{}).claim())
	if err != nil || strings.Contains(res.Note, "at most") || len(res.Preview.Notes) != 0 {
		t.Errorf("short: %v, %+v", err, res)
	}
}
