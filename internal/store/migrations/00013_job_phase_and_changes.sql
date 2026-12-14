-- +goose Up
-- Conventions as in 00001.

-- phase: the kind of job within a feature whose jobs come in several
-- (fix_issue: 'plan', 'implement', 'feedback'), '' for every other feature.
-- Owner: jobs.
ALTER TABLE jobs ADD COLUMN phase TEXT NOT NULL DEFAULT '';

-- job_changes: the files an editing job's runner uploaded for its current
-- attempt (jobapi.ChangeSet), one row per job, replaced by a later upload
-- of the same attempt. base_sha is the commit the runner checked out;
-- files is the JSON array of jobapi.FileChange (contents base64, as on the
-- wire); bytes is the size of that JSON, for the UI and for bounds checks
-- without reading it. The row is deleted when the job launches another
-- attempt and when it reaches a terminal state, so file contents never
-- outlive the job that publishes them.
-- Owner: jobs.
CREATE TABLE job_changes (
    job_id     TEXT PRIMARY KEY REFERENCES jobs (id) ON DELETE CASCADE,
    base_sha   TEXT NOT NULL DEFAULT '',
    files      TEXT NOT NULL DEFAULT '[]',
    bytes      INTEGER NOT NULL DEFAULT 0,
    created_at INTEGER NOT NULL
);

-- +goose Down
DROP TABLE job_changes;
ALTER TABLE jobs DROP COLUMN phase;
