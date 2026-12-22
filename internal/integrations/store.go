package integrations

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/httpx"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
)

// Errors of Store. Validation problems are *FieldError instead.
var (
	ErrNotFound = errors.New("integrations: integration not found")
	// ErrExists: another integration has the name, whatever its case.
	ErrExists = errors.New("integrations: an integration with this name exists already")
)

// Kind is what an integration talks to.
type Kind string

// The kinds. KindHTTP takes requests through Client.Do; the chat kinds take
// messages through Client.SendMessage.
const (
	KindHTTP       Kind = "http"
	KindSlack      Kind = "slack"
	KindMattermost Kind = "mattermost"
	KindDiscord    Kind = "discord"
)

// IsChat reports whether k is an incoming webhook of a chat service.
func (k Kind) IsChat() bool {
	switch k {
	case KindSlack, KindMattermost, KindDiscord:
		return true
	case KindHTTP:
		return false
	default:
		return false
	}
}

func (k Kind) valid() bool { return k == KindHTTP || k.IsChat() }

// Auth is how a request of a KindHTTP integration proves who sends it.
type Auth string

// The auth types. The secret is the bearer token, the basic password or the
// header's value.
const (
	AuthNone   Auth = "none"
	AuthBearer Auth = "bearer"
	AuthBasic  Auth = "basic"
	AuthHeader Auth = "header"
)

func (a Auth) valid() bool {
	switch a {
	case AuthNone, AuthBearer, AuthBasic, AuthHeader:
		return true
	default:
		return false
	}
}

// Secret is a credential on its way into the store. It formats, logs and
// marshals as a placeholder, so an Input or Patch printed by mistake does
// not carry it anywhere.
type Secret string

const redacted = "[redacted]"

// String returns the placeholder.
func (Secret) String() string { return redacted }

// GoString returns the placeholder, for %#v.
func (Secret) GoString() string { return `"` + redacted + `"` }

// Format covers every verb, %x and %q included, which would otherwise
// print the bytes of the underlying string.
func (Secret) Format(f fmt.State, _ rune) { _, _ = f.Write([]byte(redacted)) }

// LogValue keeps the secret out of slog output.
func (Secret) LogValue() slog.Value { return slog.StringValue(redacted) }

// MarshalJSON keeps the secret out of JSON, should anyone encode an Input.
func (Secret) MarshalJSON() ([]byte, error) { return []byte(`"` + redacted + `"`), nil }

// MarshalText keeps the secret out of text encodings.
func (Secret) MarshalText() ([]byte, error) { return []byte(redacted), nil }

// Integration is a stored integration. The secret is not part of it:
// HasSecret says whether one is stored, and only the Client opens it. For
// the chat kinds BaseURL is only the webhook's scheme and host, since the
// whole webhook URL is the credential.
type Integration struct {
	ID                  string
	Name                string
	Kind                Kind
	BaseURL             string
	Auth                Auth
	Username            string
	HeaderName          string
	HasSecret           bool
	AllowPrivateNetwork bool
	CreatedAt           time.Time
	UpdatedAt           time.Time
}

// String names the integration for logs and messages.
func (i Integration) String() string {
	return fmt.Sprintf("integration %q (%s, %s)", i.Name, i.Kind, i.BaseURL)
}

// LogValue lists the fields that are safe to log.
func (i Integration) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("id", i.ID), slog.String("name", i.Name), slog.String("kind", string(i.Kind)),
		slog.String("base_url", i.BaseURL), slog.String("auth", string(i.Auth)),
		slog.Bool("has_secret", i.HasSecret), slog.Bool("allow_private_network", i.AllowPrivateNetwork))
}

// Input creates an integration.
//
// For KindHTTP, BaseURL is the http(s) origin plus an optional base path
// that every request stays beneath, and Secret is the credential Auth needs
// (empty for AuthNone). For the chat kinds, Secret is the incoming webhook
// URL, BaseURL stays empty (the store keeps the webhook's scheme and host in
// its place) and Auth is AuthNone or empty.
type Input struct {
	Name                string
	Kind                Kind
	BaseURL             string
	Auth                Auth
	Username            string
	HeaderName          string
	Secret              Secret
	AllowPrivateNetwork bool
}

// LogValue lists the fields that are safe to log.
func (in Input) LogValue() slog.Value {
	return slog.GroupValue(slog.String("name", in.Name), slog.String("kind", string(in.Kind)),
		slog.String("base_url", in.BaseURL), slog.String("auth", string(in.Auth)), slog.Bool("has_secret", in.Secret != ""))
}

// Patch changes an integration; nil fields stay as they are. The kind
// cannot change.
//
// Leaving Secret out keeps the stored one, except where it would then reach
// another server or serve another purpose: a BaseURL with another scheme,
// host or port, or another Auth, needs the secret again. For the chat kinds
// Secret is the webhook URL, and BaseURL may only repeat the stored value.
type Patch struct {
	Name                *string
	BaseURL             *string
	Auth                *Auth
	Username            *string
	HeaderName          *string
	Secret              *Secret
	AllowPrivateNetwork *bool
}

// LogValue lists the fields that are safe to log.
func (p Patch) LogValue() slog.Value {
	attrs := []slog.Attr{slog.Bool("secret_changed", p.Secret != nil)}
	if p.Name != nil {
		attrs = append(attrs, slog.String("name", *p.Name))
	}
	if p.BaseURL != nil {
		attrs = append(attrs, slog.String("base_url", *p.BaseURL))
	}
	return slog.GroupValue(attrs...)
}

// Store owns the integrations table.
type Store struct {
	db  *store.DB
	box *store.SecretBox
}

// NewStore returns a store sealing secrets with box.
func NewStore(db *store.DB, box *store.SecretBox) *Store {
	return &Store{db: db, box: box}
}

// secretAAD binds a sealed secret to its row, so one copied to another row
// does not open there.
func secretAAD(id string) string { return "integrations.secret:" + id }

const columns = `id, name, kind, base_url, auth, username, header_name, secret, allow_private_network, created_at, updated_at`

type rowScanner interface{ Scan(...any) error }

func scan(row rowScanner) (Integration, string, error) {
	var (
		i                    Integration
		kind, auth, sealed   string
		allowPrivate         int
		createdAt, updatedAt int64
	)
	if err := row.Scan(&i.ID, &i.Name, &kind, &i.BaseURL, &auth, &i.Username, &i.HeaderName, &sealed,
		&allowPrivate, &createdAt, &updatedAt); err != nil {
		return Integration{}, "", err
	}
	i.Kind, i.Auth = Kind(kind), Auth(auth)
	i.HasSecret = sealed != ""
	i.AllowPrivateNetwork = allowPrivate == 1
	i.CreatedAt, i.UpdatedAt = store.FromMillis(createdAt), store.FromMillis(updatedAt)
	return i, sealed, nil
}

// List returns every integration, ordered by name.
func (s *Store) List(ctx context.Context) ([]Integration, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+columns+` FROM integrations ORDER BY name, rowid`)
	if err != nil {
		return nil, fmt.Errorf("integrations: list: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []Integration
	for rows.Next() {
		i, _, err := scan(rows)
		if err != nil {
			return nil, fmt.Errorf("integrations: list: %w", err)
		}
		out = append(out, i)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("integrations: list: %w", err)
	}
	return out, nil
}

// Get returns one integration by id.
func (s *Store) Get(ctx context.Context, id string) (Integration, error) {
	i, _, err := s.getSealed(ctx, s.db, `id = ?`, id)
	return i, err
}

// GetByName returns the integration with the name, whatever its case.
func (s *Store) GetByName(ctx context.Context, name string) (Integration, error) {
	i, _, err := s.getSealed(ctx, s.db, `name = ?`, name)
	return i, err
}

func (s *Store) getSealed(ctx context.Context, q store.Querier, where string, arg any) (Integration, string, error) {
	i, sealed, err := scan(q.QueryRowContext(ctx, `SELECT `+columns+` FROM integrations WHERE `+where, arg))
	if errors.Is(err, sql.ErrNoRows) {
		return Integration{}, "", ErrNotFound
	}
	if err != nil {
		return Integration{}, "", fmt.Errorf("integrations: get: %w", err)
	}
	return i, sealed, nil
}

// open returns the integration with its secret, read in one statement so
// the address and the credential always belong together.
func (s *Store) open(ctx context.Context, id string) (Integration, []byte, error) {
	i, sealed, err := s.getSealed(ctx, s.db, `id = ?`, id)
	if err != nil {
		return Integration{}, nil, err
	}
	secret, err := s.box.Open(sealed, secretAAD(i.ID))
	if err != nil {
		return Integration{}, nil, fmt.Errorf("integrations: open the secret of %s: %w", i.ID, err)
	}
	return i, secret, nil
}

// Create validates and stores an integration.
func (s *Store) Create(ctx context.Context, in Input) (Integration, error) {
	if in.Kind.IsChat() && in.BaseURL != "" {
		return Integration{}, fieldErrorf("base_url", "is taken from the webhook URL for %s services; send the webhook URL as the secret", in.Kind)
	}
	v := values{
		Name: in.Name, Kind: in.Kind, BaseURL: in.BaseURL, Auth: in.Auth, Username: in.Username,
		HeaderName: in.HeaderName, Secret: string(in.Secret), AllowPrivate: in.AllowPrivateNetwork,
	}
	if err := v.normalize(true); err != nil {
		return Integration{}, err
	}
	id := store.NewID(store.PrefixIntegration)
	now := store.Millis(time.Now())
	_, err := s.db.ExecContext(ctx, `INSERT INTO integrations (`+columns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, v.Name, string(v.Kind), v.BaseURL, string(v.Auth), v.Username, v.HeaderName,
		s.box.Seal([]byte(v.Secret), secretAAD(id)), v.AllowPrivate, now, now)
	if store.IsUniqueViolation(err) {
		return Integration{}, ErrExists
	}
	if err != nil {
		return Integration{}, fmt.Errorf("integrations: create: %w", err)
	}
	return s.Get(ctx, id)
}

// Update applies p and returns the new state.
func (s *Store) Update(ctx context.Context, id string, p Patch) (Integration, error) {
	err := s.db.Tx(ctx, func(tx *sql.Tx) error {
		cur, sealed, err := s.getSealed(ctx, tx, `id = ?`, id)
		if err != nil {
			return err
		}
		v := values{
			Name: cur.Name, Kind: cur.Kind, BaseURL: cur.BaseURL, Auth: cur.Auth, Username: cur.Username,
			HeaderName: cur.HeaderName, AllowPrivate: cur.AllowPrivateNetwork,
		}
		if p.Name != nil {
			v.Name = *p.Name
		}
		if p.Auth != nil {
			v.Auth = *p.Auth
		}
		if p.Username != nil {
			v.Username = *p.Username
		}
		if p.HeaderName != nil {
			v.HeaderName = *p.HeaderName
		}
		if p.AllowPrivateNetwork != nil {
			v.AllowPrivate = *p.AllowPrivateNetwork
		}
		if cur.Kind.IsChat() {
			// The displayed scheme and host follow from the webhook URL; a
			// client echoing them back changes nothing.
			if p.BaseURL != nil && *p.BaseURL != "" && *p.BaseURL != cur.BaseURL {
				return fieldErrorf("base_url", "is taken from the webhook URL for %s services; send the new webhook URL as the secret instead", cur.Kind)
			}
		} else if p.BaseURL != nil {
			v.BaseURL = *p.BaseURL
		}

		switch {
		case p.Secret != nil:
			v.Secret = string(*p.Secret)
			if err := v.normalize(true); err != nil {
				return err
			}
			sealed = s.box.Seal([]byte(v.Secret), secretAAD(id))
		default:
			if err := v.normalize(false); err != nil {
				return err
			}
			if cur.Kind.IsChat() {
				break
			}
			needs := v.Auth != AuthNone
			switch {
			case !needs:
				// Nothing reads a credential any more; keeping it would
				// only leave a secret behind that no screen shows.
				sealed = ""
			case !cur.HasSecret:
				return fieldErrorf("secret", "is required for %s authentication", v.Auth)
			case v.Auth != cur.Auth:
				return fieldErrorf("secret", "is required when the authentication changes: a stored secret is only used the way it was entered for, so enter it again")
			case !httpx.SameOrigin(v.BaseURL, cur.BaseURL):
				return fieldErrorf("secret", "is required when base_url points to another host, port or scheme: the stored secret is only ever sent to the server it was entered for, so enter it again")
			}
		}
		res, err := tx.ExecContext(ctx,
			`UPDATE integrations SET name = ?, base_url = ?, auth = ?, username = ?, header_name = ?, secret = ?,
				allow_private_network = ?, updated_at = ? WHERE id = ?`,
			v.Name, v.BaseURL, string(v.Auth), v.Username, v.HeaderName, sealed, v.AllowPrivate,
			store.Millis(time.Now()), id)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err == nil && n == 0 {
			return ErrNotFound
		}
		return nil
	})
	var fe *FieldError
	switch {
	case errors.Is(err, ErrNotFound), errors.As(err, &fe):
		return Integration{}, err
	case store.IsUniqueViolation(err):
		return Integration{}, ErrExists
	case err != nil:
		return Integration{}, fmt.Errorf("integrations: update: %w", err)
	}
	return s.Get(ctx, id)
}

// Delete removes an integration.
func (s *Store) Delete(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM integrations WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("integrations: delete: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("integrations: delete: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}
