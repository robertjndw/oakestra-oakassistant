package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/features"
	"github.com/robertjndw/oakestra-oakassistant/internal/forge"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
)

// OutcomeDelay is how long after publishing a job's outcome is checked:
// long enough for maintainers to have looked at the issue, short enough
// that the result still matters.
const OutcomeDelay = 7 * 24 * time.Hour

// DefaultOutcomeInterval is how often the outcome step runs.
const DefaultOutcomeInterval = time.Minute

const (
	// outcomeMaxAge stops checking jobs published long ago: a backlog (a
	// server that was down, jobs from before outcome checks existed) is
	// worked off only as far as the numbers still mean something.
	outcomeMaxAge = 60 * 24 * time.Hour
	// outcomeBatch bounds the checks of one run. Each check is a handful
	// of forge reads that share the installation's rate limit with polling
	// and publishing, so a backlog drains slowly on purpose.
	outcomeBatch = 3
	// outcomeMaxTries is how many failed checks a job gets before it is
	// left without an outcome.
	outcomeMaxTries = 5
	// outcomeBackoff is the wait after the first failed check, doubled
	// per try.
	outcomeBackoff = 15 * time.Minute
	// outcomeTimeout bounds one check, so one slow forge cannot hold the
	// rest of the batch for long.
	outcomeTimeout = 30 * time.Second
	// outcomeSkip postpones jobs of a repository that is disabled, so they
	// do not keep the batch from the other repositories' jobs.
	outcomeSkip = 24 * time.Hour
)

// goneOutcome is stored when the subject cannot be read any more.
var goneOutcome = json.RawMessage(`{"gone":true}`)

// OutcomeWindow is what the admin API summarizes for one repository and
// feature.
type OutcomeWindow struct {
	// Outcomes are the checked outcomes of jobs published in the window,
	// oldest first.
	Outcomes []json.RawMessage
	// Pending counts jobs published in the window that are still to be
	// checked: younger than the delay, or waiting for another try.
	Pending int
	// Delay is the time between publishing and the check.
	Delay time.Duration
}

// Outcomes reads the outcomes of repository repoID's feature jobs
// published at or after since. It reads only the database.
func (m *Manager) Outcomes(ctx context.Context, repoID, feature string, since time.Time) (OutcomeWindow, error) {
	w := OutcomeWindow{Outcomes: []json.RawMessage{}, Delay: m.o.OutcomeDelay}
	rows, err := m.o.DB.QueryContext(ctx, `SELECT outcome_check FROM jobs
		WHERE repository_id = ? AND feature = ? AND published_mode != '' AND finished_at >= ?
		  AND outcome_check IS NOT NULL
		ORDER BY finished_at, id`, repoID, feature, store.Millis(since))
	if err != nil {
		return w, fmt.Errorf("jobs: outcomes: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return w, err
		}
		w.Outcomes = append(w.Outcomes, json.RawMessage(s))
	}
	if err := rows.Err(); err != nil {
		return w, err
	}
	// A job that ran out of tries, or was published before outcomeMaxAge,
	// will never be checked, so it is not pending either.
	oldest := max(store.Millis(since), store.Millis(m.now().Add(-outcomeMaxAge)))
	err = m.o.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM jobs
		WHERE repository_id = ? AND feature = ? AND published_mode != '' AND finished_at >= ?
		  AND outcome_checked_at = 0 AND outcome_check_tries < ?`,
		repoID, feature, oldest, outcomeMaxTries).Scan(&w.Pending)
	if err != nil {
		return w, fmt.Errorf("jobs: pending outcomes: %w", err)
	}
	return w, nil
}

// maybeCheckOutcomes starts the outcome step when it is due and not
// running yet. It runs beside the tick, not in it: a forge that answers
// slowly must not hold up launching and publishing jobs.
func (m *Manager) maybeCheckOutcomes(ctx context.Context) {
	if m.o.OutcomeInterval < 0 {
		return
	}
	m.mu.Lock()
	due := m.lastOutcome.IsZero() || m.now().Sub(m.lastOutcome) >= m.o.OutcomeInterval
	if due {
		m.lastOutcome = m.now()
	}
	m.mu.Unlock()
	if !due || !m.outcomeBusy.CompareAndSwap(false, true) {
		return
	}
	m.bg.Go(func() {
		defer m.outcomeBusy.Store(false)
		if err := m.CheckOutcomes(ctx); err != nil && ctx.Err() == nil {
			m.log.Warn("jobs: outcome checks failed", "err", err)
		}
	})
}

// outcomeCandidate is a published job whose outcome is due.
type outcomeCandidate struct {
	id, repoID, feature string
	number              int
	kind, headSHA, mode string
	parentJobID         string
	result, preview     json.RawMessage
	publishedAt         time.Time
	tries               int
}

// CheckOutcomes checks the outcomes that are due now, at most a few per
// call, and stores each answer on its job. A job is checked once: after a
// stored outcome, or after outcomeMaxTries failed tries, it is never
// checked again.
func (m *Manager) CheckOutcomes(ctx context.Context) error {
	var ids []string
	for _, info := range m.o.Features.List() {
		if f, ok := m.o.Features.Lookup(info.ID); ok {
			if _, ok := f.(features.OutcomeChecker); ok {
				ids = append(ids, info.ID)
			}
		}
	}
	if len(ids) == 0 {
		return nil
	}
	now := m.now()
	args := []any{outcomeMaxTries, store.Millis(now.Add(-m.o.OutcomeDelay)), store.Millis(now.Add(-outcomeMaxAge)), store.Millis(now)}
	for _, id := range ids {
		args = append(args, id)
	}
	args = append(args, outcomeBatch)
	rows, err := m.o.DB.QueryContext(ctx, `SELECT id, repository_id, feature, number, subject_kind, head_sha, published_mode,
			parent_job_id, result, preview, finished_at, outcome_check_tries
		FROM jobs
		WHERE published_mode != '' AND outcome_checked_at = 0 AND outcome_check_tries < ?
		  AND finished_at <= ? AND finished_at >= ? AND outcome_check_next_at <= ?
		  AND result IS NOT NULL AND preview IS NOT NULL
		  AND feature IN (?`+strings.Repeat(", ?", len(ids)-1)+`)
		ORDER BY finished_at, id LIMIT ?`, args...)
	if err != nil {
		return fmt.Errorf("jobs: due outcomes: %w", err)
	}
	var due []outcomeCandidate
	for rows.Next() {
		var c outcomeCandidate
		var result, preview string
		var published int64
		if err := rows.Scan(&c.id, &c.repoID, &c.feature, &c.number, &c.kind, &c.headSHA, &c.mode, &c.parentJobID,
			&result, &preview, &published, &c.tries); err != nil {
			_ = rows.Close()
			return err
		}
		c.result, c.preview, c.publishedAt = json.RawMessage(result), json.RawMessage(preview), store.FromMillis(published)
		due = append(due, c)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	// A connection that hit its rate limit is not asked again in this run.
	limited := map[string]bool{}
	for _, c := range due {
		if ctx.Err() != nil {
			return nil
		}
		m.checkOutcome(ctx, c, limited)
	}
	return nil
}

func (m *Manager) checkOutcome(ctx context.Context, c outcomeCandidate, limited map[string]bool) {
	repo, err := m.o.Repos.GetRepository(ctx, c.repoID)
	if err != nil {
		m.log.Warn("jobs: repository of an outcome check unreadable", "job", c.id, "err", err)
		return
	}
	if !repo.Enabled {
		m.postponeOutcome(ctx, c, m.now().Add(outcomeSkip))
		return
	}
	if limited[repo.ConnectionID] {
		return
	}
	f, _ := m.o.Features.Lookup(c.feature)
	oc, ok := f.(features.OutcomeChecker)
	if !ok {
		return
	}
	var preview features.Preview
	if err := json.Unmarshal(c.preview, &preview); err != nil {
		// Nothing a retry could change; the job is left without an outcome.
		m.log.Warn("jobs: stored preview unreadable; outcome not checked", "job", c.id, "err", err)
		m.giveUpOutcome(ctx, c)
		return
	}
	fg, err := m.o.Forges.ForConnection(ctx, repo.ConnectionID)
	if err != nil {
		m.outcomeRetry(ctx, c, err)
		return
	}
	// The options in force now, not at publish time: an admin who narrowed
	// the label list since should see the check judged by the new list.
	_, opts, err := m.o.Features.Setting(ctx, m.o.DB, repo.ID, c.feature)
	if err != nil {
		m.outcomeRetry(ctx, c, err)
		return
	}
	fj := features.Job{ID: c.id, Feature: c.feature, Mode: features.Mode(c.mode), Options: opts,
		Subject: forge.Subject{Number: c.number, Pull: c.kind == "pull"}, HeadSHA: c.headSHA,
		ParentJobID: c.parentJobID, PublishedAt: c.publishedAt}
	cctx, cancel := context.WithTimeout(ctx, outcomeTimeout)
	raw, err := oc.CheckOutcome(cctx, fg, repo, fj, c.result, preview)
	cancel()
	m.o.Forges.Observe(repo.ConnectionID, err)
	if errors.Is(err, forge.ErrNotFound) {
		raw, err = goneOutcome, nil
	}
	if err != nil {
		if ctx.Err() != nil {
			return
		}
		if rl, ok := forge.AsRateLimit(err); ok {
			limited[repo.ConnectionID] = true
			if rl.RetryAt.After(m.now()) {
				// The forge's limit, not the issue: no try is used up.
				m.postponeOutcome(ctx, c, rl.RetryAt)
				return
			}
		}
		m.outcomeRetry(ctx, c, err)
		return
	}
	if !json.Valid(raw) {
		m.log.Warn("jobs: outcome check answered invalid JSON", "job", c.id)
		m.giveUpOutcome(ctx, c)
		return
	}
	now := store.Millis(m.now())
	res, err := m.o.DB.ExecContext(ctx, `UPDATE jobs SET outcome_check = ?, outcome_checked_at = ?, updated_at = ?
		WHERE id = ? AND published_mode != '' AND outcome_checked_at = 0 AND outcome_check_tries = ?`,
		string(raw), now, now, c.id, c.tries)
	if err != nil {
		m.log.Warn("jobs: cannot store outcome", "job", c.id, "err", err)
		return
	}
	if n, _ := res.RowsAffected(); n == 1 {
		m.log.Info("job outcome checked", "job", c.id, "feature", c.feature)
	}
}

// outcomeRetry records a failed check and backs off; the last allowed
// failure leaves the job without an outcome for good. Failures go to the
// log only: the job's events are for the run, and an outcome is not part
// of it.
func (m *Manager) outcomeRetry(ctx context.Context, c outcomeCandidate, cause error) {
	tries := c.tries + 1
	if tries >= outcomeMaxTries {
		m.log.Warn("jobs: outcome check failed; giving up", "job", c.id, "tries", tries, "err", cause)
	} else {
		m.log.Warn("jobs: outcome check failed; will try again", "job", c.id, "tries", tries, "err", cause)
	}
	m.updateOutcomeTry(ctx, c, tries, m.now().Add(outcomeBackoff<<(tries-1)))
}

// giveUpOutcome stops checking c without storing an outcome.
func (m *Manager) giveUpOutcome(ctx context.Context, c outcomeCandidate) {
	m.updateOutcomeTry(ctx, c, outcomeMaxTries, m.now())
}

// postponeOutcome moves c's next check to at without using up a try.
func (m *Manager) postponeOutcome(ctx context.Context, c outcomeCandidate, at time.Time) {
	m.updateOutcomeTry(ctx, c, c.tries, at)
}

func (m *Manager) updateOutcomeTry(ctx context.Context, c outcomeCandidate, tries int, next time.Time) {
	_, err := m.o.DB.ExecContext(ctx, `UPDATE jobs SET outcome_check_tries = ?, outcome_check_next_at = ?
		WHERE id = ? AND outcome_checked_at = 0 AND outcome_check_tries = ?`,
		tries, store.Millis(next), c.id, c.tries)
	if err != nil {
		m.log.Warn("jobs: cannot record outcome check try", "job", c.id, "err", err)
	}
}
