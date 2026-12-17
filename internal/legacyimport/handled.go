package legacyimport

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/engine"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
)

// An item or head the features handled must not be handled again by the
// workflow that replaces them. The features' jobs.dedupe_key ends in the
// trigger's key; the engine's runs.dedupe_key ends in the trigger's
// once_per scope. They line up like this:
//
//	pr_review       <head sha>                -> head:<head sha>
//	issue_triage    auto (opened, reopened)   -> item
//	bug_enrichment  bug (label, follow-up)    -> item
//	any feature     <event kind>:<id>         -> event:<repository id>/<event kind>:<id>
//	                (commands, assignments; the engine's trigger id is the
//	                repository id, "/", and forge.Event.TriggerID)
//	any feature     manual:<time>             -> nothing (an admin's run has a
//	                fresh key either way)
//	fix_issue       implement:<n>, feedback:* -> nothing (phases of a fix run,
//	                which a fix run carries over)
//
// So each job the features ran for real becomes a run of the replacing
// workflow under the matching key, in the job's state (a job the import
// cancels is a cancelled run). A trigger the poller delivers again then
// finds the key taken: a done run is never run again, and a failed or
// cancelled one only by a person's command or a review request, exactly
// as the features treated a job under the same key.

// legacyJob is a job of the fixed features.
type legacyJob struct {
	id, repoID, feature, key, state, kind, title, url string
	number                                            int
	created, finished                                 int64
}

func readLegacyJobs(ctx context.Context, q store.Querier) ([]legacyJob, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, repository_id, feature, dedupe_key, state, subject_kind, subject_title,
		subject_url, number, created_at, COALESCE(finished_at, 0) FROM jobs
		WHERE owner = 'features' AND dry_run = 0 ORDER BY created_at, id`)
	if err != nil {
		return nil, fmt.Errorf("legacyimport: read jobs: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []legacyJob
	for rows.Next() {
		var j legacyJob
		var finished sql.NullInt64
		if err := rows.Scan(&j.id, &j.repoID, &j.feature, &j.key, &j.state, &j.kind, &j.title, &j.url, &j.number,
			&j.created, &finished); err != nil {
			return nil, err
		}
		j.finished = finished.Int64
		j.key = lastKeyPart(j.key)
		out = append(out, j)
	}
	return out, rows.Err()
}

// eventKinds are the forge events a trigger key can start with.
var eventKinds = map[forge.EventKind]bool{
	forge.EventIssueOpened: true, forge.EventIssueReopened: true, forge.EventIssueUpdated: true, forge.EventIssueClosed: true,
	forge.EventIssueAssigned: true, forge.EventPullOpened: true, forge.EventPullReopened: true, forge.EventPullHeadChanged: true,
	forge.EventPullReviewRequested: true, forge.EventPullReadyForReview: true, forge.EventPullUpdated: true,
	forge.EventPullClosed: true, forge.EventCommentCreated: true,
}

// scopeOf maps a job's trigger key to the run scope of the workflow that
// replaces its feature, "" when no trigger of the workflow can make it.
func scopeOf(feature, repoID, key string) string {
	if key == "" || strings.HasPrefix(key, "manual:") {
		return ""
	}
	if kind, _, ok := strings.Cut(key, ":"); ok && eventKinds[forge.EventKind(kind)] {
		return "event:" + repoID + "/" + key
	}
	switch {
	case feature == FeatureReview:
		return "head:" + key
	case feature == FeatureTriage && key == "auto", feature == FeatureEnrich && key == "bug":
		return "item"
	}
	return ""
}

var featureLabels = map[string]string{
	FeatureReview: "pull request review",
	FeatureTriage: "issue triage",
	FeatureEnrich: "bug enrichment",
	FeatureFix:    "fix issue",
}

// handledRuns are the runs that record what the features handled.
func (p *plan) handledRuns(jobs []legacyJob, now time.Time) []engine.ImportRun {
	var out []engine.ImportRun
	for _, j := range jobs {
		g := p.byRepo[j.feature][j.repoID]
		r, ok := p.byID[j.repoID]
		if g == nil || !ok || g.index < 0 {
			continue
		}
		scope := scopeOf(j.feature, j.repoID, j.key)
		if scope == "" {
			continue
		}
		state := j.state
		switch state {
		case "done", "failed", "cancelled":
		default:
			// The import cancels the job in the same transaction.
			state = engine.StateCancelled
		}
		subject := forge.IssueSubject(j.number)
		if j.kind == "pull" {
			subject = forge.PullSubject(j.number)
		}
		ended := store.FromMillis(j.finished)
		if j.finished == 0 {
			ended = now
		}
		out = append(out, engine.ImportRun{Workflow: g.index, RepositoryID: j.repoID, Subject: subject, Scope: scope,
			State: state, Outcome: engine.OutcomeImported,
			Reason: fmt.Sprintf("The %s feature handled this before workflows replaced it (job %s).", featureLabels[j.feature], j.id),
			Item:   map[string]any{"kind": j.kind, "number": int64(j.number), "title": j.title, "url": j.url, "repository": r.ref},
			Event:  map[string]any{}, CreatedAt: store.FromMillis(j.created), EndedAt: ended})
	}
	return out
}
