package forge

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
)

// tokenDriver is a driver with no optional interfaces.
type tokenDriver struct{ kind Kind }

func (d tokenDriver) Platform() Platform              { return Platform{Kind: d.kind, Name: string(d.kind)} }
func (tokenDriver) Validate(Connection, []byte) error { return nil }
func (tokenDriver) New(Connection, []byte, Settings) (Forge, error) {
	return nil, errors.New("not built in this test")
}

// appDriver has all three optional interfaces.
type appDriver struct{ tokenDriver }

func (appDriver) RegistrationURL(string, RegistrationInput) (string, error) { return "", nil }
func (appDriver) StartRegistration(string, RegistrationInput, string, string) (RegistrationForm, error) {
	return RegistrationForm{}, nil
}
func (appDriver) CompleteRegistration(context.Context, *http.Client, string, string) (Registered, error) {
	return Registered{}, nil
}
func (appDriver) InstallURL(c Connection) string { return "https://install/" + c.ID }
func (appDriver) Accounts(Connection) []string   { return []string{"acme"} }
func (appDriver) SetupText() SetupText           { return SetupText{InstallLabel: "Install"} }
func (appDriver) Hint(error) string              { return "hint" }

func TestFactoryDiscoversOptionalInterfaces(t *testing.T) {
	f := NewFactory(nil, nil, nil, appDriver{tokenDriver{"zapp"}}, tokenDriver{"atoken"})
	ps := f.Platforms()
	if len(ps) != 2 || ps[0].Kind != "atoken" || ps[1].Kind != "zapp" {
		t.Fatalf("platforms = %+v, want sorted by kind", ps)
	}
	if p, ok := f.Platform("zapp"); !ok || p.Name != "zapp" {
		t.Fatalf("Platform(zapp) = %+v, %v", p, ok)
	}
	if _, ok := f.Platform("nope"); ok || f.HasKind("nope") {
		t.Fatal("an unknown kind has a platform")
	}
	if _, ok := f.Registrar("zapp"); !ok {
		t.Fatal("the registrar is not found")
	}
	if _, ok := f.Registrar("atoken"); ok {
		t.Fatal("a driver without a registrar has one")
	}
	if g, ok := f.Guide("zapp"); !ok || g.Hint(nil) != "hint" {
		t.Fatal("the guide is not found")
	}
	if _, ok := f.Guide("atoken"); ok {
		t.Fatal("a driver without a guide has one")
	}
	app, tok := Connection{ID: "c1", Kind: "zapp"}, Connection{ID: "c2", Kind: "atoken"}
	if f.InstallURL(app) != "https://install/c1" || f.InstallURL(tok) != "" {
		t.Fatalf("install urls = %q, %q", f.InstallURL(app), f.InstallURL(tok))
	}
	if a := f.Accounts(tok); a == nil || len(a) != 0 {
		t.Fatalf("accounts without an installer = %#v, want an empty list", a)
	}
	if a := f.Accounts(app); len(a) != 1 || a[0] != "acme" {
		t.Fatalf("accounts = %v", a)
	}
	if err := f.Validate(Connection{Kind: "nope"}, nil); !errors.Is(err, ErrUnknownKind) {
		t.Fatalf("Validate of an unknown kind = %v", err)
	}
}

func TestFactoryRefusesDuplicateKinds(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("two drivers of one kind were accepted")
		}
	}()
	NewFactory(nil, nil, nil, tokenDriver{"x"}, appDriver{tokenDriver{"x"}})
}

// The Forge a Factory builds writes its state through Settings.UpdateState
// without moving updated_at, so the cached Forge survives the write.
func TestFactoryStateWritesKeepTheForge(t *testing.T) {
	s, _ := newStore(t)
	ctx := t.Context()
	var got Settings
	d := settingsDriver{tokenDriver: tokenDriver{"k"}, got: &got}
	f := NewFactory(s, nil, nil, d)
	c, err := s.CreateConnection(ctx, ConnectionInput{Name: "c", Kind: "k", BaseURL: "https://x", Secret: []byte("s")})
	if err != nil {
		t.Fatal(err)
	}
	first, err := f.ForConnection(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := got.UpdateState(ctx, func(json.RawMessage) (json.RawMessage, error) { return json.RawMessage(`{"a":1}`), nil }); err != nil {
		t.Fatal(err)
	}
	again, err := f.ForConnection(ctx, c.ID)
	if err != nil || again != first {
		t.Fatalf("the Forge was rebuilt after a state write: %v", err)
	}
	if cur, _ := s.GetConnection(ctx, c.ID); string(cur.State) != `{"a":1}` {
		t.Fatalf("state = %s", cur.State)
	}
}

type settingsDriver struct {
	tokenDriver
	got *Settings
}

type stubForge struct{ Forge }

func (d settingsDriver) New(_ Connection, _ []byte, s Settings) (Forge, error) {
	*d.got = s
	return &stubForge{}, nil
}
