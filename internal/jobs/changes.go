package jobs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/robertjndw/oakestra-oakassistant/internal/httpx"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
	"github.com/robertjndw/oakestra-oakassistant/internal/store"
)

// maxBaseSHA bounds ChangeSet.BaseSHA: a SHA-256 object name in hex is 64
// characters, anything longer is not a commit id.
const maxBaseSHA = 64

// serveChanges stores the change set an editing job's runner uploaded.
// The checks here are only about shape (paths that git could not hold,
// modes it does not know, a path twice); whether a path may be written,
// and how many files a change may have, is the feature's Publish to
// judge, since it knows the repository's rules. File contents never reach
// a log line or an error.
func (m *Manager) serveChanges(w http.ResponseWriter, r *http.Request, j Job) {
	ctx := r.Context()
	r.Body = http.MaxBytesReader(w, r.Body, jobapi.MaxChangesBytes)
	var cs jobapi.ChangeSet
	if err := json.NewDecoder(r.Body).Decode(&cs); err != nil {
		if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
			httpx.WriteError(w, r, httpx.Errorf(http.StatusRequestEntityTooLarge, httpx.CodeTooLarge,
				"the change set is larger than %d bytes", jobapi.MaxChangesBytes))
			return
		}
		httpx.WriteError(w, r, httpx.BadRequest("the change set is not valid JSON"))
		return
	}
	if err := checkChangeSet(cs); err != nil {
		httpx.WriteError(w, r, httpx.Unprocessable("%s", err.Error()))
		return
	}
	if cs.Files == nil {
		cs.Files = []jobapi.FileChange{}
	}
	files, err := json.Marshal(cs.Files)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	// One statement, guarded by the job's state: an upload that races the
	// result, a timeout or a cancel either lands before the job moves on
	// (and the terminal update deletes it) or finds nothing to attach to.
	res, err := m.o.DB.ExecContext(ctx, `INSERT INTO job_changes (job_id, base_sha, files, bytes, created_at)
		SELECT id, ?, ?, ?, ? FROM jobs WHERE id = ? AND state = 'running' AND outcome = ''
		ON CONFLICT (job_id) DO UPDATE SET base_sha = excluded.base_sha, files = excluded.files,
			bytes = excluded.bytes, created_at = excluded.created_at`,
		cs.BaseSHA, string(files), len(files), store.Millis(m.now()), j.ID)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		httpx.WriteError(w, r, httpx.Conflict("the job is not running or its result was delivered already"))
		return
	}
	m.note(ctx, j.ID, fmt.Sprintf("The runner uploaded %d changed files.", len(cs.Files)))
	httpx.NoContent(w)
}

// checkChangeSet reports the first shape problem of cs in words the
// runner can put in its log.
func checkChangeSet(cs jobapi.ChangeSet) error {
	if cs.BaseSHA == "" || len(cs.BaseSHA) > maxBaseSHA {
		return errors.New("base_sha must be the commit the runner checked out")
	}
	seen := make(map[string]bool, len(cs.Files))
	for i, f := range cs.Files {
		if err := jobapi.CheckChangePath(f.Path); err != nil {
			return fmt.Errorf("file %d: %w", i+1, err)
		}
		if seen[f.Path] {
			return fmt.Errorf("file %d: the path is listed twice", i+1)
		}
		seen[f.Path] = true
		switch {
		case f.Deleted && (f.Mode != "" || len(f.Content) > 0):
			return fmt.Errorf("file %d: a deleted file has no mode or content", i+1)
		case !f.Deleted && f.Mode != jobapi.ModeFile && f.Mode != jobapi.ModeExecutable:
			return fmt.Errorf("file %d: mode must be %s or %s", i+1, jobapi.ModeFile, jobapi.ModeExecutable)
		}
	}
	return nil
}

// jobChanges reads the change set stored for a job, nil when there is
// none.
func jobChanges(ctx context.Context, q store.Querier, jobID string) (*jobapi.ChangeSet, error) {
	var base, files string
	err := q.QueryRowContext(ctx, `SELECT base_sha, files FROM job_changes WHERE job_id = ?`, jobID).Scan(&base, &files)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("jobs: read changes: %w", err)
	}
	cs := &jobapi.ChangeSet{BaseSHA: base}
	if err := json.Unmarshal([]byte(files), &cs.Files); err != nil {
		return nil, fmt.Errorf("jobs: decode changes: %w", err)
	}
	return cs, nil
}

// execEnding runs q, an update that may move a job to a terminal state,
// and in the same transaction deletes the job's change set when q moved
// the row. Contents are published or worthless once a job ended, and
// doing both at once means no failure in between can leave them behind.
// It returns the rows q affected. to is the state q moves the row to; a
// move into failed or cancelled is reported to the feature (jobEnded)
// once the transaction is committed, so every terminal path passes here.
func (m *Manager) execEnding(ctx context.Context, jobID string, to State, q string, args ...any) (int64, error) {
	var n int64
	err := m.o.DB.Tx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, q, args...)
		if err != nil {
			return err
		}
		if n, _ = res.RowsAffected(); n == 0 {
			return nil
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM job_changes WHERE job_id = ?`, jobID)
		return err
	})
	if err != nil {
		return 0, err
	}
	if n == 1 && (to == StateFailed || to == StateCancelled) {
		m.jobEnded(ctx, jobID)
	}
	return n, nil
}
