package jobs

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/store"
)

// featuresOwner is the owner the fixed features' jobs carry, the default
// of jobs.owner for rows from before owners existed. Their rows stay
// readable after the features were removed.
const featuresOwner = "features"

// FeatureOutcomes returns the checked outcomes of the jobs of feature on
// repository repoID that published for real at or after since, oldest
// first. The fixed features stored them on their jobs before workflows
// replaced them; the statistics of the workflow that took over add them
// to its own, so the numbers collected so far stay.
func (m *Manager) FeatureOutcomes(ctx context.Context, repoID, feature string, since time.Time) ([]json.RawMessage, error) {
	rows, err := m.o.DB.QueryContext(ctx, `SELECT outcome_check FROM jobs
		WHERE repository_id = ? AND feature = ? AND owner = ? AND published_mode != '' AND finished_at >= ?
		  AND outcome_check IS NOT NULL
		ORDER BY finished_at, id`, repoID, feature, featuresOwner, store.Millis(since))
	if err != nil {
		return nil, fmt.Errorf("jobs: feature outcomes: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := []json.RawMessage{}
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, json.RawMessage(s))
	}
	return out, rows.Err()
}
