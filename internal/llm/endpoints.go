package llm

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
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
	// ErrDecisionsOnlyDefault: an endpoint without a chat model cannot be
	// the default, which every repository without its own chats with.
	ErrDecisionsOnlyDefault = errors.New("llm: an endpoint without a chat model cannot be the default")
	// ErrDecisionsOnlyInUse: an endpoint repositories chat with cannot lose
	// its chat model.
	ErrDecisionsOnlyInUse = errors.New("llm: repositories chat with this endpoint, so it needs a chat model")
	// ErrNoModel: an endpoint needs a chat model, a decision model or both.
	ErrNoModel = errors.New("llm: an endpoint needs a chat model or a decision model")
)

// Endpoint is a stored endpoint. The API key is not part of it: HasAPIKey
// says whether one is stored, and only Resolve and Verify open it.
type Endpoint struct {
	ID        string
	Name      string
	BaseURL   string
	HasAPIKey bool
	// DefaultModel is the chat model; "" for a decisions-only endpoint.
	DefaultModel string
	// KitModels overrides DefaultModel per kit id.
	KitModels map[string]string
	IsDefault bool
	// DecisionModel is the structured decision model this endpoint serves,
	// "" for none. At most one endpoint has one.
	DecisionModel string
	// DecisionAPI is the route the last decision check found working
	// (DecisionAPISystemOne or DecisionAPIDecisions), "" until one did. It
	// is cleared when the address, key or decision model changes.
	DecisionAPI string
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// ServesChat reports whether the endpoint has a chat model. One without is
// a decisions-only server: never the default, never a repository's
// endpoint, never resolved for a job's agent.
func (e Endpoint) ServesChat() bool { return e.DefaultModel != "" }

// EndpointInput creates an endpoint. The first endpoint becomes the default
// whatever MakeDefault says, so a fresh install always resolves.
type EndpointInput struct {
	Name         string
	BaseURL      string
	APIKey       string
	DefaultModel string
	KitModels    map[string]string
	// DecisionModel, when set, moves the decision model to this endpoint:
	// every other endpoint loses its own (see EndpointStore.Update).
	DecisionModel string
	MakeDefault   bool
}

// EndpointPatch changes an endpoint; nil fields stay as they are. A pointer
// to "" in APIKey removes the stored key. MakeDefault only ever sets the
// default: an endpoint stops being the default when another becomes one.
type EndpointPatch struct {
	Name         *string
	BaseURL      *string
	APIKey       *string
	DefaultModel *string
	KitModels    map[string]string
	// SetKitModels distinguishes "leave them" from "clear them" for a
	// nil or empty KitModels.
	SetKitModels bool
	// DecisionModel, when not nil, sets the decision model; "" removes it.
	DecisionModel *string
	MakeDefault   bool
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

const endpointColumns = `id, name, base_url, api_key, default_model, kit_models, is_default, decision_model, decision_api, created_at, updated_at`

type rowScanner interface{ Scan(...any) error }

func scanEndpoint(row rowScanner) (Endpoint, string, error) {
	var (
		e                    Endpoint
		sealed, models       string
		isDefault            int
		createdAt, updatedAt int64
	)
	if err := row.Scan(&e.ID, &e.Name, &e.BaseURL, &sealed, &e.DefaultModel, &models, &isDefault, &e.DecisionModel, &e.DecisionAPI, &createdAt, &updatedAt); err != nil {
		return Endpoint{}, "", err
	}
	e.KitModels = map[string]string{}
	if err := json.Unmarshal([]byte(models), &e.KitModels); err != nil {
		return Endpoint{}, "", fmt.Errorf("llm: decode kit_models of %s: %w", e.ID, err)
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

// Create stores an endpoint. It needs a chat model, a decision model or
// both; one without a chat model cannot be the default.
func (s *EndpointStore) Create(ctx context.Context, in EndpointInput) (Endpoint, error) {
	switch {
	case in.DefaultModel == "" && in.DecisionModel == "":
		return Endpoint{}, ErrNoModel
	case in.DefaultModel == "" && in.MakeDefault:
		return Endpoint{}, ErrDecisionsOnlyDefault
	}
	id := store.NewID(store.PrefixLLMEndpoint)
	now := store.Millis(time.Now())
	sealed := s.box.Seal([]byte(in.APIKey), keyAAD(id))
	err := s.db.Tx(ctx, func(tx *sql.Tx) error {
		// Counting defaults rather than rows: a decisions-only endpoint
		// created first does not become the default, so the first chat
		// endpoint after it has to.
		var defaults int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM llm_endpoints WHERE is_default = 1`).Scan(&defaults); err != nil {
			return err
		}
		makeDefault := (in.MakeDefault || defaults == 0) && in.DefaultModel != ""
		if makeDefault {
			if _, err := tx.ExecContext(ctx, `UPDATE llm_endpoints SET is_default = 0 WHERE is_default = 1`); err != nil {
				return err
			}
		}
		if in.DecisionModel != "" {
			if err := takeDecisionModel(ctx, tx, id); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx,
			`INSERT INTO llm_endpoints (`+endpointColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, '', ?, ?)`,
			id, in.Name, in.BaseURL, sealed, in.DefaultModel, encodeModels(in.KitModels), makeDefault, in.DecisionModel, now, now)
		return err
	})
	if store.IsUniqueViolation(err) {
		return Endpoint{}, ErrEndpointExists
	}
	if err != nil {
		return Endpoint{}, fmt.Errorf("llm: create endpoint: %w", err)
	}
	return s.Get(ctx, id)
}

// takeDecisionModel removes the decision model from every endpoint but
// keep, so keep can have the only one. A decisions-only endpoint that loses
// it is deleted: it has nothing left to serve, and the setup dialog's
// "Change" would otherwise leave an endpoint with no model at all behind.
// No repository can name such an endpoint, so nothing points at it.
func takeDecisionModel(ctx context.Context, tx *sql.Tx, keep string) error {
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM llm_endpoints WHERE id != ? AND decision_model != '' AND default_model = ''`, keep); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx,
		`UPDATE llm_endpoints SET decision_model = '', decision_api = '', decision_verification = '' WHERE id != ? AND decision_model != ''`, keep)
	return err
}

// Get returns one endpoint.
func (s *EndpointStore) Get(ctx context.Context, id string) (Endpoint, error) {
	e, _, err := s.getSealed(ctx, s.db, id)
	return e, err
}

func (s *EndpointStore) getSealed(ctx context.Context, q store.Querier, id string) (Endpoint, string, error) {
	return endpointWhere(ctx, q, "endpoint", ErrEndpointNotFound, `id = ?`, id)
}

// endpointWhere reads a single endpoint and its sealed key. where goes into
// the SQL as is, so it must be a constant. missing is returned when no row
// matches; what is used in other error messages.
func endpointWhere(ctx context.Context, q store.Querier, what string, missing error, where string, args ...any) (Endpoint, string, error) {
	e, sealed, err := scanEndpoint(q.QueryRowContext(ctx, `SELECT `+endpointColumns+` FROM llm_endpoints WHERE `+where, args...))
	if errors.Is(err, sql.ErrNoRows) {
		return Endpoint{}, "", missing
	}
	if err != nil {
		return Endpoint{}, "", fmt.Errorf("llm: get %s: %w", what, err)
	}
	return e, sealed, nil
}

// Default returns the default endpoint, or ErrNoEndpoint.
func (s *EndpointStore) Default(ctx context.Context) (Endpoint, error) {
	e, _, err := s.defaultSealed(ctx)
	return e, err
}

func (s *EndpointStore) defaultSealed(ctx context.Context) (Endpoint, string, error) {
	return endpointWhere(ctx, s.db, "default endpoint", ErrNoEndpoint, `is_default = 1`)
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

// Update applies p and returns the new state. Setting a decision model
// takes it from the endpoint that had it (see takeDecisionModel). An
// endpoint left without a chat model must not be the default or be named by
// a repository. A new address, key or decision model forgets which
// decision route worked, since that was learned for the old settings.
func (s *EndpointStore) Update(ctx context.Context, id string, p EndpointPatch) (Endpoint, error) {
	err := s.db.Tx(ctx, func(tx *sql.Tx) error {
		cur, sealed, err := s.getSealed(ctx, tx, id)
		if err != nil {
			return err
		}
		old := cur
		if p.Name != nil {
			cur.Name = *p.Name
		}
		if p.BaseURL != nil {
			cur.BaseURL = *p.BaseURL
		}
		if p.DefaultModel != nil {
			cur.DefaultModel = *p.DefaultModel
		}
		if p.SetKitModels {
			cur.KitModels = p.KitModels
		}
		if p.DecisionModel != nil {
			cur.DecisionModel = *p.DecisionModel
		}
		if p.APIKey != nil {
			sealed = s.box.Seal([]byte(*p.APIKey), keyAAD(id))
		}
		if cur.DefaultModel == "" && cur.DecisionModel == "" {
			return ErrNoModel
		}
		if !cur.ServesChat() {
			if cur.IsDefault || p.MakeDefault {
				return ErrDecisionsOnlyDefault
			}
			var used int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM repositories WHERE llm_endpoint_id = ?`, id).Scan(&used); err != nil {
				return err
			}
			if used > 0 {
				return ErrDecisionsOnlyInUse
			}
		}
		if p.MakeDefault && !cur.IsDefault {
			if _, err := tx.ExecContext(ctx, `UPDATE llm_endpoints SET is_default = 0 WHERE is_default = 1`); err != nil {
				return err
			}
			cur.IsDefault = true
		}
		// A decisions-only endpoint created first is not the default, so
		// when one gains a chat model there may be no default at all; the
		// same rule as Create then makes it the default.
		if cur.ServesChat() && !cur.IsDefault {
			var defaults int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM llm_endpoints WHERE is_default = 1`).Scan(&defaults); err != nil {
				return err
			}
			cur.IsDefault = defaults == 0
		}
		if cur.DecisionModel != "" {
			if err := takeDecisionModel(ctx, tx, id); err != nil {
				return err
			}
		}
		if cur.BaseURL != old.BaseURL || p.APIKey != nil || cur.DecisionModel != old.DecisionModel {
			cur.DecisionAPI = ""
		}
		_, err = tx.ExecContext(ctx,
			`UPDATE llm_endpoints SET name = ?, base_url = ?, api_key = ?, default_model = ?, kit_models = ?, is_default = ?,
				decision_model = ?, decision_api = ?, updated_at = ? WHERE id = ?`,
			cur.Name, cur.BaseURL, sealed, cur.DefaultModel, encodeModels(cur.KitModels), cur.IsDefault,
			cur.DecisionModel, cur.DecisionAPI, store.Millis(time.Now()), id)
		return err
	})
	switch {
	case errors.Is(err, ErrEndpointNotFound), errors.Is(err, ErrNoModel),
		errors.Is(err, ErrDecisionsOnlyDefault), errors.Is(err, ErrDecisionsOnlyInUse):
		return Endpoint{}, err
	case store.IsUniqueViolation(err):
		return Endpoint{}, ErrEndpointExists
	case err != nil:
		return Endpoint{}, fmt.Errorf("llm: update endpoint: %w", err)
	}
	return s.Get(ctx, id)
}

// Delete removes an endpoint unless a repository names it. Deleting the
// default promotes the oldest remaining endpoint with a chat model, so
// repositories without their own keep resolving.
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
				WHERE id = (SELECT id FROM llm_endpoints WHERE default_model != '' ORDER BY created_at, rowid LIMIT 1)`)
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
