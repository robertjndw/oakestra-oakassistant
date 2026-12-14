package fixissue

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/robertjndw/oakestra-oakassistant/internal/featurekit"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
)

// States of a run (fix_runs.state).
const (
	statePlanning   = "planning"
	stateAwaiting   = "awaiting_approval"
	stateImplement  = "implementing"
	statePROpen     = "pr_open"
	stateHandedOver = "handed_over"
	stateStopped    = "stopped"
	stateDone       = "done"
)

// run is one row of fix_runs.
type run struct {
	repositoryID   string
	issue          int
	state          string
	plan           string
	planCommentID  int64
	planRevision   int
	planPostedAt   int64
	approvedBy     string
	baseSHA        string
	branch         string
	commitSHA      string
	prNumber       int
	feedbackRounds int
	answered       []string
	feedbackKey    string
	status         string
	publishJobID   string
	jobCommitSHA   string
}

// building reports whether the run is past its plan and not over: work
// is being done or a pull request is open.
func (r run) building() bool {
	return r.state == stateImplement || r.state == statePROpen || r.state == stateHandedOver
}

// ended reports whether a new request starts the run over.
func (r run) ended() bool { return r.state == stateStopped || r.state == stateDone }

// planned decodes the stored plan; false when there is none.
func (r run) planned() (featurekit.FixPlan, bool) {
	var p featurekit.FixPlan
	if r.plan == "" || json.Unmarshal([]byte(r.plan), &p) != nil || strings.TrimSpace(p.CannotPlan) != "" {
		return featurekit.FixPlan{}, false
	}
	return p, true
}

const runColumns = `repository_id, issue, state, plan, plan_comment_id, plan_revision, plan_posted_at, approved_by,
	base_sha, branch, commit_sha, pr_number, feedback_rounds, answered, feedback_key, status, publish_job_id, job_commit_sha`

type scanner interface{ Scan(dest ...any) error }

func scanRun(s scanner) (run, error) {
	var r run
	var answered string
	err := s.Scan(&r.repositoryID, &r.issue, &r.state, &r.plan, &r.planCommentID, &r.planRevision, &r.planPostedAt,
		&r.approvedBy, &r.baseSHA, &r.branch, &r.commitSHA, &r.prNumber, &r.feedbackRounds, &answered, &r.feedbackKey,
		&r.status, &r.publishJobID, &r.jobCommitSHA)
	if err != nil {
		return run{}, err
	}
	// A damaged list only means feedback is answered once more.
	_ = json.Unmarshal([]byte(answered), &r.answered)
	return r, nil
}

func (f *Feature) one(ctx context.Context, where string, args ...any) (run, bool, error) {
	r, err := scanRun(f.DB.QueryRowContext(ctx, `SELECT `+runColumns+` FROM fix_runs WHERE `+where, args...))
	if errors.Is(err, sql.ErrNoRows) {
		return run{}, false, nil
	}
	if err != nil {
		return run{}, false, fmt.Errorf("fixissue: read run: %w", err)
	}
	return r, true, nil
}

// get returns the run of an issue.
func (f *Feature) get(ctx context.Context, repositoryID string, issue int) (run, bool, error) {
	return f.one(ctx, `repository_id = ? AND issue = ?`, repositoryID, issue)
}

// byPull returns the run that opened pull request number. An older run of
// another issue can not hold the same number: a restart clears it.
func (f *Feature) byPull(ctx context.Context, repositoryID string, number int) (run, bool, error) {
	if number <= 0 {
		return run{}, false, nil
	}
	return f.one(ctx, `repository_id = ? AND pr_number = ?`, repositoryID, number)
}

// maxWatched bounds the runs one Watch call looks at; each costs one or
// two forge reads.
const maxWatched = 25

// waiting returns up to maxWatched runs of a repository that wait for
// something no event reports, the ones looked at longest ago first, and
// marks them as looked at so a repository with more takes turns.
func (f *Feature) waiting(ctx context.Context, repositoryID string) ([]run, error) {
	rows, err := f.DB.QueryContext(ctx, `SELECT `+runColumns+` FROM fix_runs
		WHERE repository_id = ? AND state IN ('awaiting_approval', 'pr_open', 'handed_over')
		ORDER BY watched_at, issue LIMIT ?`, repositoryID, maxWatched)
	if err != nil {
		return nil, fmt.Errorf("fixissue: list waiting runs: %w", err)
	}
	var out []run
	for rows.Next() {
		r, err := scanRun(rows)
		if err != nil {
			_ = rows.Close()
			return nil, err
		}
		out = append(out, r)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	now := store.Millis(f.now())
	for _, r := range out {
		if _, err := f.DB.ExecContext(ctx, `UPDATE fix_runs SET watched_at = ? WHERE repository_id = ? AND issue = ?`,
			now, r.repositoryID, r.issue); err != nil {
			return nil, fmt.Errorf("fixissue: mark run watched: %w", err)
		}
	}
	return out, nil
}

// begin puts the run of an issue into planning: a new row, a restart of an
// ended run (which forgets its branch, pull request and feedback but keeps
// counting plan revisions, and keeps the old plan so a change request can
// refer to it), or a waiting plan that is being revised. It reports false
// when the run is being built, which only /oak stop ends.
func (f *Feature) begin(ctx context.Context, repositoryID string, issue int) (bool, error) {
	now := store.Millis(f.now())
	res, err := f.DB.ExecContext(ctx, `INSERT INTO fix_runs (repository_id, issue, state, created_at, updated_at)
		VALUES (?, ?, 'planning', ?, ?)
		ON CONFLICT (repository_id, issue) DO UPDATE SET
			plan = CASE WHEN state = 'done' THEN '' ELSE plan END,
			status = '', approved_by = '', base_sha = '', branch = '', commit_sha = '', pr_number = 0, feedback_rounds = 0,
			answered = '[]', feedback_key = '', publish_job_id = '', job_commit_sha = '',
			state = 'planning', updated_at = excluded.updated_at
		WHERE state IN ('planning', 'awaiting_approval', 'stopped', 'done')`,
		repositoryID, issue, now, now)
	if err != nil {
		return false, fmt.Errorf("fixissue: start run: %w", err)
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// set is one column of an update.
type set struct {
	col string
	val any
}

// update writes cols to r's row while its state is one of from (any state
// when from is empty) and reports whether it did. The guard is what keeps
// a publish that read the row a moment ago from undoing a /oak stop.
func (f *Feature) update(ctx context.Context, r run, from []string, cols ...set) (bool, error) {
	var q strings.Builder
	args := make([]any, 0, len(cols)+len(from)+3)
	q.WriteString(`UPDATE fix_runs SET `)
	for _, c := range cols {
		q.WriteString(c.col + ` = ?, `)
		args = append(args, c.val)
	}
	q.WriteString(`updated_at = ? WHERE repository_id = ? AND issue = ?`)
	args = append(args, store.Millis(f.now()), r.repositoryID, r.issue)
	if len(from) > 0 {
		q.WriteString(` AND state IN (?` + strings.Repeat(`, ?`, len(from)-1) + `)`)
		for _, s := range from {
			args = append(args, s)
		}
	}
	res, err := f.DB.ExecContext(ctx, q.String(), args...)
	if err != nil {
		return false, fmt.Errorf("fixissue: update run: %w", err)
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// markAnswered appends id to the answered feedback in one statement, so
// two publishes on the same pull request cannot lose each other's entry.
func (f *Feature) markAnswered(ctx context.Context, r run, id string) error {
	_, err := f.DB.ExecContext(ctx, `UPDATE fix_runs SET answered = json_insert(answered, '$[#]', ?), updated_at = ?
		WHERE repository_id = ? AND issue = ?`, id, store.Millis(f.now()), r.repositoryID, r.issue)
	if err != nil {
		return fmt.Errorf("fixissue: mark feedback answered: %w", err)
	}
	return nil
}

func (r run) wasAnswered(id string) bool { return slices.Contains(r.answered, id) }
