package blocks

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/integrations"
	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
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
