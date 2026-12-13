package jobs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/robertjndw/oakestra-oakassistant/internal/features"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
)

// DedupeKey renders (forge kind, repository, feature, number, key) as the
// jobs.dedupe_key string. The connection id is part of "repository"
// because two connections may see the same owner/name on different hosts.
func DedupeKey(kind forge.Kind, repo forge.Repository, feature string, number int, key string) string {
	return strings.Join([]string{string(kind), repo.ConnectionID, repo.Repo.FullName(), feature,
		strconv.Itoa(number), key}, "|")
}

// Enqueue is one job to create.
type Enqueue struct {
	Repo    forge.Repository
	Kind    forge.Kind
	Feature string
	Trigger features.Trigger
	// Event is stored with the job; nil for manual jobs and for triggers
	// a features.Watcher returned, which no event caused.
	Event  *forge.Event
	Mode   features.Mode
	DryRun bool
	// ParentJobID marks a follow-up of another job's result.
	ParentJobID string
	// Automatic marks a trigger from public input (not a command of
	// someone with write access, not an admin, not a follow-up); Author is
	// whose issue, pull request or comment it was. A new automatic job is
	// refused with a *forge.SkippedEvent over the flood caps. A non-empty
	// Trigger.Author replaces Author, for the caps and the stored author
	// alike: the trigger knows better who asked than the event does.
	Automatic bool
	Author    string
}

// Enqueue creates the job for e unless its dedupe key exists. The same
// trigger twice is a no-op that returns the existing job. A manual
// trigger (or one marked Rerun) whose job failed or was cancelled requeues that row instead
// (the next launch bumps its attempt). A dry run always gets a new row:
// it must never stand in for the real job of the same trigger.
func (m *Manager) Enqueue(ctx context.Context, e Enqueue) (job Job, created bool, err error) {
	if e.Trigger.Author != "" {
		e.Author = e.Trigger.Author
	}
	key := DedupeKey(e.Kind, e.Repo, e.Feature, e.Trigger.Subject.Number, e.Trigger.Key)
	if e.DryRun {
		key += "|dry|" + store.NewID("")
	}
	event := json.RawMessage(`{}`)
	if e.Event != nil {
		if event, err = json.Marshal(e.Event); err != nil {
			return Job{}, false, fmt.Errorf("jobs: encode event: %w", err)
		}
	}
	kind := "issue"
	if e.Trigger.Subject.Pull {
		kind = "pull"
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
		err := tx.QueryRowContext(ctx, `SELECT id, state FROM jobs WHERE dedupe_key = ?`, key).Scan(&id, &state)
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
				created_at, updated_at, author, automatic, phase)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'queued', ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				id, e.Repo.ID, e.Feature, key, e.Trigger.Subject.Number, e.Trigger.HeadSHA, kind,
				truncate(e.Trigger.Title, 300), truncate(e.Trigger.URL, 500), string(event), string(e.Mode), e.DryRun,
				e.ParentJobID, store.Millis(now), store.Millis(now), store.Millis(now), truncate(e.Author, 100), e.Automatic, truncate(e.Trigger.Phase, 32))
			return err
		case err != nil:
			return err
		case (e.Trigger.Manual || e.Trigger.Rerun) && (State(state) == StateFailed || State(state) == StateCancelled):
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
		AND state IN ('queued', 'launching', 'running')`, e.Repo.ID).Scan(&live); err != nil {
		return err
	}
	if live >= rt.maxAutoJobs {
		return &forge.SkippedEvent{Reason: fmt.Sprintf("%d automatic jobs are waiting or running on this repository "+
			"(setting max_auto_jobs_per_repo), so a %s trigger on #%d was skipped. Run it by hand or with a comment command if it is needed.",
			live, e.Feature, e.Trigger.Subject.Number)}
	}
	if e.Author == "" {
		return nil
	}
	var recent int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM jobs WHERE repository_id = ? AND automatic = 1 AND author = ?
		AND created_at >= ?`, e.Repo.ID, e.Author, store.Millis(now.Add(-time.Hour))).Scan(&recent); err != nil {
		return err
	}
	if recent >= rt.maxAutoPerAuthor {
		return &forge.SkippedEvent{Reason: fmt.Sprintf("%s started %d automatic jobs on this repository within the last hour "+
			"(setting max_auto_jobs_per_author_hour), so a %s trigger on #%d was skipped.",
			e.Author, recent, e.Feature, e.Trigger.Subject.Number)}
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

// ManualRequest is the admin API's manual trigger.
type ManualRequest struct {
	RepositoryID string
	Feature      string
	Number       int
	DryRun       bool
}

// ErrFeatureOff means the feature is off on the repository and the request
// was not a dry run.
var ErrFeatureOff = errors.New("jobs: feature is off for this repository")

// ErrUnknownFeature means the feature id is not registered or not built.
var ErrUnknownFeature = errors.New("jobs: unknown or unavailable feature")

// Trigger creates the job of a manual request. created is false when a
// live or finished job for the same trigger exists already.
func (m *Manager) Trigger(ctx context.Context, req ManualRequest) (Job, bool, error) {
	t, err := m.target(ctx, req.RepositoryID, req.Feature)
	if err != nil {
		return Job{}, false, err
	}
	mode, err := runMode(t.mode, req.DryRun)
	if err != nil {
		return Job{}, false, err
	}
	tr, err := t.feature.ManualTrigger(ctx, t.forge, t.repo, req.Number)
	if err != nil {
		return Job{}, false, err
	}
	tr.Manual = true
	return m.Enqueue(ctx, Enqueue{Repo: t.repo, Kind: t.forge.Kind(), Feature: req.Feature, Trigger: tr, Mode: mode, DryRun: req.DryRun})
}

// target is what an admin request on a repository's feature works with.
type target struct {
	feature features.Feature
	repo    forge.Repository
	forge   forge.Forge
	// mode is the repository's mode of the feature, possibly off.
	mode features.Mode
}

func (m *Manager) target(ctx context.Context, repositoryID, feature string) (target, error) {
	f, ok := m.o.Features.Lookup(feature)
	if !ok || !m.o.Features.Implemented(feature) {
		return target{}, ErrUnknownFeature
	}
	repo, err := m.o.Repos.GetRepository(ctx, repositoryID)
	if err != nil {
		return target{}, err
	}
	mode, _, err := m.o.Features.Setting(ctx, m.o.DB, repo.ID, feature)
	if err != nil {
		return target{}, err
	}
	fg, err := m.o.Forges.ForConnection(ctx, repo.ConnectionID)
	if err != nil {
		return target{}, err
	}
	return target{feature: f, repo: repo, forge: fg, mode: mode}, nil
}

// runMode is the mode an admin request runs with: a feature that is off
// runs only as a dry run, which then shows what suggest would post (what
// the setup checklist wants to see).
func runMode(mode features.Mode, dryRun bool) (features.Mode, error) {
	if mode != features.ModeOff {
		return mode, nil
	}
	if !dryRun {
		return "", ErrFeatureOff
	}
	return features.ModeSuggest, nil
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
