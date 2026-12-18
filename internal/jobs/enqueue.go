package jobs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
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
	// Kit names the runner kit the job runs, Phase the
	// kind of job within it ("" for kits with one kind).
	Kit     string
	Phase   string
	Subject forge.Subject
	// HeadSHA pins the job to a commit; "" for issue jobs.
	HeadSHA string
	// Title and URL are shown in the job list.
	Title, URL string
	// Event is stored with the job; nil when no event caused it.
	Event  *forge.Event
	DryRun bool
	// Author is who triggered the job when that is known.
	Author string
}

// Enqueue creates the job for e unless a job with its key exists. The
// same key twice is a no-op that returns the existing job.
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
	// A job of a run without an item has no subject, and no repository
	// when its agent checks nothing out.
	kind := ""
	switch {
	case e.Subject.Pull:
		kind = "pull"
	case e.Subject.Number != 0:
		kind = "issue"
	}
	now := m.now()
	var id string
	err = m.o.DB.Tx(ctx, func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx, `SELECT id FROM jobs WHERE dedupe_key = ?`, e.Key).Scan(&id)
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		id = store.NewIDAt(store.PrefixJob, now)
		created = true
		_, err = tx.ExecContext(ctx, `INSERT INTO jobs (id, repository_id, kit, dedupe_key, number, head_sha,
			subject_kind, subject_title, subject_url, event, state, dry_run, state_since,
			created_at, updated_at, author, phase, owner)
			VALUES (?, NULLIF(?, ''), ?, ?, ?, ?, ?, ?, ?, ?, 'queued', ?, ?, ?, ?, ?, ?, ?)`,
			id, e.RepositoryID, e.Kit, e.Key, e.Subject.Number, e.HeadSHA, kind,
			truncate(e.Title, 300), truncate(e.URL, 500), string(event), e.DryRun,
			store.Millis(now), store.Millis(now), store.Millis(now), truncate(e.Author, 100),
			truncate(e.Phase, 32), e.Owner)
		return err
	})
	if err != nil {
		return Job{}, false, fmt.Errorf("jobs: enqueue: %w", err)
	}
	job, err = getJob(ctx, m.o.DB, id)
	if created {
		m.wake()
	}
	return job, created, err
}

// Cancel ends a job that has not ended yet. Its Oakestra service is
// deleted by the next tick, like every ended job's.
func (m *Manager) Cancel(ctx context.Context, id, reason string) (Job, error) {
	now := store.Millis(m.now())
	n, err := m.execEnding(ctx, id, StateCancelled, `UPDATE jobs SET state = 'cancelled', error = ?, token_hash = '',
		finished_at = ?, state_since = ?, updated_at = ?
		WHERE id = ? AND state IN ('queued', 'launching', 'running')`, reason, now, now, now, id)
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
