package blocks

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/integrations"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps/httpreq"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
)

// TestPermanentErrors: a request the client refuses and an address its guard
// refuses can never go out on a retry; a service that is down can.
func TestPermanentErrors(t *testing.T) {
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	box, err := store.NewSecretBox(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	st := integrations.NewStore(db, box)
	for name, private := range map[string]bool{"guarded": false, "down": true} {
		if _, err := st.Create(t.Context(), integrations.Input{Name: name, Kind: integrations.KindHTTP, BaseURL: "http://127.0.0.1:1", AllowPrivateNetwork: private}); err != nil {
			t.Fatal(err)
		}
	}
	in := Integrations(st, integrations.NewClient(st))
	for _, tc := range []struct {
		name, path string
		want       bool
	}{{"guarded", "/", true}, {"down", "/a?b=1", true}, {"down", "/", false}} {
		_, err := in.Request(t.Context(), tc.name, steps.HTTPRequest{Method: "GET", Path: tc.path})
		ie, ok := errors.AsType[*steps.IntegrationError](err)
		if !ok || ie.Outcome != steps.NotSent || ie.Permanent != tc.want {
			t.Errorf("%s %s: %+v", tc.name, tc.path, err)
		}
	}
}

// TestReservedHeaders: what the client would refuse in a run is refused when
// the workflow is saved.
func TestReservedHeaders(t *testing.T) {
	for _, name := range append([]string{"Authorization", "Cookie"}, integrations.ReservedHeaders...) {
		if httpreq.HeaderProblem(name) == "" {
			t.Errorf("http.request accepts %s, which the client refuses", name)
		}
	}
}

func TestRequestHeadersReachTheService(t *testing.T) {
	var got, agent string
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		got, agent = r.Header.Get("X-Tenant"), r.Header.Get("User-Agent")
	}))
	defer srv.Close()
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	box, err := store.NewSecretBox(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	st := integrations.NewStore(db, box)
	if _, err := st.Create(t.Context(), integrations.Input{Name: "api", Kind: integrations.KindHTTP, BaseURL: srv.URL, AllowPrivateNetwork: true}); err != nil {
		t.Fatal(err)
	}
	_, err = Integrations(st, integrations.NewClient(st)).Request(t.Context(), "api",
		steps.HTTPRequest{Method: "GET", Path: "/", Headers: map[string]string{"X-Tenant": "acme", "User-Agent": "acme-bot"}})
	if err != nil || got != "acme" || agent != "acme-bot" {
		t.Errorf("X-Tenant %q, User-Agent %q, %v", got, agent, err)
	}
}
