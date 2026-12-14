package jobs

import (
	"context"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/features"
)

// jobEndedTimeout bounds one features.JobEndObserver call: a few forge
// writes at most.
const jobEndedTimeout = time.Minute

// jobEnded tells the job's feature, when it is a features.JobEndObserver,
// that the job ended without publishing. It runs beside the caller: the
// move into the end state is committed already, and neither the tick nor
// an admin's cancel request should wait on the forge. The detached context
// keeps a cancel request that has been answered from cutting it short.
func (m *Manager) jobEnded(ctx context.Context, jobID string) {
	m.bg.Go(func() {
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), jobEndedTimeout)
		defer cancel()
		m.tellJobEnded(cctx, jobID)
	})
}

func (m *Manager) tellJobEnded(ctx context.Context, jobID string) {
	j, err := getJob(ctx, m.o.DB, jobID)
	// A person may have retried the job in the meantime; it has not ended
	// then, and the feature hears from the next attempt.
	if err != nil || j.DryRun || (j.State != StateFailed && j.State != StateCancelled) {
		return
	}
	f, ok := m.o.Features.Lookup(j.Feature)
	if !ok {
		return
	}
	obs, ok := f.(features.JobEndObserver)
	if !ok {
		return
	}
	var live int
	err = m.o.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM jobs WHERE repository_id = ? AND feature = ? AND number = ?
		AND subject_kind = ? AND id != ? AND dry_run = 0 AND state IN ('queued', 'launching', 'running', 'publishing')`,
		j.RepositoryID, j.Feature, j.Number, j.SubjectKind, j.ID).Scan(&live)
	if err != nil || live > 0 {
		return
	}
	repo, err := m.o.Repos.GetRepository(ctx, j.RepositoryID)
	if err != nil {
		return
	}
	mode, opts, err := m.o.Features.Setting(ctx, m.o.DB, repo.ID, j.Feature)
	// Off means the admins want nothing written, also not an apology.
	if err != nil || mode == features.ModeOff {
		return
	}
	fg, err := m.o.Forges.ForConnection(ctx, repo.ConnectionID)
	if err != nil {
		return
	}
	fj, err := m.featureJob(ctx, j, mode, opts)
	if err != nil {
		return
	}
	err = obs.JobEnded(ctx, fg, repo, fj, j.Error)
	m.o.Forges.Observe(repo.ConnectionID, err)
	if err != nil {
		m.log.Warn("jobs: the feature could not record the job's end", "job", j.ID, "feature", j.Feature, "err", err)
	}
}
