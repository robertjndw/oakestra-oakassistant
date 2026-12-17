package jobs

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/store"
)

// EndOwnerTx cancels, inside tx, every job of owner that has not ended,
// with reason as its error, and deletes the change sets of all of the
// owner's jobs: an owner that is gone for good can neither finish them
// nor release their files. It does not tell the owner (JobEnded), which
// no longer exists. The Oakestra services of the cancelled jobs are
// deleted by the next tick, as every ended job's are. It returns how many
// jobs it cancelled.
func EndOwnerTx(ctx context.Context, tx *sql.Tx, owner, reason string, now time.Time) (int, error) {
	ms := store.Millis(now)
	res, err := tx.ExecContext(ctx, `UPDATE jobs SET state = 'cancelled', error = ?, token_hash = '', bootstrap_hash = '',
		next_attempt_at = NULL, finished_at = ?, state_since = ?, updated_at = ?
		WHERE owner = ? AND state IN ('queued', 'launching', 'running', 'publishing')`, truncate(reason, 500), ms, ms, ms, owner)
	if err != nil {
		return 0, fmt.Errorf("jobs: end owner %s: %w", owner, err)
	}
	n, _ := res.RowsAffected()
	if _, err := tx.ExecContext(ctx, `DELETE FROM job_changes WHERE job_id IN (SELECT id FROM jobs WHERE owner = ?)`, owner); err != nil {
		return 0, fmt.Errorf("jobs: end owner %s: %w", owner, err)
	}
	return int(n), nil
}
