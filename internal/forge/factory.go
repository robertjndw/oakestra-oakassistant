package forge

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"
)

// Driver builds Forges of one kind. Each implementation package exports
// one; cmd hands them to NewFactory, so this package does not import its
// implementations.
type Driver interface {
	// Validate checks a connection before it is stored (key format, app
	// id, base URL) without calling the forge.
	Validate(c Connection, privateKey []byte) error
	// New builds a Forge for c. Settings carries what the Forge needs from
	// outside.
	New(c Connection, privateKey []byte, s Settings) (Forge, error)
	// InstallURL is the page where the App of c is installed on an
	// account, "" while c.AppSlug is unknown. It lives in the driver
	// because the URL layout is the forge's.
	InstallURL(c Connection) string
}

// Settings are the dependencies a Driver gets.
type Settings struct {
	// SaveInstallations persists rediscovered installation ids for the
	// connection.
	SaveInstallations func(ctx context.Context, inst map[string]int64) error
	// SaveAppSlug persists the App's slug once the forge reported it.
	SaveAppSlug func(ctx context.Context, slug string) error
	// HTTPClient is nil for the driver's default.
	HTTPClient *http.Client
	Logger     *slog.Logger
}

// ErrUnknownKind means no driver is registered for a connection's kind.
var ErrUnknownKind = errors.New("forge: unknown connection kind")

// ErrUnusable wraps every failure to build a connection's Forge (a key that
// cannot be opened or parsed, an unknown kind), so callers can tell it from
// a failure of the forge itself.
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

// NewFactory returns a Factory. client may be nil.
func NewFactory(s *Store, drivers map[Kind]Driver, client *http.Client, log *slog.Logger) *Factory {
	if log == nil {
		log = slog.Default()
	}
	return &Factory{store: s, drivers: drivers, client: client, log: log,
		forges: map[string]cachedForge{}, errs: map[string]string{}}
}

// HasKind reports whether kind has a driver.
func (f *Factory) HasKind(kind Kind) bool {
	_, ok := f.drivers[kind]
	return ok
}

// Validate runs the kind's driver checks on a connection about to be
// stored.
func (f *Factory) Validate(c Connection, privateKey []byte) error {
	d, ok := f.drivers[c.Kind]
	if !ok {
		return fmt.Errorf("%w %q", ErrUnknownKind, c.Kind)
	}
	return d.Validate(c, privateKey)
}

// InstallURL is the install page of c's App, "" when the slug is unknown
// or the kind has no driver.
func (f *Factory) InstallURL(c Connection) string {
	d, ok := f.drivers[c.Kind]
	if !ok {
		return ""
	}
	return d.InstallURL(c)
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
	key, err := f.store.privateKey(ctx, c.ID)
	if err != nil {
		return nil, err
	}
	id := c.ID
	return d.New(c, key, Settings{
		SaveInstallations: func(ctx context.Context, inst map[string]int64) error {
			return f.store.SetInstallations(ctx, id, cloneInstallations(inst))
		},
		SaveAppSlug: func(ctx context.Context, slug string) error {
			return f.store.SetAppSlug(ctx, id, slug)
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
// suspended App, unreadable key) becomes the connection's last error in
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
