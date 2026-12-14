package jobs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/features"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
)

// State is a job's place in the state machine.
type State string

// States, as stored in jobs.state and sent by the admin API.
const (
	StateQueued     State = "queued"
	StateLaunching  State = "launching"
	StateRunning    State = "running"
	StatePublishing State = "publishing"
	StateDone       State = "done"
	StateFailed     State = "failed"
	StateCancelled  State = "cancelled"
)

// Terminal reports whether s is an end state.
func (s State) Terminal() bool { return s == StateDone || s == StateFailed || s == StateCancelled }

// Valid reports whether s is a known state.
func (s State) Valid() bool {
	switch s {
	case StateQueued, StateLaunching, StateRunning, StatePublishing, StateDone, StateFailed, StateCancelled:
		return true
	default:
		return false
	}
}

// ErrNotFound means no job has the id.
var ErrNotFound = errors.New("jobs: not found")

// ErrState means the job is not in a state that allows the operation.
var ErrState = errors.New("jobs: not allowed in this state")

// StateError is an ErrState with the reason, which Msg holds on its own
// for callers that show it to people.
type StateError struct{ Msg string }

func (e *StateError) Error() string { return ErrState.Error() + ": " + e.Msg }

// Is makes errors.Is(err, ErrState) match.
func (e *StateError) Is(target error) bool { return target == ErrState }

// Job is one row of the jobs table.
type Job struct {
	ID           string
	RepositoryID string
	Feature      string
	DedupeKey    string
	Number       int
	HeadSHA      string
	SubjectKind  string
	SubjectTitle string
	SubjectURL   string
	// Event is the triggering event as JSON ({} for manual jobs).
	Event   json.RawMessage
	State   State
	Attempt int
	// RetryBase is Attempt at the last manual requeue; automatic retries
	// are counted from it.
	RetryBase int
	Mode      features.Mode
	DryRun    bool
	// ParentJobID is the job whose result queued this one as a follow-up.
	ParentJobID string
	// Author is who triggered the job when that is known (always for an
	// automatic job, from the event or Trigger.Author); Automatic marks jobs from
	// public input that count against the flood caps.
	Author    string
	Automatic bool
	// Phase is the Trigger.Phase the job was queued with, "" for features
	// whose jobs come in one kind.
	Phase string

	ServiceName    string
	ServiceID      string
	ServiceDeleted bool
	DeployedAt     time.Time
	// TokenHash is the hash of the token the job API accepts now: the
	// start token from the service definition until GET spec, the session
	// token after it. BootstrapHash is the spent start token's hash.
	TokenHash     string
	BootstrapHash string

	LLMEndpointID string
	Model         string
	// DecisionModel and DecisionEndpointID are the decision model the job
	// was given at launch; "" when it had none.
	DecisionModel      string
	DecisionEndpointID string
	// Limits are the limits the job was launched with; zero until its
	// first launch and again after a manual retry.
	Limits Limits

	// Outcome is non-empty once the runner delivered a result envelope.
	Outcome    string
	ErrorKind  string
	Result     json.RawMessage
	Preview    json.RawMessage
	Transcript json.RawMessage
	Error      string

	LLMRequests         int
	LLMPromptTokens     int64
	LLMCompletionTokens int64
	PublishAttempts     int
	NextAttemptAt       time.Time

	StateSince time.Time
	CreatedAt  time.Time
	StartedAt  time.Time
	FinishedAt time.Time
	UpdatedAt  time.Time
}

// Steps is how many steps the agent made, from the runner's transcript; 0
// before a result arrived.
func (j Job) Steps() int { return runnerSteps(j.Transcript) }

// Subject is the forge subject of the job.
func (j Job) Subject() forge.Subject {
	return forge.Subject{Number: j.Number, Pull: j.SubjectKind == "pull"}
}

const jobCols = `id, repository_id, feature, dedupe_key, number, head_sha, subject_kind, subject_title, subject_url,
	event, state, attempt, mode, dry_run, service_name, service_id, service_deleted, deployed_at, token_hash,
	llm_endpoint_id, model, outcome, error_kind, result, preview, transcript, error,
	llm_requests, llm_prompt_tokens, llm_completion_tokens, publish_attempts, next_attempt_at,
	state_since, created_at, started_at, finished_at, updated_at, retry_base, parent_job_id, bootstrap_hash, author, automatic,
	decision_model, decision_endpoint_id, limits, phase`

func scanJob(row interface{ Scan(...any) error }) (Job, error) {
	var j Job
	var event, state, mode, limits string
	var result, preview, transcript sql.NullString
	var deployed, next, started, finished sql.NullInt64
	var since, created, updated int64
	err := row.Scan(&j.ID, &j.RepositoryID, &j.Feature, &j.DedupeKey, &j.Number, &j.HeadSHA, &j.SubjectKind,
		&j.SubjectTitle, &j.SubjectURL, &event, &state, &j.Attempt, &mode, &j.DryRun, &j.ServiceName, &j.ServiceID,
		&j.ServiceDeleted, &deployed, &j.TokenHash, &j.LLMEndpointID, &j.Model, &j.Outcome, &j.ErrorKind,
		&result, &preview, &transcript, &j.Error, &j.LLMRequests, &j.LLMPromptTokens, &j.LLMCompletionTokens,
		&j.PublishAttempts, &next, &since, &created, &started, &finished, &updated, &j.RetryBase, &j.ParentJobID,
		&j.BootstrapHash, &j.Author, &j.Automatic, &j.DecisionModel, &j.DecisionEndpointID, &limits, &j.Phase)
	if err != nil {
		return Job{}, err
	}
	// Unreadable limits read as none; the job API then derives them anew
	// rather than failing the job.
	j.Limits, _ = decodeLimits(limits)
	j.Event, j.State, j.Mode = json.RawMessage(event), State(state), features.Mode(mode)
	if result.Valid {
		j.Result = json.RawMessage(result.String)
	}
	if preview.Valid {
		j.Preview = json.RawMessage(preview.String)
	}
	if transcript.Valid {
		j.Transcript = json.RawMessage(transcript.String)
	}
	j.DeployedAt, j.NextAttemptAt = optTime(deployed), optTime(next)
	j.StartedAt, j.FinishedAt = optTime(started), optTime(finished)
	j.StateSince, j.CreatedAt, j.UpdatedAt = store.FromMillis(since), store.FromMillis(created), store.FromMillis(updated)
	return j, nil
}

func optTime(v sql.NullInt64) time.Time {
	if !v.Valid {
		return time.Time{}
	}
	return store.FromMillis(v.Int64)
}

func nullJSON(raw json.RawMessage) any {
	if len(raw) == 0 {
		return nil
	}
	return string(raw)
}

func getJob(ctx context.Context, q store.Querier, id string) (Job, error) {
	j, err := scanJob(q.QueryRowContext(ctx, `SELECT `+jobCols+` FROM jobs WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Job{}, ErrNotFound
	}
	if err != nil {
		return Job{}, fmt.Errorf("jobs: get %s: %w", id, err)
	}
	return j, nil
}

// Filter narrows List.
type Filter struct {
	RepositoryID string
	State        State
	// Limit caps the result (default 200, newest first).
	Limit int
}

func listJobs(ctx context.Context, q store.Querier, f Filter) ([]Job, error) {
	where, args := []string{"1 = 1"}, []any{}
	if f.RepositoryID != "" {
		where = append(where, "repository_id = ?")
		args = append(args, f.RepositoryID)
	}
	if f.State != "" {
		where = append(where, "state = ?")
		args = append(args, string(f.State))
	}
	limit := f.Limit
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	args = append(args, limit)
	rows, err := q.QueryContext(ctx, `SELECT `+listCols+` FROM jobs WHERE `+strings.Join(where, " AND ")+
		` ORDER BY created_at DESC, id DESC LIMIT ?`, args...)
	if err != nil {
		return nil, fmt.Errorf("jobs: list: %w", err)
	}
	return collect(rows)
}

func collect(rows *sql.Rows) ([]Job, error) {
	defer func() { _ = rows.Close() }()
	out := []Job{}
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

// listCols leave out the documents (event, result, preview, transcript):
// the job list is polled every few seconds by the UI and each of them can
// be up to a megabyte. Of the transcript only the steps are kept, for
// Steps; Get reads a job in full.
var listCols = strings.NewReplacer(
	"event,", "'' AS event,",
	"result,", "NULL AS result,",
	"preview,", "NULL AS preview,",
	"transcript,", "CASE WHEN json_valid(transcript) THEN json_object('steps', json_extract(transcript, '$.steps')) END AS transcript,",
).Replace(jobCols)

// workCols are jobCols without the preview, which no step of the loop
// reads; scanJob still gets a column to scan, always NULL.
var workCols = strings.Replace(jobCols, "preview,", "NULL AS preview,", 1)

// workList is every job the loop has something to do for: the live ones
// and the ended ones whose service still has to be deleted. It runs every
// tick, so it is two indexed selects (jobs_state, jobs_service_pending)
// instead of one OR that scans the whole table; the second excludes the
// live states, so no row comes twice.
func workList(ctx context.Context, q store.Querier) ([]Job, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+workCols+` FROM jobs
		WHERE state IN ('queued', 'launching', 'running', 'publishing')
		UNION ALL
		SELECT `+workCols+` FROM jobs
		WHERE service_name != '' AND service_deleted = 0
		  AND state NOT IN ('queued', 'launching', 'running', 'publishing')
		ORDER BY created_at, id`)
	if err != nil {
		return nil, fmt.Errorf("jobs: work list: %w", err)
	}
	return collect(rows)
}

// Event is a progress line of a job.
type Event struct {
	Seq     int       `json:"seq"`
	At      time.Time `json:"-"`
	Message string    `json:"message"`
}

func listEvents(ctx context.Context, q store.Querier, jobID string) ([]Event, error) {
	rows, err := q.QueryContext(ctx, `SELECT seq, at, message FROM job_events WHERE job_id = ? ORDER BY seq`, jobID)
	if err != nil {
		return nil, fmt.Errorf("jobs: list events: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := []Event{}
	for rows.Next() {
		var e Event
		var at int64
		if err := rows.Scan(&e.Seq, &at, &e.Message); err != nil {
			return nil, err
		}
		e.At = store.FromMillis(at)
		out = append(out, e)
	}
	return out, rows.Err()
}

// addEvent appends a line unless the job has max lines already. It
// reports whether the line was stored.
func addEvent(ctx context.Context, q store.Querier, jobID, msg string, at time.Time, maxEvents int) (bool, error) {
	res, err := q.ExecContext(ctx, `INSERT INTO job_events (job_id, seq, at, message)
		SELECT ?, COALESCE(MAX(seq), 0) + 1, ?, ? FROM job_events WHERE job_id = ?
		HAVING COUNT(*) < ?`, jobID, store.Millis(at), msg, jobID, maxEvents)
	if err != nil {
		return false, fmt.Errorf("jobs: add event: %w", err)
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// previousRun is the last published job of feature on the same subject
// other than exclude, for the next round's prompt.
func previousRun(ctx context.Context, q store.Querier, repoID, feature string, number int, exclude string) (*features.PreviousRun, error) {
	var p features.PreviousRun
	var result string
	err := q.QueryRowContext(ctx, `SELECT id, head_sha, result FROM jobs
		WHERE repository_id = ? AND feature = ? AND number = ? AND id != ? AND state = 'done' AND dry_run = 0
		  AND result IS NOT NULL
		ORDER BY finished_at DESC, id DESC LIMIT 1`, repoID, feature, number, exclude).Scan(&p.JobID, &p.HeadSHA, &result)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("jobs: previous run: %w", err)
	}
	p.Result = json.RawMessage(result)
	return &p, nil
}
