package forge

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strings"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/store"
)

// Errors of the persistence layer. The admin API maps them to HTTP codes.
var (
	ErrConnectionNotFound = errors.New("forge: connection not found")
	ErrRepositoryNotFound = errors.New("forge: repository not found")
	// ErrDuplicate: a connection with that name, or that repository on
	// that connection, exists already.
	ErrDuplicate = errors.New("forge: already exists")
	// ErrInUse: the connection still has repositories.
	ErrInUse = errors.New("forge: connection still has repositories")
	// ErrUnknownLLMEndpoint: the repository names an endpoint that does
	// not exist.
	ErrUnknownLLMEndpoint = errors.New("forge: unknown LLM endpoint")
)

// Connection is a stored forge account. The private key never leaves the
// Store except into a Driver; HasPrivateKey says whether one is set.
type Connection struct {
	ID      string
	Name    string
	Kind    Kind
	BaseURL string
	AppID   string
	// AppSlug is the App's URL slug as the forge reported it, "" until
	// the App's identity was fetched once.
	AppSlug string
	// Handle is the login of an ordinary account that stands in for the
	// App's bot where a forge only accepts accounts (review requests,
	// mentions), "" for none. The addon never acts as it.
	Handle string
	// Installations maps an account login to its installation id, as
	// last discovered.
	Installations map[string]int64
	HasPrivateKey bool
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

// ConnectionInput creates a connection. PrivateKey is sealed before it is
// written.
type ConnectionInput struct {
	Name       string
	Kind       Kind
	BaseURL    string
	AppID      string
	PrivateKey []byte
	Handle     string
}

// ConnectionPatch changes a connection; nil fields stay as they are.
type ConnectionPatch struct {
	Name       *string
	BaseURL    *string
	AppID      *string
	PrivateKey []byte // nil keeps the key
	Handle     *string
}

// Repository is a stored repository. Its poll_state belongs to the poller
// and is not part of this type.
type Repository struct {
	ID           string
	ConnectionID string
	Repo         Repo
	Enabled      bool
	// PollInterval 0 means the default_poll_interval setting.
	PollInterval time.Duration
	// LLMEndpointID "" means the default endpoint; Model "" the
	// endpoint's model.
	LLMEndpointID string
	Model         string
	Reproduce     bool
	SetupCommand  string
	TestCommand   string
	AgentNotes    string
	// PlacementCluster and PlacementNode pin job services when set.
	PlacementCluster string
	PlacementNode    string
	LastPolledAt     time.Time // zero when never polled
	LastError        string
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

// RepositoryPatch changes a repository; nil fields stay as they are. A
// pointer to 0 clears PollInterval, a pointer to "" clears LLMEndpointID.
type RepositoryPatch struct {
	Enabled          *bool
	PollInterval     *time.Duration
	LLMEndpointID    *string
	Model            *string
	Reproduce        *bool
	SetupCommand     *string
	TestCommand      *string
	AgentNotes       *string
	PlacementCluster *string
	PlacementNode    *string
}

// Store reads and writes the connections and repositories tables, which
// this package owns.
type Store struct {
	db  *store.DB
	box *store.SecretBox
	now func() time.Time
}

// NewStore returns a Store. box seals connections.private_key.
func NewStore(db *store.DB, box *store.SecretBox) *Store {
	return &Store{db: db, box: box, now: time.Now}
}

// keyAAD binds a sealed private key to its row, so a value copied into
// another connection does not open there.
func keyAAD(id string) string { return "connections.private_key:" + id }

const connectionCols = `id, name, kind, base_url, app_id, app_slug, handle, private_key != '', installation_ids, created_at, updated_at`

func scanConnection(row interface{ Scan(...any) error }) (Connection, error) {
	var c Connection
	var kind, inst string
	var created, updated int64
	if err := row.Scan(&c.ID, &c.Name, &kind, &c.BaseURL, &c.AppID, &c.AppSlug, &c.Handle, &c.HasPrivateKey, &inst, &created, &updated); err != nil {
		return Connection{}, err
	}
	c.Kind = Kind(kind)
	c.Installations = map[string]int64{}
	if inst != "" {
		if err := json.Unmarshal([]byte(inst), &c.Installations); err != nil {
			return Connection{}, fmt.Errorf("forge: connection %s: installation_ids: %w", c.ID, err)
		}
	}
	c.CreatedAt, c.UpdatedAt = store.FromMillis(created), store.FromMillis(updated)
	return c, nil
}

// CreateConnection stores a new connection.
func (s *Store) CreateConnection(ctx context.Context, in ConnectionInput) (Connection, error) {
	id := store.NewID(store.PrefixConnection)
	now := store.Millis(s.now())
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO connections (id, name, kind, base_url, app_id, handle, private_key, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, in.Name, string(in.Kind), in.BaseURL, in.AppID, in.Handle, s.box.Seal(in.PrivateKey, keyAAD(id)), now, now)
	if err != nil {
		return Connection{}, mapConstraint(err)
	}
	return s.GetConnection(ctx, id)
}

// GetConnection returns one connection.
func (s *Store) GetConnection(ctx context.Context, id string) (Connection, error) {
	c, err := scanConnection(s.db.QueryRowContext(ctx, `SELECT `+connectionCols+` FROM connections WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Connection{}, ErrConnectionNotFound
	}
	if err != nil {
		return Connection{}, fmt.Errorf("forge: get connection: %w", err)
	}
	return c, nil
}

// ListConnections returns every connection, oldest first.
func (s *Store) ListConnections(ctx context.Context) ([]Connection, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+connectionCols+` FROM connections ORDER BY created_at, id`)
	if err != nil {
		return nil, fmt.Errorf("forge: list connections: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := []Connection{}
	for rows.Next() {
		c, err := scanConnection(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// UpdateConnection applies p. A new private key is sealed for this row.
func (s *Store) UpdateConnection(ctx context.Context, id string, p ConnectionPatch) (Connection, error) {
	err := s.db.Tx(ctx, func(tx *sql.Tx) error {
		var exists int
		if err := tx.QueryRowContext(ctx, `SELECT 1 FROM connections WHERE id = ?`, id).Scan(&exists); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrConnectionNotFound
			}
			return err
		}
		sets, args := []string{}, []any{}
		add := func(col string, v any) { sets = append(sets, col+" = ?"); args = append(args, v) }
		if p.Name != nil {
			add("name", *p.Name)
		}
		if p.BaseURL != nil {
			add("base_url", *p.BaseURL)
		}
		if p.AppID != nil {
			add("app_id", *p.AppID)
		}
		if p.Handle != nil {
			add("handle", *p.Handle)
		}
		if p.PrivateKey != nil {
			add("private_key", s.box.Seal(p.PrivateKey, keyAAD(id)))
		}
		// Another App or host means other installations; rediscover them
		// instead of minting tokens for ids that belong to the old App.
		if p.BaseURL != nil || p.AppID != nil {
			add("installation_ids", "{}")
			add("app_slug", "")
		}
		add("updated_at", store.Millis(s.now()))
		args = append(args, id)
		_, err := tx.ExecContext(ctx, `UPDATE connections SET `+strings.Join(sets, ", ")+` WHERE id = ?`, args...)
		return mapConstraint(err)
	})
	if err != nil {
		return Connection{}, err
	}
	return s.GetConnection(ctx, id)
}

// DeleteConnection removes a connection without repositories.
func (s *Store) DeleteConnection(ctx context.Context, id string) error {
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM repositories WHERE connection_id = ?`, id).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return ErrInUse
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM connections WHERE id = ?`, id)
		if err != nil {
			return err
		}
		if k, _ := res.RowsAffected(); k == 0 {
			return ErrConnectionNotFound
		}
		return nil
	})
}

// SetInstallations replaces the cached installation ids. It does not bump
// updated_at: the Factory rebuilds a Forge when updated_at changes, and
// this write comes from that Forge's own discovery.
func (s *Store) SetInstallations(ctx context.Context, id string, inst map[string]int64) error {
	if inst == nil {
		inst = map[string]int64{}
	}
	raw, err := json.Marshal(inst)
	if err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx, `UPDATE connections SET installation_ids = ? WHERE id = ?`, string(raw), id)
	if err != nil {
		return fmt.Errorf("forge: save installations: %w", err)
	}
	if k, _ := res.RowsAffected(); k == 0 {
		return ErrConnectionNotFound
	}
	return nil
}

// SetAppSlug stores the App's slug. Like SetInstallations it leaves
// updated_at alone, because the write comes from the Forge that is cached
// under that version.
func (s *Store) SetAppSlug(ctx context.Context, id, slug string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE connections SET app_slug = ? WHERE id = ?`, slug, id)
	if err != nil {
		return fmt.Errorf("forge: save app slug: %w", err)
	}
	if k, _ := res.RowsAffected(); k == 0 {
		return ErrConnectionNotFound
	}
	return nil
}

// ConnectionVerification is the stored outcome of a connection's last
// self-check (Forge.VerifyConnection).
type ConnectionVerification struct {
	Checks []Check
	At     time.Time
	// Current is false when the address, App id or key changed after the
	// check, so the result describes settings that are gone.
	Current bool
}

type storedVerification struct {
	Checks []Check `json:"checks"`
	At     int64   `json:"at"`
	Config string  `json:"config"`
}

// verificationConfig fingerprints what a check of the connection used. The
// sealed key is enough to notice a new key without opening it.
func verificationConfig(ctx context.Context, q store.Querier, id string) (string, error) {
	var base, appID, sealed string
	err := q.QueryRowContext(ctx, `SELECT base_url, app_id, private_key FROM connections WHERE id = ?`, id).Scan(&base, &appID, &sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrConnectionNotFound
	}
	if err != nil {
		return "", err
	}
	h := sha256.Sum256([]byte(base + "\x00" + appID + "\x00" + sealed))
	return hex.EncodeToString(h[:]), nil
}

// RecordVerification stores checks as connection c's last verification. c
// is the connection as it was read before the checks ran: when the row
// changed since, the result is stored as stale right away.
func (s *Store) RecordVerification(ctx context.Context, c Connection, checks []Check) error {
	cfg := c.BaseURL + "\x00" + c.AppID
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		current, err := verificationConfig(ctx, tx, c.ID)
		if err != nil {
			return err
		}
		var updated int64
		if err := tx.QueryRowContext(ctx, `SELECT updated_at FROM connections WHERE id = ?`, c.ID).Scan(&updated); err != nil {
			return err
		}
		if updated != store.Millis(c.UpdatedAt) {
			cfg = "changed:" + cfg
		} else {
			cfg = current
		}
		raw, err := json.Marshal(storedVerification{Checks: checks, At: store.Millis(s.now()), Config: cfg})
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE connections SET last_verification = ? WHERE id = ?`, string(raw), c.ID)
		return err
	})
}

// LastVerification returns the stored result of connection id's last
// self-check; ok is false when it was never checked.
func (s *Store) LastVerification(ctx context.Context, id string) (v ConnectionVerification, ok bool, err error) {
	var raw string
	err = s.db.QueryRowContext(ctx, `SELECT last_verification FROM connections WHERE id = ?`, id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return v, false, ErrConnectionNotFound
	}
	if err != nil || raw == "" {
		return v, false, err
	}
	var sv storedVerification
	if err := json.Unmarshal([]byte(raw), &sv); err != nil {
		return v, false, fmt.Errorf("forge: connection %s: last_verification: %w", id, err)
	}
	current, err := verificationConfig(ctx, s.db, id)
	if err != nil {
		return v, false, err
	}
	return ConnectionVerification{Checks: sv.Checks, At: store.FromMillis(sv.At), Current: sv.Config == current}, true, nil
}

// privateKey opens the sealed key of connection id.
func (s *Store) privateKey(ctx context.Context, id string) ([]byte, error) {
	var sealed string
	err := s.db.QueryRowContext(ctx, `SELECT private_key FROM connections WHERE id = ?`, id).Scan(&sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrConnectionNotFound
	}
	if err != nil {
		return nil, err
	}
	key, err := s.box.Open(sealed, keyAAD(id))
	if err != nil {
		return nil, fmt.Errorf("forge: connection %s: private key: %w", id, err)
	}
	return key, nil
}

const repositoryCols = `id, connection_id, owner, name, enabled, poll_interval_ms, llm_endpoint_id, model, reproduce,
	setup_command, test_command, agent_notes, placement_cluster, placement_node, last_polled_at, last_error,
	created_at, updated_at`

func scanRepository(row interface{ Scan(...any) error }) (Repository, error) {
	var r Repository
	var interval, polled sql.NullInt64
	var endpoint sql.NullString
	var created, updated int64
	if err := row.Scan(&r.ID, &r.ConnectionID, &r.Repo.Owner, &r.Repo.Name, &r.Enabled, &interval, &endpoint,
		&r.Model, &r.Reproduce, &r.SetupCommand, &r.TestCommand, &r.AgentNotes, &r.PlacementCluster,
		&r.PlacementNode, &polled, &r.LastError, &created, &updated); err != nil {
		return Repository{}, err
	}
	if interval.Valid {
		r.PollInterval = time.Duration(interval.Int64) * time.Millisecond
	}
	r.LLMEndpointID = endpoint.String
	if polled.Valid {
		r.LastPolledAt = store.FromMillis(polled.Int64)
	}
	r.CreatedAt, r.UpdatedAt = store.FromMillis(created), store.FromMillis(updated)
	return r, nil
}

// CreateRepository stores r. ID, LastPolledAt, LastError and the
// timestamps are assigned here.
func (s *Store) CreateRepository(ctx context.Context, r Repository) (Repository, error) {
	if err := r.Repo.Validate(); err != nil {
		return Repository{}, err
	}
	id := store.NewID(store.PrefixRepository)
	now := store.Millis(s.now())
	err := s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := checkRefs(ctx, tx, r.ConnectionID, r.LLMEndpointID); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx,
			`INSERT INTO repositories (id, connection_id, owner, name, enabled, poll_interval_ms, llm_endpoint_id, model,
			   reproduce, setup_command, test_command, agent_notes, placement_cluster, placement_node, created_at, updated_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			id, r.ConnectionID, r.Repo.Owner, r.Repo.Name, r.Enabled, intervalArg(r.PollInterval), endpointArg(r.LLMEndpointID),
			r.Model, r.Reproduce, r.SetupCommand, r.TestCommand, r.AgentNotes, r.PlacementCluster, r.PlacementNode, now, now)
		return mapConstraint(err)
	})
	if err != nil {
		return Repository{}, err
	}
	return s.GetRepository(ctx, id)
}

func checkRefs(ctx context.Context, q store.Querier, connectionID, endpointID string) error {
	var one int
	err := q.QueryRowContext(ctx, `SELECT 1 FROM connections WHERE id = ?`, connectionID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrConnectionNotFound
	}
	if err != nil {
		return err
	}
	if endpointID == "" {
		return nil
	}
	err = q.QueryRowContext(ctx, `SELECT 1 FROM llm_endpoints WHERE id = ?`, endpointID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrUnknownLLMEndpoint
	}
	return err
}

func intervalArg(d time.Duration) any {
	if d <= 0 {
		return nil
	}
	return d.Milliseconds()
}

func endpointArg(id string) any {
	if id == "" {
		return nil
	}
	return id
}

// GetRepository returns one repository.
func (s *Store) GetRepository(ctx context.Context, id string) (Repository, error) {
	r, err := scanRepository(s.db.QueryRowContext(ctx, `SELECT `+repositoryCols+` FROM repositories WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Repository{}, ErrRepositoryNotFound
	}
	if err != nil {
		return Repository{}, fmt.Errorf("forge: get repository: %w", err)
	}
	return r, nil
}

// RepositoryFilter narrows ListRepositories.
type RepositoryFilter struct {
	EnabledOnly  bool
	ConnectionID string
}

// ListRepositories returns repositories ordered by owner and name.
func (s *Store) ListRepositories(ctx context.Context, f RepositoryFilter) ([]Repository, error) {
	where, args := []string{"1 = 1"}, []any{}
	if f.EnabledOnly {
		where = append(where, "enabled = 1")
	}
	if f.ConnectionID != "" {
		where = append(where, "connection_id = ?")
		args = append(args, f.ConnectionID)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+repositoryCols+` FROM repositories WHERE `+
		strings.Join(where, " AND ")+` ORDER BY lower(owner), lower(name), id`, args...)
	if err != nil {
		return nil, fmt.Errorf("forge: list repositories: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := []Repository{}
	for rows.Next() {
		r, err := scanRepository(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// UpdateRepository applies p.
func (s *Store) UpdateRepository(ctx context.Context, id string, p RepositoryPatch) (Repository, error) {
	err := s.db.Tx(ctx, func(tx *sql.Tx) error {
		cur, err := scanRepository(tx.QueryRowContext(ctx, `SELECT `+repositoryCols+` FROM repositories WHERE id = ?`, id))
		if errors.Is(err, sql.ErrNoRows) {
			return ErrRepositoryNotFound
		}
		if err != nil {
			return err
		}
		if p.LLMEndpointID != nil && *p.LLMEndpointID != "" {
			if err := checkRefs(ctx, tx, cur.ConnectionID, *p.LLMEndpointID); err != nil {
				return err
			}
		}
		sets, args := []string{}, []any{}
		add := func(col string, v any) { sets = append(sets, col+" = ?"); args = append(args, v) }
		if p.Enabled != nil {
			add("enabled", *p.Enabled)
		}
		if p.PollInterval != nil {
			add("poll_interval_ms", intervalArg(*p.PollInterval))
		}
		if p.LLMEndpointID != nil {
			add("llm_endpoint_id", endpointArg(*p.LLMEndpointID))
		}
		for col, v := range map[string]*string{
			"model": p.Model, "setup_command": p.SetupCommand, "test_command": p.TestCommand,
			"agent_notes": p.AgentNotes, "placement_cluster": p.PlacementCluster, "placement_node": p.PlacementNode,
		} {
			if v != nil {
				add(col, *v)
			}
		}
		if p.Reproduce != nil {
			add("reproduce", *p.Reproduce)
		}
		add("updated_at", store.Millis(s.now()))
		args = append(args, id)
		_, err = tx.ExecContext(ctx, `UPDATE repositories SET `+strings.Join(sets, ", ")+` WHERE id = ?`, args...)
		return mapConstraint(err)
	})
	if err != nil {
		return Repository{}, err
	}
	return s.GetRepository(ctx, id)
}

// DeleteRepository removes a repository with its feature settings and job
// history (ON DELETE CASCADE).
func (s *Store) DeleteRepository(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM repositories WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("forge: delete repository: %w", err)
	}
	if k, _ := res.RowsAffected(); k == 0 {
		return ErrRepositoryNotFound
	}
	return nil
}

// mapConstraint turns SQLite's UNIQUE failures into ErrDuplicate.
func mapConstraint(err error) error {
	if store.IsUniqueViolation(err) {
		return ErrDuplicate
	}
	return err
}

// cloneInstallations copies m so callers cannot change a cached map.
func cloneInstallations(m map[string]int64) map[string]int64 {
	out := make(map[string]int64, len(m))
	maps.Copy(out, m)
	return out
}
