package legacyimport

import (
	"context"
	"slices"

	"github.com/robertjndw/oakestra-oakassistant/internal/store"
)

// Report is what the import did, stored as the setting
// store.SettingLegacyImport in the import's transaction and shown by the
// admin API.
type Report struct {
	// At is when the import ran (unix milliseconds).
	At int64 `json:"at"`
	// Workflows are the workflows it created.
	Workflows []ReportWorkflow `json:"workflows"`
	// WaitingRuns counts fix runs that became waiting runs; EndedRuns those
	// that were planning or implementing and ended with a note on the plan
	// comment; HandledItems the runs recorded so that an issue or head
	// the features handled is not handled again.
	WaitingRuns  int `json:"waiting_runs"`
	EndedRuns    int `json:"ended_runs"`
	HandledItems int `json:"handled_items"`
	// CancelledJobs counts the features' jobs that were still active.
	CancelledJobs int `json:"cancelled_jobs"`
	// Problems are what could not be imported, each a sentence.
	Problems []Problem `json:"problems"`
}

// ReportWorkflow is one workflow the import created: which feature, in
// which mode, for which repositories (ids).
type ReportWorkflow struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Feature      string   `json:"feature"`
	Mode         string   `json:"mode"`
	Repositories []string `json:"repositories"`
}

// Problem is something the import left out, with the repository and
// feature it concerns ("" when it concerns no single one).
type Problem struct {
	RepositoryID string `json:"repository_id,omitempty"`
	Repository   string `json:"repository,omitempty"`
	Feature      string `json:"feature,omitempty"`
	Issue        int    `json:"issue,omitempty"`
	Message      string `json:"message"`
}

// Load returns the stored report; ok is false before the import ran.
func Load(ctx context.Context, q store.Querier) (Report, bool, error) {
	return store.GetSettingAs[Report](ctx, q, store.SettingLegacyImport)
}

// FeatureOf returns the feature the workflow replaced on the repository,
// "" when the import did not create it for that repository. Outcomes the
// feature collected there belong to the workflow's statistics.
func (r Report) FeatureOf(workflowID, repoID string) string {
	for _, w := range r.Workflows {
		if w.ID != workflowID {
			continue
		}
		if slices.Contains(w.Repositories, repoID) {
			return w.Feature
		}
	}
	return ""
}
