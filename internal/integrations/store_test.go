package integrations

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/robertjndw/oakestra-oakassistant/internal/store"
)

func newStore(t *testing.T) (*Store, *store.DB, *store.SecretBox) {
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
	return NewStore(db, box), db, box
}

func mustCreate(t *testing.T, s *Store, in Input) Integration {
	t.Helper()
	it, err := s.Create(t.Context(), in)
	if err != nil {
		t.Fatalf("Create(%v): %v", in, err)
	}
	return it
}

func TestStoreCRUD(t *testing.T) {
	s, db, box := newStore(t)
	ctx := t.Context()

	api := mustCreate(t, s, Input{Name: "Ops-API", Kind: KindHTTP, BaseURL: "HTTPS://API.Example.com/v1/", Auth: AuthBearer, Secret: "tok-123"})
	if api.BaseURL != "https://api.example.com/v1" || !api.HasSecret || api.Auth != AuthBearer || !strings.HasPrefix(api.ID, store.PrefixIntegration+"_") {
		t.Fatalf("created %+v", api)
	}
	chat := mustCreate(t, s, Input{Name: "team-chat", Kind: KindSlack, Secret: "https://hooks.slack.com/services/T0/B0/SECRETPART"})
	if chat.BaseURL != "https://hooks.slack.com" || chat.Auth != AuthNone || !chat.HasSecret {
		t.Fatalf("chat %+v", chat)
	}

	byName, err := s.GetByName(ctx, "ops-api")
	if err != nil || byName.ID != api.ID {
		t.Fatalf("GetByName ignores case: %+v, %v", byName, err)
	}
	if _, err := s.Create(ctx, Input{Name: "OPS-api", Kind: KindHTTP, BaseURL: "https://x.example"}); !errors.Is(err, ErrExists) {
		t.Fatalf("duplicate name in another case: %v", err)
	}
	list, err := s.List(ctx)
	if err != nil || len(list) != 2 {
		t.Fatalf("List: %v, %v", list, err)
	}

	// The secret is sealed and bound to its row.
	var sealed string
	if err := db.QueryRowContext(ctx, `SELECT secret FROM integrations WHERE id = ?`, chat.ID).Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(sealed, "SECRETPART") || !strings.HasPrefix(sealed, "v1:") {
		t.Fatalf("secret stored as %q", sealed)
	}
	if _, err := box.Open(sealed, secretAAD(api.ID)); err == nil {
		t.Fatal("a sealed secret opened under another row's associated data")
	}
	if _, secret, err := s.open(ctx, chat.ID); err != nil || string(secret) != "https://hooks.slack.com/services/T0/B0/SECRETPART" {
		t.Fatalf("open: %q, %v", secret, err)
	}

	if err := s.Delete(ctx, api.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(ctx, api.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get after Delete: %v", err)
	}
	if err := s.Delete(ctx, api.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second Delete: %v", err)
	}
	if _, err := s.Update(ctx, api.ID, Patch{Name: new("x")}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Update of a deleted integration: %v", err)
	}
}

func TestStoreValidation(t *testing.T) {
	s, _, _ := newStore(t)
	ok := Input{Name: "api", Kind: KindHTTP, BaseURL: "https://api.example.com"}
	with := func(f func(*Input)) Input { in := ok; f(&in); return in }
	tests := []struct {
		name  string
		in    Input
		field string
	}{
		{"empty name", with(func(i *Input) { i.Name = "" }), "name"},
		{"name with space", with(func(i *Input) { i.Name = "my api" }), "name"},
		{"name starting with dot", with(func(i *Input) { i.Name = ".api" }), "name"},
		{"name too long", with(func(i *Input) { i.Name = strings.Repeat("a", 101) }), "name"},
		{"unknown kind", with(func(i *Input) { i.Kind = "teams" }), "kind"},
		{"unknown auth", with(func(i *Input) { i.Auth = "oauth" }), "auth"},
		{"no base url", with(func(i *Input) { i.BaseURL = "" }), "base_url"},
		{"ftp", with(func(i *Input) { i.BaseURL = "ftp://x.example" }), "base_url"},
		{"relative", with(func(i *Input) { i.BaseURL = "/v1" }), "base_url"},
		{"userinfo", with(func(i *Input) { i.BaseURL = "https://u:p@x.example" }), "base_url"},
		{"query", with(func(i *Input) { i.BaseURL = "https://x.example/?a=1" }), "base_url"},
		{"empty query", with(func(i *Input) { i.BaseURL = "https://x.example/?" }), "base_url"},
		{"fragment", with(func(i *Input) { i.BaseURL = "https://x.example/#a" }), "base_url"},
		{"dot segment", with(func(i *Input) { i.BaseURL = "https://x.example/a/../b" }), "base_url"},
		{"encoded path", with(func(i *Input) { i.BaseURL = "https://x.example/a%2fb" }), "base_url"},
		{"backslash", with(func(i *Input) { i.BaseURL = `https://x.example\@evil.example` }), "base_url"},
		{"control", with(func(i *Input) { i.BaseURL = "https://x.example/\n" }), "base_url"},
		{"secret without auth", with(func(i *Input) { i.Secret = "zz-secret-1" }), "secret"},
		{"bearer without secret", with(func(i *Input) { i.Auth = AuthBearer }), "secret"},
		{"bearer with line break", with(func(i *Input) { i.Auth = AuthBearer; i.Secret = "a\r\nX-Evil: 1" }), "secret"},
		{"secret too long", with(func(i *Input) { i.Auth = AuthBearer; i.Secret = Secret(strings.Repeat("a", maxSecretLen+1)) }), "secret"},
		{"basic without user", with(func(i *Input) { i.Auth = AuthBasic; i.Secret = "zz-secret-2" }), "username"},
		{"basic user with colon", with(func(i *Input) { i.Auth = AuthBasic; i.Username = "a:b"; i.Secret = "zz-secret-2" }), "username"},
		{"username without basic", with(func(i *Input) { i.Username = "u" }), "username"},
		{"header without name", with(func(i *Input) { i.Auth = AuthHeader; i.Secret = "v" }), "header_name"},
		{"header name with space", with(func(i *Input) { i.Auth = AuthHeader; i.HeaderName = "X Key"; i.Secret = "v" }), "header_name"},
		{"header name Host", with(func(i *Input) { i.Auth = AuthHeader; i.HeaderName = "host"; i.Secret = "v" }), "header_name"},
		{"header name without header auth", with(func(i *Input) { i.HeaderName = "X-Key" }), "header_name"},
		{"chat with base url", Input{Name: "c", Kind: KindDiscord, BaseURL: "https://discord.com", Secret: "https://discord.com/api/webhooks/1/x"}, "base_url"},
		{"chat without webhook", Input{Name: "c", Kind: KindDiscord}, "secret"},
		{"chat with auth", Input{Name: "c", Kind: KindSlack, Auth: AuthBearer, Secret: "https://hooks.slack.com/services/x"}, "auth"},
		{"chat with username", Input{Name: "c", Kind: KindSlack, Username: "u", Secret: "https://hooks.slack.com/services/x"}, "username"},
		{"chat webhook not a url", Input{Name: "c", Kind: KindMattermost, Secret: "hello"}, "secret"},
		{"chat webhook with userinfo", Input{Name: "c", Kind: KindMattermost, Secret: "https://u@chat.example/hooks/x"}, "secret"},
		{"chat webhook with dot segment", Input{Name: "c", Kind: KindMattermost, Secret: "https://chat.example/hooks/../x"}, "secret"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := s.Create(t.Context(), tt.in)
			var fe *FieldError
			if !errors.As(err, &fe) || fe.Field != tt.field || fe.Message == "" {
				t.Fatalf("Create = %v, want a field error on %s", err, tt.field)
			}
			if len(tt.in.Secret) >= 8 && strings.Contains(fe.Error(), string(tt.in.Secret)) {
				t.Fatalf("field error quotes the secret: %v", fe)
			}
		})
	}
	for _, in := range []Input{
		ok,
		with(func(i *Input) { i.Auth = AuthBasic; i.Username = "bot"; i.Secret = "pa:ss\x01" }),
		with(func(i *Input) { i.Auth = AuthHeader; i.HeaderName = "X-API-Key"; i.Secret = "v"; i.Name = "b" }),
		with(func(i *Input) {
			i.Auth = AuthHeader
			i.HeaderName = "Authorization"
			i.Secret = "Token v"
			i.Name = "c"
		}),
		{Name: "d", Kind: KindMattermost, Secret: "http://chat.internal:8065/hooks/abc", AllowPrivateNetwork: true},
	} {
		if in.Name == "api" && in.Auth == AuthBasic {
			in.Name = "a2"
		}
		if _, err := s.Create(t.Context(), in); err != nil {
			t.Errorf("Create(%v) = %v", in, err)
		}
	}
}

func TestStoreUpdateSecretRules(t *testing.T) {
	s, _, _ := newStore(t)
	ctx := t.Context()
	it := mustCreate(t, s, Input{Name: "api", Kind: KindHTTP, BaseURL: "https://api.example.com/v1", Auth: AuthBearer, Secret: "tok"})

	secretOf := func(id string) string {
		t.Helper()
		_, sec, err := s.open(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return string(sec)
	}
	wantField := func(err error, field string) {
		t.Helper()
		var fe *FieldError
		if !errors.As(err, &fe) || fe.Field != field {
			t.Fatalf("err = %v, want field error on %s", err, field)
		}
	}

	// Same origin, other path: the secret stays.
	got, err := s.Update(ctx, it.ID, Patch{BaseURL: new("https://API.example.com:443/v2")})
	if err != nil || got.BaseURL != "https://api.example.com:443/v2" || secretOf(it.ID) != "tok" {
		t.Fatalf("same origin: %+v, %v", got, err)
	}
	// Another host, port or scheme needs the secret again.
	for _, u := range []string{"https://evil.example/v1", "https://api.example.com:8443/v1", "http://api.example.com/v1"} {
		_, err := s.Update(ctx, it.ID, Patch{BaseURL: new(u)})
		wantField(err, "secret")
	}
	got, err = s.Update(ctx, it.ID, Patch{BaseURL: new("https://other.example"), Secret: new(Secret("tok2"))})
	if err != nil || got.BaseURL != "https://other.example" || secretOf(it.ID) != "tok2" {
		t.Fatalf("move with secret: %+v, %v", got, err)
	}
	// Another auth needs the secret again.
	_, err = s.Update(ctx, it.ID, Patch{Auth: new(AuthHeader), HeaderName: new("X-Key")})
	wantField(err, "secret")
	// Auth none drops the stored secret.
	got, err = s.Update(ctx, it.ID, Patch{Auth: new(AuthNone)})
	if err != nil || got.HasSecret {
		t.Fatalf("auth none: %+v, %v", got, err)
	}
	// And with no secret stored, bearer needs one.
	_, err = s.Update(ctx, it.ID, Patch{Auth: new(AuthBearer)})
	wantField(err, "secret")
	_, err = s.Update(ctx, it.ID, Patch{Auth: new(AuthBearer), Secret: new(Secret(""))})
	wantField(err, "secret")

	// Renaming onto another name, whatever its case, is refused.
	mustCreate(t, s, Input{Name: "Other", Kind: KindHTTP, BaseURL: "https://o.example"})
	if _, err := s.Update(ctx, it.ID, Patch{Name: new("other")}); !errors.Is(err, ErrExists) {
		t.Fatalf("rename onto another name: %v", err)
	}

	// Chat kinds: base_url may be echoed but not changed; a new webhook URL
	// replaces the secret and the shown host.
	chat := mustCreate(t, s, Input{Name: "chat", Kind: KindDiscord, Secret: "https://discord.com/api/webhooks/1/aaa"})
	if _, err := s.Update(ctx, chat.ID, Patch{BaseURL: new("https://discord.com"), AllowPrivateNetwork: new(true)}); err != nil {
		t.Fatalf("echoed base_url: %v", err)
	}
	_, err = s.Update(ctx, chat.ID, Patch{BaseURL: new("https://evil.example")})
	wantField(err, "base_url")
	got, err = s.Update(ctx, chat.ID, Patch{Secret: new(Secret("https://canary.discord.com/api/webhooks/2/bbb"))})
	if err != nil || got.BaseURL != "https://canary.discord.com" || !got.AllowPrivateNetwork || secretOf(chat.ID) != "https://canary.discord.com/api/webhooks/2/bbb" {
		t.Fatalf("new webhook: %+v, %v", got, err)
	}
	_, err = s.Update(ctx, chat.ID, Patch{Secret: new(Secret(""))})
	wantField(err, "secret")
	_, err = s.Update(ctx, chat.ID, Patch{Auth: new(AuthBearer)})
	wantField(err, "auth")
}

// TestSecretsNeverFormat prints the values that carry or describe a secret
// in every way a log line or error might, and looks for the secret.
func TestSecretsNeverFormat(t *testing.T) {
	const secret = "SUPERSECRET-9f8e7d"
	s, _, _ := newStore(t)
	in := Input{Name: "api", Kind: KindHTTP, BaseURL: "https://api.example.com", Auth: AuthBearer, Secret: secret}
	it := mustCreate(t, s, in)
	chat := mustCreate(t, s, Input{Name: "chat", Kind: KindSlack, Secret: "https://hooks.slack.com/services/" + secret})
	patch := Patch{Secret: new(Secret(secret)), Name: new("api")}

	values := []any{in, &in, patch, &patch, it, chat, Secret(secret), []Secret{secret}, map[string]Secret{"k": secret}}
	var out strings.Builder
	for _, v := range values {
		for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%X", "%T"} {
			fmt.Fprintf(&out, verb+"\n", v)
		}
		raw, _ := json.Marshal(v)
		out.Write(raw)
	}
	var logs bytes.Buffer
	for _, h := range []slog.Handler{slog.NewJSONHandler(&logs, nil), slog.NewTextHandler(&logs, nil)} {
		l := slog.New(h)
		l.Info("x", "input", in, "patch", patch, "integration", it, "chat", chat, "secret", Secret(secret))
	}
	out.Write(logs.Bytes())
	if strings.Contains(out.String(), secret) {
		t.Fatalf("secret leaked into formatted output:\n%s", out.String())
	}
	if !strings.Contains(out.String(), redacted) {
		t.Fatal("the placeholder never appeared, so the test printed nothing useful")
	}
}
