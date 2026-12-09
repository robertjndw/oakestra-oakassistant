package llm

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/store"
)

// Errors of EndpointStore.
var (
	ErrEndpointNotFound = errors.New("llm: endpoint not found")
	// ErrEndpointExists: another endpoint has the name.
	ErrEndpointExists = errors.New("llm: an endpoint with this name exists already")
	// ErrEndpointInUse: a repository still names the endpoint.
	ErrEndpointInUse = errors.New("llm: endpoint is still used by repositories")
)

// Endpoint is a stored endpoint. The API key is not part of it: HasAPIKey
// says whether one is stored, and only Resolve and Verify open it.
type Endpoint struct {
	ID           string
	Name         string
	BaseURL      string
	HasAPIKey    bool
	DefaultModel string
	// FeatureModels overrides DefaultModel per feature id.
	FeatureModels map[string]string
	IsDefault     bool
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

// EndpointInput creates an endpoint. The first endpoint becomes the default
// whatever MakeDefault says, so a fresh install always resolves.
type EndpointInput struct {
	Name          string
	BaseURL       string
	APIKey        string
	DefaultModel  string
	FeatureModels map[string]string
	MakeDefault   bool
}

// EndpointPatch changes an endpoint; nil fields stay as they are. A pointer
// to "" in APIKey removes the stored key. MakeDefault only ever sets the
// default: an endpoint stops being the default when another becomes one.
type EndpointPatch struct {
	Name          *string
	BaseURL       *string
	APIKey        *string
	DefaultModel  *string
	FeatureModels map[string]string
	// SetFeatureModels distinguishes "leave them" from "clear them" for a
	// nil or empty FeatureModels.
	SetFeatureModels bool
	MakeDefault      bool
}

// EndpointStore owns the llm_endpoints table.
type EndpointStore struct {
	db  *store.DB
	box *store.SecretBox
}

// NewEndpointStore returns a store sealing API keys with box.
func NewEndpointStore(db *store.DB, box *store.SecretBox) *EndpointStore {
	return &EndpointStore{db: db, box: box}
}

// keyAAD binds a sealed key to its row, so one copied to another row does
// not open there.
func keyAAD(id string) string { return "llm_endpoints.api_key:" + id }

const endpointColumns = `id, name, base_url, api_key, default_model, feature_models, is_default, created_at, updated_at`

type rowScanner interface{ Scan(...any) error }

func scanEndpoint(row rowScanner) (Endpoint, string, error) {
	var (
		e                    Endpoint
		sealed, models       string
		isDefault            int
		createdAt, updatedAt int64
	)
	if err := row.Scan(&e.ID, &e.Name, &e.BaseURL, &sealed, &e.DefaultModel, &models, &isDefault, &createdAt, &updatedAt); err != nil {
		return Endpoint{}, "", err
	}
	e.FeatureModels = map[string]string{}
	if err := json.Unmarshal([]byte(models), &e.FeatureModels); err != nil {
		return Endpoint{}, "", fmt.Errorf("llm: decode feature_models of %s: %w", e.ID, err)
	}
	e.HasAPIKey = sealed != ""
	e.IsDefault = isDefault == 1
	e.CreatedAt, e.UpdatedAt = store.FromMillis(createdAt), store.FromMillis(updatedAt)
	return e, sealed, nil
}

func encodeModels(m map[string]string) string {
	if len(m) == 0 {
		return "{}"
	}
	raw, _ := json.Marshal(m) // a string map always marshals
	return string(raw)
}

func isUniqueViolation(err error) bool {
	return err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed")
}

// Create stores an endpoint.
func (s *EndpointStore) Create(ctx context.Context, in EndpointInput) (Endpoint, error) {
	id := store.NewID(store.PrefixLLMEndpoint)
	now := store.Millis(time.Now())
	sealed := s.box.Seal([]byte(in.APIKey), keyAAD(id))
	err := s.db.Tx(ctx, func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM llm_endpoints`).Scan(&n); err != nil {
			return err
		}
		makeDefault := in.MakeDefault || n == 0
		if makeDefault {
			if _, err := tx.ExecContext(ctx, `UPDATE llm_endpoints SET is_default = 0 WHERE is_default = 1`); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx,
			`INSERT INTO llm_endpoints (`+endpointColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			id, in.Name, in.BaseURL, sealed, in.DefaultModel, encodeModels(in.FeatureModels), boolInt(makeDefault), now, now)
		return err
	})
	if isUniqueViolation(err) {
		return Endpoint{}, ErrEndpointExists
	}
	if err != nil {
		return Endpoint{}, fmt.Errorf("llm: create endpoint: %w", err)
	}
	return s.Get(ctx, id)
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// Get returns one endpoint.
func (s *EndpointStore) Get(ctx context.Context, id string) (Endpoint, error) {
	e, _, err := s.getSealed(ctx, s.db, id)
	return e, err
}

func (s *EndpointStore) getSealed(ctx context.Context, q store.Querier, id string) (Endpoint, string, error) {
	e, sealed, err := scanEndpoint(q.QueryRowContext(ctx, `SELECT `+endpointColumns+` FROM llm_endpoints WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Endpoint{}, "", ErrEndpointNotFound
	}
	if err != nil {
		return Endpoint{}, "", fmt.Errorf("llm: get endpoint: %w", err)
	}
	return e, sealed, nil
}

// Default returns the default endpoint, or ErrNoEndpoint.
func (s *EndpointStore) Default(ctx context.Context) (Endpoint, error) {
	e, _, err := s.defaultSealed(ctx)
	return e, err
}

func (s *EndpointStore) defaultSealed(ctx context.Context) (Endpoint, string, error) {
	e, sealed, err := scanEndpoint(s.db.QueryRowContext(ctx, `SELECT `+endpointColumns+` FROM llm_endpoints WHERE is_default = 1`))
	if errors.Is(err, sql.ErrNoRows) {
		return Endpoint{}, "", ErrNoEndpoint
	}
	if err != nil {
		return Endpoint{}, "", fmt.Errorf("llm: get default endpoint: %w", err)
	}
	return e, sealed, nil
}

// List returns every endpoint, oldest first.
func (s *EndpointStore) List(ctx context.Context) ([]Endpoint, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+endpointColumns+` FROM llm_endpoints ORDER BY created_at, rowid`)
	if err != nil {
		return nil, fmt.Errorf("llm: list endpoints: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []Endpoint
	for rows.Next() {
		e, _, err := scanEndpoint(rows)
		if err != nil {
			return nil, fmt.Errorf("llm: list endpoints: %w", err)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// Update applies p and returns the new state.
func (s *EndpointStore) Update(ctx context.Context, id string, p EndpointPatch) (Endpoint, error) {
	err := s.db.Tx(ctx, func(tx *sql.Tx) error {
		cur, sealed, err := s.getSealed(ctx, tx, id)
		if err != nil {
			return err
		}
		if p.Name != nil {
			cur.Name = *p.Name
		}
		if p.BaseURL != nil {
			cur.BaseURL = *p.BaseURL
		}
		if p.DefaultModel != nil {
			cur.DefaultModel = *p.DefaultModel
		}
		if p.SetFeatureModels {
			cur.FeatureModels = p.FeatureModels
		}
		if p.APIKey != nil {
			sealed = s.box.Seal([]byte(*p.APIKey), keyAAD(id))
		}
		if p.MakeDefault && !cur.IsDefault {
			if _, err := tx.ExecContext(ctx, `UPDATE llm_endpoints SET is_default = 0 WHERE is_default = 1`); err != nil {
				return err
			}
			cur.IsDefault = true
		}
		_, err = tx.ExecContext(ctx,
			`UPDATE llm_endpoints SET name = ?, base_url = ?, api_key = ?, default_model = ?, feature_models = ?, is_default = ?, updated_at = ? WHERE id = ?`,
			cur.Name, cur.BaseURL, sealed, cur.DefaultModel, encodeModels(cur.FeatureModels), boolInt(cur.IsDefault), store.Millis(time.Now()), id)
		return err
	})
	switch {
	case errors.Is(err, ErrEndpointNotFound):
		return Endpoint{}, err
	case isUniqueViolation(err):
		return Endpoint{}, ErrEndpointExists
	case err != nil:
		return Endpoint{}, fmt.Errorf("llm: update endpoint: %w", err)
	}
	return s.Get(ctx, id)
}

// Delete removes an endpoint unless a repository names it. Deleting the
// default promotes the oldest remaining endpoint, so repositories without
// their own keep resolving.
func (s *EndpointStore) Delete(ctx context.Context, id string) error {
	err := s.db.Tx(ctx, func(tx *sql.Tx) error {
		e, _, err := s.getSealed(ctx, tx, id)
		if err != nil {
			return err
		}
		var used int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM repositories WHERE llm_endpoint_id = ?`, id).Scan(&used); err != nil {
			return err
		}
		if used > 0 {
			return ErrEndpointInUse
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM llm_endpoints WHERE id = ?`, id); err != nil {
			return err
		}
		if e.IsDefault {
			// rowid breaks ties within a millisecond, where the random part
			// of the ids says nothing about which came first.
			_, err = tx.ExecContext(ctx, `UPDATE llm_endpoints SET is_default = 1
				WHERE id = (SELECT id FROM llm_endpoints ORDER BY created_at, rowid LIMIT 1)`)
		}
		return err
	})
	if errors.Is(err, ErrEndpointNotFound) || errors.Is(err, ErrEndpointInUse) {
		return err
	}
	if err != nil {
		return fmt.Errorf("llm: delete endpoint: %w", err)
	}
	return nil
}

// Config opens the key of endpoint id and returns the client configuration
// for model ("" means the endpoint's default model).
func (s *EndpointStore) Config(ctx context.Context, id, model string) (Config, error) {
	e, sealed, err := s.getSealed(ctx, s.db, id)
	if err != nil {
		return Config{}, err
	}
	return s.config(e, sealed, model)
}

func (s *EndpointStore) config(e Endpoint, sealed, model string) (Config, error) {
	key, err := s.box.Open(sealed, keyAAD(e.ID))
	if err != nil {
		return Config{}, err
	}
	if model == "" {
		model = e.DefaultModel
	}
	return Config{BaseURL: e.BaseURL, APIKey: string(key), Model: model}, nil
}
