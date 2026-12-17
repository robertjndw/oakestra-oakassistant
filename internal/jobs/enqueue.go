package jobs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
	"unicode/utf8"

	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
)

// Enqueue is one job to create.
type Enqueue struct {
	// Owner names the registered Owner the job belongs to.
	Owner string
	// Key is the job's idempotency key, stored in the unique
	// jobs.dedupe_key: the same key never makes a second job. It is the
	// owner's to compose; owners keep their keys apart so they never meet.
	Key          string
	RepositoryID string
	// Feature names the runner kit (featurekit) the job runs, Phase the
	// kind of job within it ("" for kits with one kind).
	Feature string
	Phase   string
	Subject forge.Subject
	// HeadSHA pins the job to a commit; "" for issue jobs.
	HeadSHA string
	// Title and URL are shown in the job list.
	Title, URL string
	// Event is stored with the job; nil when no event caused it.
	Event *forge.Event
	// Mode is the owner's word for how the job acts, stored as it is.
	Mode   string
	DryRun bool
	// ParentJobID marks a follow-up of another job's result.
	ParentJobID string
	// Automatic marks a trigger from public input (not a command of
	// someone with write access, not an admin, not a follow-up); Author is
	// whose issue, pull request or comment it was. A new automatic job is
	// refused with a *forge.SkippedEvent over the flood caps.
	Automatic bool
	Author    string
	// Requeue queues the job under Key again when it failed or was
	// cancelled (the next launch bumps its attempt); otherwise an existing
	// job is left as it is.
	Requeue bool
}

// Enqueue creates the job for e unless a job with its key exists. The
// same key twice is a no-op that returns the existing job, unless
// e.Requeue asks for a failed or cancelled one to run again.
func (m *Manager) Enqueue(ctx context.Context, e Enqueue) (job Job, created bool, err error) {
	if e.Owner == "" || e.Key == "" {
		return Job{}, false, errors.New("jobs: enqueue needs an owner and a key")
	}
	event := json.RawMessage(`{}`)
	if e.Event != nil {
		if event, err = json.Marshal(e.Event); err != nil {
			return Job{}, false, fmt.Errorf("jobs: encode event: %w", err)
		}
	}
	kind := "issue"
	switch {
	case e.Subject.Pull:
		kind = "pull"
	case e.RepositoryID == "" && e.Subject.Number == 0:
		// A job of a run without an item, and without a repository when
		// its agent checks nothing out.
		kind = ""
	}
	now := m.now()
	// The caps are read before the transaction; only the counts they are
	// compared with must come from inside it.
	var rt runtime
	if e.Automatic {
		rt = m.runtime(ctx)
	}
	var id string
	err = m.o.DB.Tx(ctx, func(tx *sql.Tx) error {
		var state string
		err := tx.QueryRowContext(ctx, `SELECT id, state FROM jobs WHERE dedupe_key = ?`, e.Key).Scan(&id, &state)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			if e.Automatic {
				if err := floodCheck(ctx, tx, e, now, rt); err != nil {
					return err
				}
			}
			id = store.NewIDAt(store.PrefixJob, now)
			created = true
			_, err = tx.ExecContext(ctx, `INSERT INTO jobs (id, repository_id, feature, dedupe_key, number, head_sha,
				subject_kind, subject_title, subject_url, event, state, mode, dry_run, parent_job_id, state_since,
				created_at, updated_at, author, automatic, phase, owner)
				VALUES (?, NULLIF(?, ''), ?, ?, ?, ?, ?, ?, ?, ?, 'queued', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				id, e.RepositoryID, e.Feature, e.Key, e.Subject.Number, e.HeadSHA, kind,
				truncate(e.Title, 300), truncate(e.URL, 500), string(event), e.Mode, e.DryRun,
				e.ParentJobID, store.Millis(now), store.Millis(now), store.Millis(now), truncate(e.Author, 100), e.Automatic,
				truncate(e.Phase, 32), e.Owner)
			return err
		case err != nil:
			return err
		case e.Requeue && (State(state) == StateFailed || State(state) == StateCancelled):
			created = true
			return requeue(ctx, tx, id, store.Millis(now))
		default:
			return nil
		}
	})
	if skip, ok := errors.AsType[*forge.SkippedEvent](err); ok {
		return Job{}, false, skip
	}
	if err != nil {
		return Job{}, false, fmt.Errorf("jobs: enqueue: %w", err)
	}
	job, err = getJob(ctx, m.o.DB, id)
	if created {
		m.wake()
	}
	return job, created, err
}

// floodCheck refuses a new automatic job over the flood caps: too many
// automatic jobs of the repository waiting or running, or too many in the
// last hour from the same author. Inside Enqueue's transaction, so two
// triggers cannot both take the last slot.
func floodCheck(ctx context.Context, tx *sql.Tx, e Enqueue, now time.Time, rt runtime) error {
	var live int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM jobs WHERE repository_id = ? AND automatic = 1
		AND state IN ('queued', 'launching', 'running')`, e.RepositoryID).Scan(&live); err != nil {
		return err
	}
	if live >= rt.maxAutoJobs {
		return &forge.SkippedEvent{Reason: fmt.Sprintf("%d automatic jobs are waiting or running on this repository "+
			"(setting max_auto_jobs_per_repo), so a %s trigger on #%d was skipped. Run it by hand or with a comment command if it is needed.",
			live, e.Feature, e.Subject.Number)}
	}
	if e.Author == "" {
		return nil
	}
	var recent int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM jobs WHERE repository_id = ? AND automatic = 1 AND author = ?
		AND created_at >= ?`, e.RepositoryID, e.Author, store.Millis(now.Add(-time.Hour))).Scan(&recent); err != nil {
		return err
	}
	if recent >= rt.maxAutoPerAuthor {
		return &forge.SkippedEvent{Reason: fmt.Sprintf("%s started %d automatic jobs on this repository within the last hour "+
			"(setting max_auto_jobs_per_author_hour), so a %s trigger on #%d was skipped.",
			e.Author, recent, e.Feature, e.Subject.Number)}
	}
	return nil
}

// requeue resets an ended job for another run. The service of the last
// attempt is deleted by the queued step before the next launch, so its
// name stays on the row until then. Only people requeue (admin retry,
// comment command), so the automatic retry budget starts over: without
// that, a job that used up its retries would fail for good on the first
// transient error after a manual retry. The limits are cleared too, so the
// next launch derives them from the settings a person may just have
// changed to make the job fit.
func requeue(ctx context.Context, tx *sql.Tx, id string, now int64) error {
	_, err := tx.ExecContext(ctx, `UPDATE jobs SET state = 'queued', retry_base = attempt, error = '', error_kind = '', outcome = '',
		result = NULL, preview = NULL, transcript = NULL, token_hash = '', bootstrap_hash = '', publish_attempts = 0,
		next_attempt_at = NULL, finished_at = NULL, llm_requests = 0, llm_prompt_tokens = 0,
		llm_completion_tokens = 0, limits = '', state_since = ?, updated_at = ?
		WHERE id = ? AND state IN ('failed', 'cancelled')`, now, now, id)
	return err
}

// Retry requeues a failed or cancelled job (the admin API's retry).
func (m *Manager) Retry(ctx context.Context, id string) (Job, error) {
	err := m.o.DB.Tx(ctx, func(tx *sql.Tx) error {
		j, err := getJob(ctx, tx, id)
		if err != nil {
			return err
		}
		if j.State != StateFailed && j.State != StateCancelled {
			return &StateError{Msg: fmt.Sprintf("only failed or cancelled jobs can be retried, this one is %s", j.State)}
		}
		return requeue(ctx, tx, id, store.Millis(m.now()))
	})
	if err != nil {
		return Job{}, err
	}
	m.wake()
	return getJob(ctx, m.o.DB, id)
}

// Cancel ends a job that has not ended yet. Its Oakestra service is
// deleted by the next tick, like every ended job's.
func (m *Manager) Cancel(ctx context.Context, id, reason string) (Job, error) {
	now := store.Millis(m.now())
	n, err := m.execEnding(ctx, id, StateCancelled, `UPDATE jobs SET state = 'cancelled', error = ?, token_hash = '',
		finished_at = ?, state_since = ?, updated_at = ?
		WHERE id = ? AND state IN ('queued', 'launching', 'running', 'publishing')`, reason, now, now, now, id)
	if err != nil {
		return Job{}, fmt.Errorf("jobs: cancel: %w", err)
	}
	if n == 0 {
		j, err := getJob(ctx, m.o.DB, id)
		if err != nil {
			return Job{}, err
		}
		return j, &StateError{Msg: fmt.Sprintf("the job has ended already (%s)", j.State)}
	}
	m.wake()
	return getJob(ctx, m.o.DB, id)
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := n
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}
