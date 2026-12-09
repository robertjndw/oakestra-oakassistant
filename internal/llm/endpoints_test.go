package llm_test

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/llm"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
)

func newStore(t *testing.T) (*llm.EndpointStore, *store.DB) {
	t.Helper()
	db, err := store.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	box, err := store.NewSecretBox(bytes.Repeat([]byte{3}, store.SecretKeyLen))
	if err != nil {
		t.Fatal(err)
	}
	return llm.NewEndpointStore(db, box), db
}

func mustCreate(t *testing.T, s *llm.EndpointStore, in llm.EndpointInput) llm.Endpoint {
	t.Helper()
	e, err := s.Create(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func TestEndpointSealRoundTrip(t *testing.T) {
	s, db := newStore(t)
	ctx := t.Context()
	e := mustCreate(t, s, llm.EndpointInput{Name: "a", BaseURL: "http://x/v1", APIKey: "sk-topsecret", DefaultModel: "m"})
	if !e.HasAPIKey {
		t.Fatal("HasAPIKey = false")
	}
	var sealed string
	if err := db.QueryRowContext(ctx, `SELECT api_key FROM llm_endpoints WHERE id = ?`, e.ID).Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	if sealed == "" || strings.Contains(sealed, "topsecret") {
		t.Fatalf("stored key is not sealed: %q", sealed)
	}
	r, err := s.Resolve(ctx, e.ID, "", "")
	if err != nil || r.Config.APIKey != "sk-topsecret" {
		t.Fatalf("Resolve = %+v, %v", r, err)
	}

	// A sealed value copied to another row must not open there.
	other := mustCreate(t, s, llm.EndpointInput{Name: "b", BaseURL: "http://y/v1", DefaultModel: "m"})
	if _, err := db.ExecContext(ctx, `UPDATE llm_endpoints SET api_key = ? WHERE id = ?`, sealed, other.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Resolve(ctx, other.ID, "", ""); !errors.Is(err, store.ErrUnseal) {
		t.Fatalf("copied key opened: %v", err)
	}

	// An empty key clears it.
	empty := ""
	e, err = s.Update(ctx, e.ID, llm.EndpointPatch{APIKey: &empty})
	if err != nil || e.HasAPIKey {
		t.Fatalf("clear key = %+v, %v", e, err)
	}
}

func TestEndpointSingleDefault(t *testing.T) {
	s, _ := newStore(t)
	ctx := t.Context()
	a := mustCreate(t, s, llm.EndpointInput{Name: "a", BaseURL: "http://a/v1", DefaultModel: "m"})
	if !a.IsDefault {
		t.Fatal("first endpoint is not the default")
	}
	b := mustCreate(t, s, llm.EndpointInput{Name: "b", BaseURL: "http://b/v1", DefaultModel: "m"})
	if b.IsDefault {
		t.Fatal("second endpoint took the default")
	}
	c := mustCreate(t, s, llm.EndpointInput{Name: "c", BaseURL: "http://c/v1", DefaultModel: "m", MakeDefault: true})
	if !c.IsDefault {
		t.Fatal("MakeDefault ignored")
	}
	if _, err := s.Update(ctx, b.ID, llm.EndpointPatch{MakeDefault: true}); err != nil {
		t.Fatal(err)
	}
	all, err := s.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var defaults []string
	for _, e := range all {
		if e.IsDefault {
			defaults = append(defaults, e.Name)
		}
	}
	if len(defaults) != 1 || defaults[0] != "b" {
		t.Fatalf("defaults = %v, want [b]", defaults)
	}

	// Deleting the default promotes another one.
	if err := s.Delete(ctx, b.ID); err != nil {
		t.Fatal(err)
	}
	d, err := s.Default(ctx)
	if err != nil || d.Name != "a" {
		t.Fatalf("Default after delete = %+v, %v", d, err)
	}
}

func TestEndpointErrors(t *testing.T) {
	s, db := newStore(t)
	ctx := t.Context()
	a := mustCreate(t, s, llm.EndpointInput{Name: "a", BaseURL: "http://a/v1", DefaultModel: "m"})
	if _, err := s.Create(ctx, llm.EndpointInput{Name: "a", BaseURL: "http://z/v1", DefaultModel: "m"}); !errors.Is(err, llm.ErrEndpointExists) {
		t.Fatalf("duplicate name: %v", err)
	}
	if _, err := s.Get(ctx, "l_missing"); !errors.Is(err, llm.ErrEndpointNotFound) {
		t.Fatalf("Get missing: %v", err)
	}
	if err := s.Delete(ctx, "l_missing"); !errors.Is(err, llm.ErrEndpointNotFound) {
		t.Fatalf("Delete missing: %v", err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO connections (id, name, kind, base_url, created_at, updated_at) VALUES ('c1','c','github','u',0,0)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO repositories (id, connection_id, owner, name, llm_endpoint_id, created_at, updated_at) VALUES ('r1','c1','o','n',?,0,0)`, a.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(ctx, a.ID); !errors.Is(err, llm.ErrEndpointInUse) {
		t.Fatalf("Delete in use: %v", err)
	}
}

func TestResolve(t *testing.T) {
	s, _ := newStore(t)
	ctx := t.Context()
	if _, err := s.Resolve(ctx, "", "", "pr_review"); !errors.Is(err, llm.ErrNoEndpoint) {
		t.Fatalf("empty store: %v", err)
	}
	def := mustCreate(t, s, llm.EndpointInput{Name: "def", BaseURL: "http://def/v1", APIKey: "k1", DefaultModel: "base",
		FeatureModels: map[string]string{"pr_review": "big"}})
	other := mustCreate(t, s, llm.EndpointInput{Name: "other", BaseURL: "http://other/v1", DefaultModel: "small"})

	tests := []struct {
		name                     string
		endpoint, override, feat string
		wantEndpoint, wantModel  string
		wantErr                  error
	}{
		{"default endpoint, default model", "", "", "issue_triage", def.ID, "base", nil},
		{"feature model", "", "", "pr_review", def.ID, "big", nil},
		{"override beats feature model", "", "custom", "pr_review", def.ID, "custom", nil},
		{"named endpoint", other.ID, "", "pr_review", other.ID, "small", nil},
		{"unknown endpoint", "l_nope", "", "pr_review", "", "", llm.ErrNoEndpoint},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r, err := s.Resolve(ctx, tc.endpoint, tc.override, tc.feat)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			}
			if err != nil {
				return
			}
			if r.EndpointID != tc.wantEndpoint || r.Model != tc.wantModel || r.Config.Model != tc.wantModel {
				t.Fatalf("Resolve = %+v", r)
			}
		})
	}
	r, _ := s.Resolve(ctx, "", "", "x")
	if r.Config.BaseURL != "http://def/v1" || r.Config.APIKey != "k1" {
		t.Fatalf("config = %+v", r.Config)
	}
}
