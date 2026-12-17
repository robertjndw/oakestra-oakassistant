package forge

import (
	"cmp"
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

// Connection is a stored forge account. The secret never leaves the Store
// except into a Driver; HasSecret says whether one is set.
type Connection struct {
	ID      string
	Name    string
	Kind    Kind
	BaseURL string
	// Config holds the admin-entered values of the platform's Fields,
	// never nil once read from the Store.
	Config map[string]string
	// State is what the driver caches about the connection (for GitHub,
	// the App's slug and installation ids), "{}" until it wrote any. Only
	// the driver reads it; it is reset when BaseURL or Config change.
	State json.RawMessage
	// Handle is the login of an ordinary account that stands in for the
	// bot where a forge only accepts accounts (review requests, mentions),
	// "" for none. The addon never acts as it.
	Handle    string
	HasSecret bool
	CreatedAt time.Time
	UpdatedAt time.Time
}

// ConnectionInput creates a connection. Secret is sealed before it is
// written; State is the driver's initial state, nil for none.
type ConnectionInput struct {
	Name    string
	Kind    Kind
	BaseURL string
	Config  map[string]string
	Secret  []byte
	Handle  string
	State   json.RawMessage
}

// ConnectionPatch changes a connection; nil fields stay as they are.
// Config replaces the whole map.
type ConnectionPatch struct {
	Name    *string
	BaseURL *string
	Config  *map[string]string
	Secret  []byte // nil keeps the secret
	Handle  *string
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

// keyAAD binds a sealed secret to its row, so a value copied into another
// connection does not open there. The column is still named private_key
// (it held GitHub App keys before connections were platform-neutral)
// because the name is part of the associated data: renaming it would stop
// every stored secret from opening.
func keyAAD(id string) string { return "connections.private_key:" + id }

const connectionCols = `id, name, kind, base_url, config, driver_state, handle, private_key != '', created_at, updated_at`

func scanConnection(row interface{ Scan(...any) error }) (Connection, error) {
	var c Connection
	var kind, cfg, st string
	var created, updated int64
	if err := row.Scan(&c.ID, &c.Name, &kind, &c.BaseURL, &cfg, &st, &c.Handle, &c.HasSecret, &created, &updated); err != nil {
		return Connection{}, err
	}
	c.Kind = Kind(kind)
	c.Config = map[string]string{}
	if cfg != "" {
		if err := json.Unmarshal([]byte(cfg), &c.Config); err != nil {
			return Connection{}, fmt.Errorf("forge: connection %s: config: %w", c.ID, err)
		}
	}
	c.State = json.RawMessage(cmp.Or(st, "{}"))
	c.CreatedAt, c.UpdatedAt = store.FromMillis(created), store.FromMillis(updated)
	return c, nil
}

// configText is the stored form of a Config: JSON with sorted keys, so
// equal maps are equal text and the verification fingerprint is stable.
func configText(m map[string]string) (string, error) {
	if len(m) == 0 {
		return "{}", nil
	}
	b, err := json.Marshal(m)
	return string(b), err
}

func stateText(st json.RawMessage) (string, error) {
	if len(st) == 0 {
		return "{}", nil
	}
	if !json.Valid(st) {
		return "", errors.New("forge: driver state is not JSON")
	}
	return string(st), nil
}

// CreateConnection stores a new connection.
func (s *Store) CreateConnection(ctx context.Context, in ConnectionInput) (Connection, error) {
	cfg, err := configText(in.Config)
	if err != nil {
		return Connection{}, err
	}
	st, err := stateText(in.State)
	if err != nil {
		return Connection{}, err
	}
	id := store.NewID(store.PrefixConnection)
	now := store.Millis(s.now())
	_, err = s.db.ExecContext(ctx,
		`INSERT INTO connections (id, name, kind, base_url, config, driver_state, handle, private_key, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, in.Name, string(in.Kind), in.BaseURL, cfg, st, in.Handle, s.box.Seal(in.Secret, keyAAD(id)), now, now)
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

// UpdateConnection applies p. A new secret is sealed for this row. A
// change of the base URL or the config resets the driver state.
func (s *Store) UpdateConnection(ctx context.Context, id string, p ConnectionPatch) (Connection, error) {
	err := s.db.Tx(ctx, func(tx *sql.Tx) error {
		cur, err := scanConnection(tx.QueryRowContext(ctx, `SELECT `+connectionCols+` FROM connections WHERE id = ?`, id))
		if errors.Is(err, sql.ErrNoRows) {
			return ErrConnectionNotFound
		}
		if err != nil {
			return err
		}
		sets, args := []string{}, []any{}
		add := func(col string, v any) { sets = append(sets, col+" = ?"); args = append(args, v) }
		reset := false
		if p.Name != nil {
			add("name", *p.Name)
		}
		if p.BaseURL != nil {
			add("base_url", *p.BaseURL)
			reset = reset || *p.BaseURL != cur.BaseURL
		}
		if p.Config != nil {
			cfg, err := configText(*p.Config)
			if err != nil {
				return err
			}
			add("config", cfg)
			reset = reset || !maps.Equal(*p.Config, cur.Config)
		}
		if p.Handle != nil {
			add("handle", *p.Handle)
		}
		if p.Secret != nil {
			add("private_key", s.box.Seal(p.Secret, keyAAD(id)))
		}
		// Another host or other settings mean another account on the
		// platform; what the driver cached (installation ids, a slug)
		// belongs to the old one and would mint tokens for it.
		if reset {
			add("driver_state", "{}")
		}
		add("updated_at", store.Millis(s.now()))
		args = append(args, id)
		_, err = tx.ExecContext(ctx, `UPDATE connections SET `+strings.Join(sets, ", ")+` WHERE id = ?`, args...)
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

// UpdateState replaces the driver state of connection id with what fn
// makes of the stored one, in one transaction, so the driver's writers
// (installation ids, a slug) never lose each other's change. It does not
// bump updated_at: the Factory rebuilds a Forge when updated_at changes,
// and this write comes from that Forge itself.
func (s *Store) UpdateState(ctx context.Context, id string, fn func(old json.RawMessage) (json.RawMessage, error)) error {
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		var old string
		err := tx.QueryRowContext(ctx, `SELECT driver_state FROM connections WHERE id = ?`, id).Scan(&old)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrConnectionNotFound
		}
		if err != nil {
			return fmt.Errorf("forge: read driver state: %w", err)
		}
		next, err := fn(json.RawMessage(cmp.Or(old, "{}")))
		if err != nil {
			return err
		}
		st, err := stateText(next)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE connections SET driver_state = ? WHERE id = ?`, st, id); err != nil {
			return fmt.Errorf("forge: save driver state: %w", err)
		}
		return nil
	})
}

// ConnectionVerification is the stored outcome of a connection's last
// self-check (Forge.VerifyConnection).
type ConnectionVerification struct {
	Checks []Check
	At     time.Time
	// Current is false when the address, config or secret changed after
	// the check, so the result describes settings that are gone.
	Current bool
}

type storedVerification struct {
	Checks []Check `json:"checks"`
	At     int64   `json:"at"`
	Config string  `json:"config"`
}

// verificationConfig fingerprints what a check of the connection used. The
// sealed secret is enough to notice a new one without opening it.
func verificationConfig(ctx context.Context, q store.Querier, id string) (string, error) {
	var base, cfg, sealed string
	err := q.QueryRowContext(ctx, `SELECT base_url, config, private_key FROM connections WHERE id = ?`, id).Scan(&base, &cfg, &sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrConnectionNotFound
	}
	if err != nil {
		return "", err
	}
	h := sha256.Sum256([]byte(base + "\x00" + cfg + "\x00" + sealed))
	return hex.EncodeToString(h[:]), nil
}

// RecordVerification stores checks as connection c's last verification. c
// is the connection as it was read before the checks ran: when the row
// changed since, the result is stored as stale right away.
func (s *Store) RecordVerification(ctx context.Context, c Connection, checks []Check) error {
	cfg, err := configText(c.Config)
	if err != nil {
		return err
	}
	cfg = c.BaseURL + "\x00" + cfg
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

// secret opens the sealed secret of connection id.
func (s *Store) secret(ctx context.Context, id string) ([]byte, error) {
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
		return nil, fmt.Errorf("forge: connection %s: secret: %w", id, err)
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
	return deleteRepository(ctx, s.db, id)
}

// DeleteRepositoryTx is DeleteRepository inside the caller's transaction,
// so taking a repository out of every workflow and deleting it commit
// together or not at all.
func (s *Store) DeleteRepositoryTx(ctx context.Context, tx *sql.Tx, id string) error {
	return deleteRepository(ctx, tx, id)
}

// DeleteRepositoryIfUnused deletes a repository only while no workflow
// listens to it, decided by the delete statement itself, so a workflow saved
// on it in the meantime keeps it (its listening rows would go with it).
// workflow_repositories belongs to the engine and is only read here.
func (s *Store) DeleteRepositoryIfUnused(ctx context.Context, id string) (bool, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM repositories WHERE id = ?
		AND NOT EXISTS (SELECT 1 FROM workflow_repositories WHERE repository_id = ?)`, id, id)
	if err != nil {
		return false, fmt.Errorf("forge: delete repository: %w", err)
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func deleteRepository(ctx context.Context, q store.Querier, id string) error {
	res, err := q.ExecContext(ctx, `DELETE FROM repositories WHERE id = ?`, id)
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
