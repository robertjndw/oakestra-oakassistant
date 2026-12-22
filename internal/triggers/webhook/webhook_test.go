package webhook

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/triggers"
)

const secret = "a-shared-secret-of-enough-length"

type fakeHost struct {
	mu      sync.Mutex
	hooks   map[string]triggers.Hook
	starts  []triggers.Start
	scopes  map[string]bool
	capped  bool
	lookups int
}

func (f *fakeHost) Start(_ context.Context, s triggers.Start) (triggers.Started, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.capped {
		return triggers.Started{}, &triggers.CappedError{Reason: "capped", RetryAfter: 30 * time.Second}
	}
	f.starts = append(f.starts, s)
	if f.scopes[s.Scope] {
		return triggers.Started{Status: triggers.StatusExists, RunID: "u_1"}, nil
	}
	f.scopes[s.Scope] = true
	return triggers.Started{Status: triggers.StatusStarted, RunID: "u_1"}, nil
}

func (f *fakeHost) Hook(_ context.Context, id string) (triggers.Hook, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lookups++
	h, ok := f.hooks[id]
	if !ok {
		return triggers.Hook{}, triggers.ErrNotFound
	}
	return h, nil
}

func (f *fakeHost) Due(context.Context, string, time.Time) ([]triggers.Due, error) { return nil, nil }

func newServer(t *testing.T) (*fakeHost, *Handler, *httptest.Server) {
	t.Helper()
	host := &fakeHost{scopes: map[string]bool{}, hooks: map[string]triggers.Hook{
		"wh_known0001": {ID: "wh_known0001", WorkflowID: "w_1", TriggerKey: "alerts", Event: Event, Secret: []byte(secret)},
	}}
	h := NewHandler(host, nil, nil)
	mux := http.NewServeMux()
	mux.Handle(PathPrefix+"{id}", h)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return host, h, srv
}

func call(t *testing.T, srv *httptest.Server, id, body string, header map[string]string) (status int, respBody string, respHeader http.Header) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, srv.URL+PathPrefix+id, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range header {
		req.Header.Set(k, v)
	}
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b), resp.Header
}

func sign(body string) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(body))
	return "sha256=" + hex.EncodeToString(m.Sum(nil))
}

func TestWebhookAuthentication(t *testing.T) {
	host, _, srv := newServer(t)
	body := `{"alert":"disk full","n":3}`
	for _, tc := range []struct {
		name   string
		id     string
		header map[string]string
		status int
	}{
		{"bearer", "wh_known0001", map[string]string{"Authorization": "Bearer " + secret}, http.StatusAccepted},
		{"signature", "wh_known0001", map[string]string{"X-Hub-Signature-256": sign(body)}, http.StatusAccepted},
		{"wrong bearer", "wh_known0001", map[string]string{"Authorization": "Bearer nope"}, http.StatusUnauthorized},
		{"wrong signature", "wh_known0001", map[string]string{"X-Hub-Signature-256": sign(body + " ")}, http.StatusUnauthorized},
		{"bearer with a signature header", "wh_known0001", map[string]string{"Authorization": "Bearer " + secret, "X-Hub-Signature-256": "sha256=00"}, http.StatusUnauthorized},
		{"no credential", "wh_known0001", nil, http.StatusUnauthorized},
		{"unknown address", "wh_unknown01", map[string]string{"Authorization": "Bearer " + secret}, http.StatusNotFound},
		{"malformed address", "x", map[string]string{"Authorization": "Bearer " + secret}, http.StatusNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status, _, _ := call(t, srv, tc.id, body, tc.header)
			if status != tc.status {
				t.Errorf("status = %d, want %d", status, tc.status)
			}
		})
	}
	if len(host.starts) != 2 {
		t.Fatalf("%d starts, want 2", len(host.starts))
	}
	s := host.starts[0]
	if s.WorkflowID != "w_1" || s.TriggerKey != "alerts" || !s.Automatic || s.Event != Event {
		t.Errorf("start = %+v", s)
	}
	b, _ := s.Fields["body"].(map[string]any)
	if b["alert"] != "disk full" || s.Fields["received_at"] == "" {
		t.Errorf("fields = %v", s.Fields)
	}
	// Unknown, disabled and secret-less addresses answer alike, whatever
	// the credential.
	_, a, _ := call(t, srv, "wh_unknown01", body, nil)
	_, b2, _ := call(t, srv, "wh_unknown02", body, map[string]string{"Authorization": "Bearer " + secret})
	if a != b2 {
		t.Errorf("404 bodies differ: %q and %q", a, b2)
	}
}

func TestWebhookDeliveryDedupe(t *testing.T) {
	host, _, srv := newServer(t)
	auth := map[string]string{"Authorization": "Bearer " + secret, "X-GitHub-Delivery": "abc-123"}
	for range 2 {
		if status, _, _ := call(t, srv, "wh_known0001", `{}`, auth); status != http.StatusAccepted {
			t.Fatalf("status = %d", status)
		}
	}
	if len(host.starts) != 2 || host.starts[0].Scope != host.starts[1].Scope || !strings.HasPrefix(host.starts[0].Scope, "delivery:") {
		t.Fatalf("scopes = %+v", host.starts)
	}
	if strings.Contains(host.starts[0].Scope, "abc-123") || host.starts[0].Fields["delivery"] != "abc-123" {
		t.Errorf("scope %q, delivery %v", host.starts[0].Scope, host.starts[0].Fields["delivery"])
	}
	// Without a delivery id every call is its own.
	for range 2 {
		call(t, srv, "wh_known0001", `{}`, map[string]string{"Authorization": "Bearer " + secret})
	}
	if host.starts[2].Scope == host.starts[3].Scope {
		t.Error("two calls without a delivery id share a scope")
	}
	// A long delivery id is cut before it is kept.
	call(t, srv, "wh_known0001", `{}`, map[string]string{"Authorization": "Bearer " + secret, "Idempotency-Key": strings.Repeat("k", 5000)})
	if d, _ := host.starts[4].Fields["delivery"].(string); len(d) != maxDeliveryID {
		t.Errorf("delivery kept with %d bytes", len(d))
	}
}

func TestWebhookLimits(t *testing.T) {
	host, h, srv := newServer(t)
	auth := map[string]string{"Authorization": "Bearer " + secret}
	if status, _, _ := call(t, srv, "wh_known0001", `{"x":"`+strings.Repeat("a", MaxBody)+`"}`, auth); status != http.StatusRequestEntityTooLarge {
		t.Errorf("large body = %d", status)
	}
	deep := strings.Repeat("[", MaxDepth+1) + strings.Repeat("]", MaxDepth+1)
	if status, _, _ := call(t, srv, "wh_known0001", deep, auth); status != http.StatusBadRequest {
		t.Errorf("deep body = %d", status)
	}
	if status, _, _ := call(t, srv, "wh_known0001", `{"x":`, auth); status != http.StatusBadRequest {
		t.Errorf("broken body = %d", status)
	}
	host.capped = true
	status, _, hd := call(t, srv, "wh_known0001", `{}`, auth)
	if status != http.StatusTooManyRequests || hd.Get("Retry-After") != "30" {
		t.Errorf("capped = %d, Retry-After %q", status, hd.Get("Retry-After"))
	}
	host.capped = false
	// The per-address bucket runs dry before the database is asked.
	lookups := host.lookups
	limited := 0
	for range PerIDBurst + 5 {
		status, _, hd := call(t, srv, "wh_spam00001", `{}`, auth)
		if status == http.StatusTooManyRequests {
			limited++
			if hd.Get("Retry-After") == "" {
				t.Error("429 without Retry-After")
			}
		}
	}
	if limited == 0 || host.lookups-lookups > PerIDBurst {
		t.Errorf("%d calls limited, %d lookups", limited, host.lookups-lookups)
	}
	// The remembered addresses stay bounded.
	h.mu.Lock()
	for i := range maxTracked + 10 {
		h.perID[strings.Repeat("x", 8)+string(rune('a'+i%26))+time.Duration(i).String()] = newBucket(PerIDRate, PerIDBurst, time.Now().Add(-time.Hour))
	}
	h.mu.Unlock()
	h.allow("wh_newcomer1")
	if n := len(h.perID); n > maxTracked+11 {
		t.Errorf("%d buckets", n)
	}
	h.mu.Lock()
	n := len(h.perID)
	h.mu.Unlock()
	if n > maxTracked {
		t.Errorf("idle buckets were not dropped: %d", n)
	}
}

func TestWebhookOnlyPost(t *testing.T) {
	_, _, srv := newServer(t)
	resp, err := srv.Client().Get(srv.URL + PathPrefix + "wh_known0001")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("GET = %d", resp.StatusCode)
	}
}

func TestManualSample(t *testing.T) {
	f, ps := Webhook{}.Manual(triggers.ManualStart{Body: map[string]any{"a": 1}, Now: time.Unix(0, 0)})
	if len(ps) > 0 || f["delivery"] != "manual" || f["received_at"] != "1970-01-01T00:00:00Z" {
		t.Fatalf("fields = %v, %v", f, ps)
	}
}

// Calls to made-up addresses use up what strangers share, never what a
// webhook that has accepted a call lives on.
func TestWebhookSurvivesAFloodOfUnknownAddresses(t *testing.T) {
	host := &fakeHost{scopes: map[string]bool{}, hooks: map[string]triggers.Hook{
		"wh_known0001": {ID: "wh_known0001", WorkflowID: "w_1", TriggerKey: "alerts", Event: Event, Secret: []byte(secret)},
	}}
	at := time.Unix(1_800_000_000, 0)
	h := NewHandler(host, func() time.Time { return at }, nil)
	post := func(id, token string) int {
		r := httptest.NewRequest(http.MethodPost, PathPrefix+id, strings.NewReader(`{}`))
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	if got := post("wh_known0001", secret); got != http.StatusAccepted {
		t.Fatalf("first call = %d", got)
	}
	limited := 0
	for i := range GlobalBurst + 50 {
		if post("wh_madeup"+strconv.Itoa(1000+i), secret) == http.StatusTooManyRequests {
			limited++
		}
	}
	if limited == 0 {
		t.Error("the flood was never limited")
	}
	if got := post("wh_known0001", secret); got != http.StatusAccepted {
		t.Errorf("known webhook during the flood = %d, want 202", got)
	}
	// Its own limit still holds.
	last := 0
	for range PerIDBurst + 1 {
		last = post("wh_known0001", secret)
	}
	if last != http.StatusTooManyRequests {
		t.Errorf("past its own limit = %d, want 429", last)
	}
}
