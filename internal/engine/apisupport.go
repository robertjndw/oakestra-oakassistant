package engine

import (
	"context"
	"encoding/json"

	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
)

// RepositoryIDs lists the repositories the workflow's current version
// listens to, resolved when it was saved.
func (e *Engine) RepositoryIDs(ctx context.Context, workflowID string) ([]string, error) {
	rows, err := e.o.DB.QueryContext(ctx, `SELECT repository_id FROM workflow_repositories WHERE workflow_id = ?
		ORDER BY repository_id`, workflowID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// SummarizeOutcomes aggregates outcomes with the step type uses, as
// OutcomeSummaries does for a window; ok is false for a step type without
// outcome checks. The admin API adds outcomes from before workflows (the
// features' jobs) to a window and summarizes them together.
func (e *Engine) SummarizeOutcomes(uses string, outcomes []json.RawMessage) (summary json.RawMessage, ok bool, err error) {
	c, ok := e.impl(uses).(steps.OutcomeChecker)
	if !ok {
		return nil, false, nil
	}
	summary, err = c.SummarizeOutcomes(outcomes)
	return summary, true, err
}
