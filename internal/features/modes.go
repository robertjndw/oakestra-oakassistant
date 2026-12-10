package features

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/store"
)

// Modes returns the mode of every known feature on a repository, with
// DefaultMode for features that have no row. Rows of features that are
// no longer known are left out.
func (r *Registry) Modes(ctx context.Context, q store.Querier, repositoryID string) (map[string]Mode, error) {
	all, err := ModesAll(ctx, q)
	if err != nil {
		return nil, err
	}
	return r.ForRepository(all[repositoryID]), nil
}

// ModesAll returns the stored modes of every repository, keyed by
// repository id; features without a row are missing. Use ForRepository
// to fill in the defaults.
func ModesAll(ctx context.Context, q store.Querier) (map[string]map[string]Mode, error) {
	rows, err := q.QueryContext(ctx, `SELECT repository_id, feature, mode FROM repo_features`)
	if err != nil {
		return nil, fmt.Errorf("features: list modes: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]map[string]Mode{}
	for rows.Next() {
		var repo, feature, mode string
		if err := rows.Scan(&repo, &feature, &mode); err != nil {
			return nil, err
		}
		if out[repo] == nil {
			out[repo] = map[string]Mode{}
		}
		out[repo][feature] = Mode(mode)
	}
	return out, rows.Err()
}

// ForRepository fills in DefaultMode for every known feature missing in
// stored (one repository's entry of ModesAll).
func (r *Registry) ForRepository(stored map[string]Mode) map[string]Mode {
	out := make(map[string]Mode, len(r.order))
	for _, f := range r.order {
		id := f.Info().ID
		m, ok := stored[id]
		if !ok || !m.Valid() {
			m = DefaultMode
		}
		out[id] = m
	}
	return out
}

// SetModes stores modes for a repository. q is usually the transaction
// that also wrote the repository.
func (r *Registry) SetModes(ctx context.Context, q store.Querier, repositoryID string, modes map[string]Mode) error {
	now := store.Millis(time.Now())
	for id, m := range modes {
		if err := r.ValidateMode(id, m); err != nil {
			return err
		}
		_, err := q.ExecContext(ctx,
			`INSERT INTO repo_features (repository_id, feature, mode, updated_at) VALUES (?, ?, ?, ?)
			 ON CONFLICT (repository_id, feature) DO UPDATE SET mode = excluded.mode, updated_at = excluded.updated_at`,
			repositoryID, id, string(m), now)
		if err != nil {
			return fmt.Errorf("features: set mode: %w", err)
		}
	}
	return nil
}

// Setting returns the mode and options of one feature on a repository,
// with the defaults when there is no row. Options is never empty.
func (r *Registry) Setting(ctx context.Context, q store.Querier, repositoryID, id string) (Mode, json.RawMessage, error) {
	var mode, opts string
	err := q.QueryRowContext(ctx, `SELECT mode, options FROM repo_features WHERE repository_id = ? AND feature = ?`,
		repositoryID, id).Scan(&mode, &opts)
	if errors.Is(err, sql.ErrNoRows) {
		return DefaultMode, json.RawMessage(`{}`), nil
	}
	if err != nil {
		return "", nil, fmt.Errorf("features: get setting: %w", err)
	}
	m := Mode(mode)
	if !m.Valid() {
		m = DefaultMode
	}
	if opts == "" || !json.Valid([]byte(opts)) {
		opts = "{}"
	}
	return m, json.RawMessage(opts), nil
}

// SetOptions validates a feature's options (a JSON object, checked by the
// feature's ValidateOptions) and stores them compacted for a repository,
// keeping its mode.
func (r *Registry) SetOptions(ctx context.Context, q store.Querier, repositoryID, id string, options json.RawMessage) error {
	if err := r.ValidateOptions(id, options); err != nil {
		return err
	}
	var buf bytes.Buffer
	if err := json.Compact(&buf, options); err != nil {
		return err
	}
	options = buf.Bytes()
	_, err := q.ExecContext(ctx,
		`INSERT INTO repo_features (repository_id, feature, mode, options, updated_at) VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT (repository_id, feature) DO UPDATE SET options = excluded.options, updated_at = excluded.updated_at`,
		repositoryID, id, string(DefaultMode), string(options), store.Millis(time.Now()))
	if err != nil {
		return fmt.Errorf("features: set options: %w", err)
	}
	return nil
}

// FeatureSetting is the mode and options of one feature on a repository.
type FeatureSetting struct {
	Mode    Mode
	Options json.RawMessage
}

// SettingsAll returns the stored settings of every repository, keyed by
// repository id and feature; features without a row are missing. Use
// SettingsForRepository to fill in the defaults.
func SettingsAll(ctx context.Context, q store.Querier) (map[string]map[string]FeatureSetting, error) {
	rows, err := q.QueryContext(ctx, `SELECT repository_id, feature, mode, options FROM repo_features`)
	if err != nil {
		return nil, fmt.Errorf("features: list settings: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]map[string]FeatureSetting{}
	for rows.Next() {
		var repo, feature, mode, opts string
		if err := rows.Scan(&repo, &feature, &mode, &opts); err != nil {
			return nil, err
		}
		if out[repo] == nil {
			out[repo] = map[string]FeatureSetting{}
		}
		out[repo][feature] = FeatureSetting{Mode: Mode(mode), Options: json.RawMessage(opts)}
	}
	return out, rows.Err()
}

// SettingsForRepository fills in DefaultMode and an empty options object
// for every known feature missing in stored (one repository's entry of
// SettingsAll), and drops rows of unknown features.
func (r *Registry) SettingsForRepository(stored map[string]FeatureSetting) map[string]FeatureSetting {
	out := make(map[string]FeatureSetting, len(r.order))
	for _, f := range r.order {
		id := f.Info().ID
		s := stored[id]
		if !s.Mode.Valid() {
			s.Mode = DefaultMode
		}
		if len(s.Options) == 0 || !json.Valid(s.Options) {
			s.Options = json.RawMessage(`{}`)
		}
		out[id] = s
	}
	return out
}

// Settings returns the settings of every known feature on a repository,
// defaults filled in.
func (r *Registry) Settings(ctx context.Context, q store.Querier, repositoryID string) (map[string]FeatureSetting, error) {
	all, err := SettingsAll(ctx, q)
	if err != nil {
		return nil, err
	}
	return r.SettingsForRepository(all[repositoryID]), nil
}
