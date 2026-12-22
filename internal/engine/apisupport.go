package engine

import (
	"context"
	"encoding/json"

	"github.com/robertjndw/oakestra-oakassistant/internal/steps"
)

// RepositoryIDs lists the repositories the workflow's current version
// listens to, resolved when it was saved.
func (e *Engine) RepositoryIDs(ctx context.Context, workflowID string) ([]string, error) {
	return queryIDs(ctx, e.o.DB, `SELECT repository_id FROM workflow_repositories WHERE workflow_id = ?
		ORDER BY repository_id`, workflowID)
}

// ListeningWorkflow is a workflow as the list of repositories shows it.
type ListeningWorkflow struct {
	RepositoryID string
	ID, Name     string
	Enabled      bool
}

// ListeningWorkflows lists which workflows listen to which repositories, by
// workflow name, in one query and without their definitions.
func (e *Engine) ListeningWorkflows(ctx context.Context) ([]ListeningWorkflow, error) {
	rows, err := e.o.DB.QueryContext(ctx, `SELECT wr.repository_id, w.id, w.name, w.enabled
		FROM workflow_repositories wr JOIN workflows w ON w.id = wr.workflow_id
		WHERE w.deleted_at IS NULL ORDER BY w.name COLLATE NOCASE, w.id, wr.repository_id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []ListeningWorkflow
	for rows.Next() {
		var l ListeningWorkflow
		if err := rows.Scan(&l.RepositoryID, &l.ID, &l.Name, &l.Enabled); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// SummarizeOutcomes aggregates outcomes with the step type uses; ok is
// false for a step type without outcome checks. The admin API summarizes
// each window of OutcomeWindows with it.
func (e *Engine) SummarizeOutcomes(uses string, outcomes []json.RawMessage) (summary json.RawMessage, ok bool, err error) {
	c, ok := e.impl(uses).(steps.OutcomeChecker)
	if !ok {
		return nil, false, nil
	}
	summary, err = c.SummarizeOutcomes(outcomes)
	return summary, true, err
}
