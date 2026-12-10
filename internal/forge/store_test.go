package forge

import (
	"bytes"
	"errors"
	"testing"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/store"
)

func newStore(t *testing.T) (*Store, *store.DB) {
	t.Helper()
	db, err := store.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	box, err := store.NewSecretBox(bytes.Repeat([]byte{7}, store.SecretKeyLen))
	if err != nil {
		t.Fatal(err)
	}
	return NewStore(db, box), db
}

func TestConnectionLifecycle(t *testing.T) {
	s, db := newStore(t)
	ctx := t.Context()
	key := []byte("-----BEGIN RSA PRIVATE KEY-----\nsecret\n-----END RSA PRIVATE KEY-----\n")
	c, err := s.CreateConnection(ctx, ConnectionInput{Name: "gh", Kind: KindGitHub, BaseURL: "https://api.github.com", AppID: "42", PrivateKey: key})
	if err != nil {
		t.Fatal(err)
	}
	if !c.HasPrivateKey || c.AppID != "42" || c.Kind != KindGitHub || len(c.Installations) != 0 {
		t.Fatalf("created = %+v", c)
	}
	var sealed string
	if err := db.QueryRowContext(ctx, `SELECT private_key FROM connections WHERE id = ?`, c.ID).Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains([]byte(sealed), []byte("secret")) {
		t.Fatal("private key stored in clear")
	}
	if got, err := s.privateKey(ctx, c.ID); err != nil || !bytes.Equal(got, key) {
		t.Fatalf("privateKey = %q, %v", got, err)
	}

	if _, err := s.CreateConnection(ctx, ConnectionInput{Name: "gh", Kind: KindGitHub}); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("duplicate name: %v", err)
	}

	// A sealed key copied into another row must not open there.
	other, err := s.CreateConnection(ctx, ConnectionInput{Name: "other", Kind: KindGitHub, BaseURL: "https://api.github.com"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE connections SET private_key = ? WHERE id = ?`, sealed, other.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.privateKey(ctx, other.ID); !errors.Is(err, store.ErrUnseal) {
		t.Fatalf("copied key opened: %v", err)
	}

	if err := s.SetInstallations(ctx, c.ID, map[string]int64{"acme": 9}); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetConnection(ctx, c.ID)
	if err != nil || got.Installations["acme"] != 9 || !got.UpdatedAt.Equal(c.UpdatedAt) {
		t.Fatalf("after SetInstallations = %+v, %v", got, err)
	}

	s.now = func() time.Time { return time.Now().Add(time.Hour) }
	name, app := "renamed", "43"
	upd, err := s.UpdateConnection(ctx, c.ID, ConnectionPatch{Name: &name, AppID: &app})
	if err != nil || upd.Name != "renamed" || upd.AppID != "43" || len(upd.Installations) != 0 || !upd.UpdatedAt.After(c.UpdatedAt) {
		t.Fatalf("update = %+v, %v (a new App id must drop the installations)", upd, err)
	}
	if k, _ := s.privateKey(ctx, c.ID); !bytes.Equal(k, key) {
		t.Fatal("update without a key changed the key")
	}
	if _, err := s.UpdateConnection(ctx, "c_missing", ConnectionPatch{Name: &name}); !errors.Is(err, ErrConnectionNotFound) {
		t.Fatalf("update missing: %v", err)
	}
	if list, err := s.ListConnections(ctx); err != nil || len(list) != 2 {
		t.Fatalf("list = %+v, %v", list, err)
	}

	r, err := s.CreateRepository(ctx, Repository{ConnectionID: c.ID, Repo: Repo{"acme", "widgets"}, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteConnection(ctx, c.ID); !errors.Is(err, ErrInUse) {
		t.Fatalf("delete with repositories: %v", err)
	}
	if err := s.DeleteRepository(ctx, r.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteConnection(ctx, c.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteConnection(ctx, c.ID); !errors.Is(err, ErrConnectionNotFound) {
		t.Fatalf("second delete: %v", err)
	}
}

func TestRepositoryLifecycle(t *testing.T) {
	s, db := newStore(t)
	ctx := t.Context()
	c, err := s.CreateConnection(ctx, ConnectionInput{Name: "gh", Kind: KindGitHub, BaseURL: "https://api.github.com"})
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name string
		in   Repository
		want error
	}{
		{"unknown connection", Repository{ConnectionID: "c_x", Repo: Repo{"a", "b"}}, ErrConnectionNotFound},
		{"unknown endpoint", Repository{ConnectionID: c.ID, Repo: Repo{"a", "b"}, LLMEndpointID: "l_x"}, ErrUnknownLLMEndpoint},
	}
	for _, tt := range tests {
		if _, err := s.CreateRepository(ctx, tt.in); !errors.Is(err, tt.want) {
			t.Errorf("%s: err = %v, want %v", tt.name, err, tt.want)
		}
	}
	if _, err := s.CreateRepository(ctx, Repository{ConnectionID: c.ID, Repo: Repo{"a", ".."}}); err == nil {
		t.Error("invalid repository name accepted")
	}

	r, err := s.CreateRepository(ctx, Repository{ConnectionID: c.ID, Repo: Repo{"acme", "widgets"}, Enabled: true,
		PollInterval: 2 * time.Minute, Reproduce: true, TestCommand: "go test ./..."})
	if err != nil {
		t.Fatal(err)
	}
	if r.PollInterval != 2*time.Minute || !r.Reproduce || r.TestCommand != "go test ./..." || !r.LastPolledAt.IsZero() {
		t.Fatalf("created = %+v", r)
	}
	if _, err := s.CreateRepository(ctx, Repository{ConnectionID: c.ID, Repo: Repo{"acme", "widgets"}}); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("duplicate: %v", err)
	}
	if _, err := s.CreateRepository(ctx, Repository{ConnectionID: c.ID, Repo: Repo{"acme", "zeta"}, Enabled: true}); err != nil {
		t.Fatal(err)
	}

	if _, err := db.ExecContext(ctx, `INSERT INTO llm_endpoints (id, name, base_url, default_model, created_at, updated_at)
		VALUES ('l_1', 'e', 'http://x/v1', 'm', 0, 0)`); err != nil {
		t.Fatal(err)
	}
	off, zero, ep, node := false, time.Duration(0), "l_1", "n1"
	upd, err := s.UpdateRepository(ctx, r.ID, RepositoryPatch{Enabled: &off, PollInterval: &zero, LLMEndpointID: &ep, PlacementNode: &node})
	if err != nil || upd.Enabled || upd.PollInterval != 0 || upd.LLMEndpointID != "l_1" || upd.PlacementNode != "n1" || !upd.Reproduce {
		t.Fatalf("update = %+v, %v", upd, err)
	}
	bad := "l_missing"
	if _, err := s.UpdateRepository(ctx, r.ID, RepositoryPatch{LLMEndpointID: &bad}); !errors.Is(err, ErrUnknownLLMEndpoint) {
		t.Fatalf("unknown endpoint: %v", err)
	}
	none := ""
	if upd, err = s.UpdateRepository(ctx, r.ID, RepositoryPatch{LLMEndpointID: &none}); err != nil || upd.LLMEndpointID != "" {
		t.Fatalf("clear endpoint = %+v, %v", upd, err)
	}

	all, _ := s.ListRepositories(ctx, RepositoryFilter{})
	enabled, _ := s.ListRepositories(ctx, RepositoryFilter{EnabledOnly: true})
	if len(all) != 2 || len(enabled) != 1 || enabled[0].Repo.Name != "zeta" {
		t.Fatalf("all = %d, enabled = %+v", len(all), enabled)
	}
	if err := s.DeleteRepository(ctx, r.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetRepository(ctx, r.ID); !errors.Is(err, ErrRepositoryNotFound) {
		t.Fatalf("get deleted: %v", err)
	}
}

func TestAppSlugPersistence(t *testing.T) {
	s, _ := newStore(t)
	ctx := t.Context()
	c, err := s.CreateConnection(ctx, ConnectionInput{Name: "gh", Kind: KindGitHub, BaseURL: "https://api.github.com", AppID: "42"})
	if err != nil {
		t.Fatal(err)
	}
	if c.AppSlug != "" {
		t.Fatalf("new connection has slug %q", c.AppSlug)
	}
	if err := s.SetAppSlug(ctx, c.ID, "oak"); err != nil {
		t.Fatal(err)
	}
	got, _ := s.GetConnection(ctx, c.ID)
	if got.AppSlug != "oak" || !got.UpdatedAt.Equal(c.UpdatedAt) {
		t.Fatalf("after SetAppSlug: slug %q, updated_at moved %v", got.AppSlug, !got.UpdatedAt.Equal(c.UpdatedAt))
	}
	if err := s.SetAppSlug(ctx, "c_missing", "x"); !errors.Is(err, ErrConnectionNotFound) {
		t.Fatalf("unknown connection: %v", err)
	}

	// Renaming keeps the slug; pointing at another App or host drops it,
	// because it belonged to the old one.
	name := "renamed"
	if got, _ = s.UpdateConnection(ctx, c.ID, ConnectionPatch{Name: &name}); got.AppSlug != "oak" {
		t.Fatalf("rename dropped the slug: %q", got.AppSlug)
	}
	app := "43"
	if got, _ = s.UpdateConnection(ctx, c.ID, ConnectionPatch{AppID: &app}); got.AppSlug != "" {
		t.Fatalf("new App id kept the slug %q", got.AppSlug)
	}
}

// A connection's last self-check survives a restart and turns stale when
// the address, App id or key it was made with change.
func TestConnectionVerificationPersistence(t *testing.T) {
	s, _ := newStore(t)
	ctx := t.Context()
	c, err := s.CreateConnection(ctx, ConnectionInput{Name: "gh", Kind: KindGitHub, BaseURL: "https://api.github.com", AppID: "42", PrivateKey: []byte("k1")})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, err := s.LastVerification(ctx, c.ID); ok || err != nil {
		t.Fatalf("before any check: ok = %v, err = %v", ok, err)
	}
	checks := []Check{{ID: CheckCredentials, OK: true, Message: "fine"}, {ID: CheckPermissions, Message: "missing", Hint: "add it"}}
	record := func() {
		t.Helper()
		cur, err := s.GetConnection(ctx, c.ID)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.RecordVerification(ctx, cur, checks); err != nil {
			t.Fatal(err)
		}
	}
	record()
	v, ok, err := s.LastVerification(ctx, c.ID)
	if err != nil || !ok || !v.Current || v.At.IsZero() || len(v.Checks) != 2 || v.Checks[1].Hint != "add it" {
		t.Fatalf("stored = %+v, ok = %v, err = %v", v, ok, err)
	}
	name := "renamed"
	if _, err := s.UpdateConnection(ctx, c.ID, ConnectionPatch{Name: &name}); err != nil {
		t.Fatal(err)
	}
	if v, _, _ := s.LastVerification(ctx, c.ID); !v.Current {
		t.Fatal("a rename made the result stale")
	}
	base, app := "https://ghe.example/api/v3", "43"
	for _, p := range []ConnectionPatch{{BaseURL: &base}, {AppID: &app}, {PrivateKey: []byte("k2")}} {
		record()
		if _, err := s.UpdateConnection(ctx, c.ID, p); err != nil {
			t.Fatal(err)
		}
		if v, ok, _ := s.LastVerification(ctx, c.ID); !ok || v.Current {
			t.Fatalf("after %+v: ok = %v, current = %v", p, ok, v.Current)
		}
	}
	if _, _, err := s.LastVerification(ctx, "c_missing"); !errors.Is(err, ErrConnectionNotFound) {
		t.Fatalf("unknown connection: %v", err)
	}
}
