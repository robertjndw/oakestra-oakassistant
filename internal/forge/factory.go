package forge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"sync"
	"time"
)

// Driver is a platform adapter: it describes its platform and builds
// Forges of its kind. Each adapter package exports one; cmd hands them to
// NewFactory, so this package does not import its adapters. A Driver may
// also implement Registrar, Installer and Guide, which the Factory finds
// by type assertion.
type Driver interface {
	// Platform describes the adapter to the core, the admin API and the
	// UI. It is constant for a Driver.
	Platform() Platform
	// Validate checks a connection before it is stored (its Config, base
	// URL and secret) without calling the forge. An error's text starts
	// with the key of the field it is about ("base_url: ...", a Config key,
	// or Platform().Secret.Key) and never repeats the secret.
	Validate(c Connection, secret []byte) error
	// New builds a Forge for c. Settings carries what the Forge needs from
	// outside.
	New(c Connection, secret []byte, s Settings) (Forge, error)
}

// Settings are the dependencies a Driver gets.
type Settings struct {
	// UpdateState replaces the connection's driver state with what fn
	// makes of the stored one. fn runs inside one transaction, so two
	// writers of one connection never lose each other's change; it must be
	// quick and must not call out. The write leaves updated_at alone.
	UpdateState func(ctx context.Context, fn func(old json.RawMessage) (json.RawMessage, error)) error
	// HTTPClient is nil for the driver's default.
	HTTPClient *http.Client
	Logger     *slog.Logger
}

// ErrUnknownKind means no driver is registered for a connection's kind.
var ErrUnknownKind = errors.New("forge: unknown connection kind")

// ErrUnusable wraps every failure to build a connection's Forge (a secret
// that cannot be opened or parsed, an unknown kind), so callers can tell it
// from a failure of the forge itself.
var ErrUnusable = errors.New("forge: connection cannot be used")

// Factory hands out one Forge per connection and caches it, so token caches
// and rate limit state survive between polls. A connection that changed
// (updated_at moved) gets a fresh Forge.
type Factory struct {
	store   *Store
	drivers map[Kind]Driver
	client  *http.Client
	log     *slog.Logger

	mu     sync.Mutex
	forges map[string]cachedForge
	// errs keeps the last connection-level failure per connection for the
	// admin API; the connections table has no column for it. Sentences only,
	// never raw forge errors.
	errs map[string]string
}

type cachedForge struct {
	forge   Forge
	version time.Time
}

// NewFactory returns a Factory for drivers, keyed by their Platform's
// Kind. client and log may be nil. Two drivers of one kind are a
// programming error and panic.
func NewFactory(s *Store, client *http.Client, log *slog.Logger, drivers ...Driver) *Factory {
	if log == nil {
		log = slog.Default()
	}
	m := make(map[Kind]Driver, len(drivers))
	for _, d := range drivers {
		k := d.Platform().Kind
		if _, dup := m[k]; dup || k == "" {
			panic(fmt.Sprintf("forge: driver kind %q is empty or registered twice", k))
		}
		m[k] = d
	}
	return &Factory{store: s, drivers: m, client: client, log: log,
		forges: map[string]cachedForge{}, errs: map[string]string{}}
}

// HasKind reports whether kind has a driver.
func (f *Factory) HasKind(kind Kind) bool {
	_, ok := f.drivers[kind]
	return ok
}

// Platforms describes every registered driver, sorted by kind.
func (f *Factory) Platforms() []Platform {
	out := make([]Platform, 0, len(f.drivers))
	for _, k := range slices.Sorted(maps.Keys(f.drivers)) {
		out = append(out, f.drivers[k].Platform())
	}
	return out
}

// Platform describes the driver of kind.
func (f *Factory) Platform(kind Kind) (Platform, bool) {
	d, ok := f.drivers[kind]
	if !ok {
		return Platform{}, false
	}
	return d.Platform(), true
}

// Registrar is kind's registration flow, if its platform has one.
func (f *Factory) Registrar(kind Kind) (Registrar, bool) {
	r, ok := f.drivers[kind].(Registrar)
	return r, ok
}

// Guide is kind's platform prose, if its driver has any.
func (f *Factory) Guide(kind Kind) (Guide, bool) {
	g, ok := f.drivers[kind].(Guide)
	return g, ok
}

// Validate runs the kind's driver checks on a connection about to be
// stored.
func (f *Factory) Validate(c Connection, secret []byte) error {
	d, ok := f.drivers[c.Kind]
	if !ok {
		return fmt.Errorf("%w %q", ErrUnknownKind, c.Kind)
	}
	return d.Validate(c, secret)
}

// InstallURL is where c is installed on an account, "" when its driver has
// no Installer or does not know the page yet.
func (f *Factory) InstallURL(c Connection) string {
	if i, ok := f.drivers[c.Kind].(Installer); ok {
		return i.InstallURL(c)
	}
	return ""
}

// Accounts are the accounts c is installed on as last seen, sorted; empty
// when its driver has no Installer.
func (f *Factory) Accounts(c Connection) []string {
	if i, ok := f.drivers[c.Kind].(Installer); ok {
		if a := i.Accounts(c); a != nil {
			return a
		}
	}
	return []string{}
}

// ForConnection returns the Forge of connection id.
func (f *Factory) ForConnection(ctx context.Context, id string) (Forge, error) {
	c, err := f.store.GetConnection(ctx, id)
	if err != nil {
		return nil, err
	}
	f.mu.Lock()
	cached, ok := f.forges[id]
	f.mu.Unlock()
	if ok && cached.version.Equal(c.UpdatedAt) {
		return cached.forge, nil
	}
	fg, err := f.build(ctx, c)
	if err != nil {
		err = fmt.Errorf("%w: %w", ErrUnusable, err)
		f.Observe(id, err)
		return nil, err
	}
	f.mu.Lock()
	f.forges[id] = cachedForge{forge: fg, version: c.UpdatedAt}
	f.mu.Unlock()
	return fg, nil
}

func (f *Factory) build(ctx context.Context, c Connection) (Forge, error) {
	d, ok := f.drivers[c.Kind]
	if !ok {
		return nil, fmt.Errorf("%w %q", ErrUnknownKind, c.Kind)
	}
	secret, err := f.store.secret(ctx, c.ID)
	if err != nil {
		return nil, err
	}
	id := c.ID
	return d.New(c, secret, Settings{
		UpdateState: func(ctx context.Context, fn func(json.RawMessage) (json.RawMessage, error)) error {
			return f.store.UpdateState(ctx, id, fn)
		},
		HTTPClient: f.client,
		Logger:     f.log.With("connection", id),
	})
}

// Forget drops the cached Forge of a deleted connection.
func (f *Factory) Forget(id string) {
	f.mu.Lock()
	delete(f.forges, id)
	delete(f.errs, id)
	f.mu.Unlock()
}

// SetError records the last failure of a connection ("" clears it).
func (f *Factory) SetError(id, msg string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if msg == "" {
		delete(f.errs, id)
		return
	}
	f.errs[id] = msg
}

// LastError is the last recorded failure of a connection, "" if none.
func (f *Factory) LastError(id string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.errs[id]
}

// Observe records the outcome of a background use of connection id (a poll,
// a clone, a publish). A connection-level failure (rejected credentials,
// a suspended account, an unreadable secret) becomes the connection's last error in
// plain words; nil clears it. Other failures say nothing about the
// connection itself (a missing repository, a rate limit), so they keep
// whatever is recorded.
func (f *Factory) Observe(id string, err error) {
	if err == nil {
		f.SetError(id, "")
		return
	}
	if msg, ok := ConnectionProblem(err); ok {
		f.SetError(id, msg)
	}
}
