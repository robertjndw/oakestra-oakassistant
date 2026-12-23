package httpreq

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
)

// fake is an HTTP integration "api" whose answers the test scripts.
type fake struct {
	calls []steps.HTTPRequest
	next  func() (steps.HTTPResponse, error)
}

func (f *fake) Lookup(_ context.Context, name string) (steps.IntegrationInfo, error) {
	switch name {
	case "api":
		return steps.IntegrationInfo{Name: "api", Kind: "http"}, nil
	case "chat":
		return steps.IntegrationInfo{Name: "chat", Kind: "slack", Chat: true}, nil
	}
	return steps.IntegrationInfo{}, steps.ErrNoIntegration
}

func (f *fake) Request(_ context.Context, _ string, req steps.HTTPRequest) (steps.HTTPResponse, error) {
	f.calls = append(f.calls, req)
	if f.next != nil {
		return f.next()
	}
	return steps.HTTPResponse{Status: 200, ContentType: "application/json", Body: []byte(`{"id":7}`), JSON: map[string]any{"id": float64(7)}}, nil
}

func (f *fake) Send(context.Context, string, string) error { return errors.New("not a chat") }

type memClaim struct{ raw json.RawMessage }

func (m *memClaim) claim() *steps.Claim {
	return steps.NewClaim(m.raw, func(_ context.Context, raw json.RawMessage) error { m.raw = raw; return nil })
}

func env(f *fake, in map[string]any) steps.Env {
	return steps.Env{Run: steps.Run{ID: "run1"}, Step: steps.Info{ID: "s", Path: "steps[0]", Attempt: 1}, Integrations: f, Inputs: in,
		Now: func() time.Time { return time.Unix(1000, 0) }}
}

func post() map[string]any {
	return map[string]any{"integration": "api", "method": "POST", "path": "/alerts", "body": map[string]any{"n": float64(1)},
		"query": map[string]any{"token": "secret-value"}}
}

func get(onError string) map[string]any {
	m := map[string]any{"integration": "api", "path": "/"}
	if onError != "" {
		m["on_error_status"] = onError
	}
	return m
}

func TestRequestSendsOnceAndKeepsTheResult(t *testing.T) {
	f := &fake{}
	m := &memClaim{}
	res, err := Request{}.Run(t.Context(), env(f, post()), m.claim())
	if err != nil {
		t.Fatal(err)
	}
	if res.Outputs["status"] != 200 || res.Outputs["ok"] != true || res.Outputs["body"] == nil {
		t.Errorf("outputs %v", res.Outputs)
	}
	if len(f.calls) != 1 || !strings.HasPrefix(f.calls[0].IdempotencyKey, "oas-") || f.calls[0].JSON == nil {
		t.Fatalf("calls %+v", f.calls)
	}
	if strings.Contains(res.Preview.Title, "secret-value") {
		t.Errorf("the preview shows a query value: %s", res.Preview.Title)
	}
	// A replay (a crash after the claim kept the answer) returns it.
	again, err := Request{}.Run(t.Context(), env(f, post()), m.claim())
	if err != nil || len(f.calls) != 1 || again.Outputs["status"] != 200 {
		t.Fatalf("replay: %v, %d calls, %v", err, len(f.calls), again.Outputs)
	}
	// A person's retry is a new attempt with its own key.
	e := env(f, post())
	e.Step.Attempt = 2
	if _, err := (Request{}).Run(t.Context(), e, m.claim()); err != nil || len(f.calls) != 2 {
		t.Fatalf("new attempt: %v, %d calls", err, len(f.calls))
	}
	if f.calls[0].IdempotencyKey == f.calls[1].IdempotencyKey {
		t.Error("two attempts share an idempotency key")
	}
}

// A claim that says a write may be on its way, with no answer, is what a
// crash during the call leaves: a POST is never sent again, a GET is.
func TestPendingAfterACrash(t *testing.T) {
	pending := func() *memClaim {
		raw, _ := json.Marshal(map[string]any{"attempt": 1, "pending": true})
		return &memClaim{raw: raw}
	}
	f := &fake{}
	_, err := Request{}.Run(t.Context(), env(f, post()), pending().claim())
	if _, ok := errors.AsType[*steps.FailError](err); !ok || len(f.calls) != 0 {
		t.Fatalf("POST: %v, %d calls", err, len(f.calls))
	}
	if _, err := (Request{}).Run(t.Context(), env(f, map[string]any{"integration": "api", "method": "GET", "path": "/"}), pending().claim()); err != nil || len(f.calls) != 1 {
		t.Fatalf("GET: %v, %d calls", err, len(f.calls))
	}
}

func TestRequestErrors(t *testing.T) {
	answered := func(status int, after time.Duration) func() (steps.HTTPResponse, error) {
		return func() (steps.HTTPResponse, error) {
			return steps.HTTPResponse{Status: status}, &steps.IntegrationError{Outcome: steps.Answered, Status: status, RetryAfter: after, Msg: "api answered"}
		}
	}
	for _, tc := range []struct {
		name    string
		in      map[string]any
		next    func() (steps.HTTPResponse, error)
		want    string // fail, retry, rate, ok
		pending bool
	}{
		// An answer that fails the step leaves the call pending: a 500 may
		// have done part of the work, so a replay never sends it again.
		{"not sent", post(), func() (steps.HTTPResponse, error) {
			return steps.HTTPResponse{}, &steps.IntegrationError{Outcome: steps.NotSent, Msg: "unreachable"}
		}, "retry", false},
		{"not sent and never can be", post(), func() (steps.HTTPResponse, error) {
			return steps.HTTPResponse{}, &steps.IntegrationError{Outcome: steps.NotSent, Permanent: true, Msg: "address refused"}
		}, "fail", false},
		{"unknown post", post(), func() (steps.HTTPResponse, error) {
			return steps.HTTPResponse{}, &steps.IntegrationError{Outcome: steps.Unknown, Msg: "timed out"}
		}, "fail", true},
		{"unknown get", map[string]any{"integration": "api", "path": "/"}, func() (steps.HTTPResponse, error) {
			return steps.HTTPResponse{}, &steps.IntegrationError{Outcome: steps.Unknown, Msg: "timed out"}
		}, "retry", true},
		{"429 with retry-after", post(), answered(429, time.Minute), "rate", false},
		{"429 without retry-after", post(), answered(429, 0), "fail", true},
		{"500", post(), answered(500, 0), "fail", true},
		{"500 continue", func() map[string]any { m := post(); m["on_error_status"] = "continue"; return m }(), answered(500, 0), "ok", false},
		{"503 continue with retry-after", func() map[string]any { m := post(); m["on_error_status"] = "continue"; return m }(), answered(503, time.Second), "rate", false},
		{"get 500", get(""), answered(500, 0), "retry", true},
		{"get 503", get(""), answered(503, 0), "retry", true},
		{"get 503 with retry-after", get(""), answered(503, time.Second), "rate", false},
		{"get 404", get(""), answered(404, 0), "fail", true},
		{"get 501", get(""), answered(501, 0), "fail", true},
		{"get 502 continue", get("continue"), answered(502, 0), "ok", false},
		{"chat integration", map[string]any{"integration": "chat", "path": "/"}, nil, "fail", false},
		{"unknown integration", map[string]any{"integration": "nobody", "path": "/"}, nil, "fail", false},
		{"get with body", map[string]any{"integration": "api", "path": "/", "body": "x"}, nil, "fail", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fake{next: tc.next}
			m := &memClaim{}
			res, err := Request{}.Run(t.Context(), env(f, tc.in), m.claim())
			var got string
			_, fail := errors.AsType[*steps.FailError](err)
			re, retry := errors.AsType[*steps.RetryError](err)
			switch {
			case err == nil:
				got = "ok"
				if res.Outputs["ok"] != false {
					t.Errorf("outputs %v", res.Outputs)
				}
			case fail:
				got = "fail"
			case retry:
				got = "retry"
				if _, ok := errors.AsType[*forge.RateLimitError](re); ok {
					got = "rate"
				}
			}
			if got != tc.want {
				t.Errorf("got %s (%v), want %s", got, err, tc.want)
			}
			var st struct {
				Pending bool `json:"pending"`
			}
			_ = json.Unmarshal(m.raw, &st)
			if st.Pending != tc.pending {
				t.Errorf("pending = %v, want %v", st.Pending, tc.pending)
			}
		})
	}
}

func TestRequestDryRun(t *testing.T) {
	f := &fake{}
	e := env(f, post())
	e.Run.DryRun = true
	e.Integrations = steps.ReadOnlyIntegrations(f)
	res, err := Request{}.Run(t.Context(), e, (&memClaim{}).claim())
	if err != nil || len(f.calls) != 0 || res.Preview == nil || res.Preview.Title != "POST api /alerts?token=..." {
		t.Fatalf("dry run: %v, %d calls, %+v", err, len(f.calls), res.Preview)
	}
}

func TestBodyOutput(t *testing.T) {
	big := strings.Repeat("x", MaxBodyOutput-1) + "é"
	for _, tc := range []struct {
		name string
		resp steps.HTTPResponse
		want any
		note bool
	}{
		{"json", steps.HTTPResponse{Body: []byte(`{"a":1}`), JSON: map[string]any{"a": 1.0}}, map[string]any{"a": 1.0}, false},
		{"text", steps.HTTPResponse{Body: []byte("<html>")}, "<html>", false},
		{"empty", steps.HTTPResponse{}, "", false},
		{"too large", steps.HTTPResponse{Body: []byte(big), JSON: big}, big[:MaxBodyOutput-1], true},
		{"not text", steps.HTTPResponse{Body: []byte{0xff, 0xfe, 0}}, "", true},
	} {
		if b, note := bodyOutput(tc.resp); !reflect.DeepEqual(b, tc.want) || (note != "") != tc.note {
			t.Errorf("%s: %.40v, note %q", tc.name, b, note)
		}
	}
}

// Without a body output, steps that read it would be skipped. The second
// round replays from the claim.
func TestBodyIsSetForAnyAnswer(t *testing.T) {
	for _, body := range []string{"", "<h1>Bad gateway</h1>"} {
		f := &fake{next: func() (steps.HTTPResponse, error) {
			return steps.HTTPResponse{Status: 502, Body: []byte(body)}, &steps.IntegrationError{Outcome: steps.Answered, Status: 502, Msg: "api answered"}
		}}
		m := &memClaim{}
		in := map[string]any{"integration": "api", "path": "/", "on_error_status": "continue"}
		for range 2 {
			res, err := Request{}.Run(t.Context(), env(f, in), m.claim())
			if got, ok := res.Outputs["body"]; err != nil || !ok || got != body || res.Outputs["ok"] != false {
				t.Errorf("%q: %v, %v", body, err, res.Outputs)
			}
		}
		if len(f.calls) != 1 {
			t.Errorf("%d calls", len(f.calls))
		}
	}
}

func TestCheckInputs(t *testing.T) {
	for _, tc := range []struct {
		with map[string]any
		want string
	}{
		{map[string]any{}, ""},
		{map[string]any{"path": "/health"}, ""},
		{map[string]any{"path": "{{ steps.a.output.path }}?x"}, ""},
		{map[string]any{"path": "health"}, "path"},
		{map[string]any{"path": "/health?verbose=1"}, "path"},
		{map[string]any{"path": "/a#b"}, "path"},
		{map[string]any{"path": "/a b"}, "path"},
		{map[string]any{"path": `/a\b`}, "path"},
		{map[string]any{"path": "/a", "body": map[string]any{}}, "body"},
		{map[string]any{"method": "HEAD", "body": "x"}, "body"},
		{map[string]any{"method": "POST", "body": "x"}, ""},
		{map[string]any{"headers": map[string]any{"X-Api-Version": "2", "Accept": "text/csv", "X-Tokenizer": "a"}}, ""},
		{map[string]any{"headers": map[string]any{"X Tenant": "a"}}, "headers"},
		{map[string]any{"headers": map[string]any{"x-tenant": "a", "X-Tenant": "b"}}, "headers"},
		{map[string]any{"headers": map[string]any{"Authorization": "Bearer x"}}, "headers"},
		{map[string]any{"headers": map[string]any{"X-Api-Key": "x"}}, "headers"},
		{map[string]any{"headers": map[string]any{"PRIVATE-TOKEN": "x"}}, "headers"},
		{map[string]any{"headers": map[string]any{"X-AuthToken": "x"}}, "headers"},
		{map[string]any{"headers": map[string]any{"X-ClientSecret": "x"}}, "headers"},
		{map[string]any{"headers": map[string]any{"Ocp-Apim-Subscription-Key": "x"}}, "headers"},
	} {
		ps := Request{}.CheckInputs(tc.with)
		if (tc.want == "") != (len(ps) == 0) || (tc.want != "" && ps[0].Input != tc.want) {
			t.Errorf("%v: %v, want %q", tc.with, ps, tc.want)
		}
	}
}

func TestRequestHeaders(t *testing.T) {
	f := &fake{}
	in := post()
	in["headers"] = map[string]any{"X-Tenant": "acme-value", "X-Page": float64(2)}
	e := env(f, in)
	e.Run.DryRun = true
	res, err := Request{}.Run(t.Context(), e, (&memClaim{}).claim())
	if err != nil {
		t.Fatal(err)
	}
	notes := strings.Join(res.Preview.Notes, " ")
	if !strings.Contains(notes, "X-Page, X-Tenant") || strings.Contains(notes, "acme-value") || len(f.calls) != 0 {
		t.Errorf("dry run: notes %q, %d calls", notes, len(f.calls))
	}
	e.Run.DryRun = false
	if _, err := (Request{}).Run(t.Context(), e, (&memClaim{}).claim()); err != nil {
		t.Fatal(err)
	}
	if want := map[string]string{"X-Tenant": "acme-value", "X-Page": "2"}; len(f.calls) != 1 || !reflect.DeepEqual(f.calls[0].Headers, want) {
		t.Errorf("calls %+v", f.calls)
	}
	in["headers"] = map[string]any{"X-Api-Key": "x"}
	_, err = Request{}.Run(t.Context(), env(f, in), (&memClaim{}).claim())
	if _, ok := errors.AsType[*steps.FailError](err); !ok || len(f.calls) != 1 {
		t.Errorf("a credential header: %v, %d calls", err, len(f.calls))
	}
}
