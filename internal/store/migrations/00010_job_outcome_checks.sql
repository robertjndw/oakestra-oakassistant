-- +goose Up
-- Conventions as in 00001.

-- published_mode: the mode a done job's result was published in ('apply'
-- or 'suggest'), '' when nothing was posted for real (a dry run, a result
-- the forge already had, or a job that is not done). The job's own mode
-- is the mode at creation; the publisher uses the repository's mode at
-- publish time, so the two can differ. A done job's finished_at is when it
-- was published, so it needs no column of its own.
-- outcome_check: JSON of what became of the published result, in the
-- feature's own shape (features.OutcomeChecker), {"gone":true} when the
-- subject could not be read any more; NULL until checked.
-- outcome_checked_at: when outcome_check was written, 0 until then.
-- outcome_check_tries: failed checks so far (forge trouble); the check is
-- given up after a few, leaving outcome_check NULL.
-- outcome_check_next_at: the next check is not tried before this time, 0
-- for "as soon as the delay passed".
-- Owner: jobs.
ALTER TABLE jobs ADD COLUMN published_mode TEXT NOT NULL DEFAULT '';
ALTER TABLE jobs ADD COLUMN outcome_check TEXT;
ALTER TABLE jobs ADD COLUMN outcome_checked_at INTEGER NOT NULL DEFAULT 0;
ALTER TABLE jobs ADD COLUMN outcome_check_tries INTEGER NOT NULL DEFAULT 0;
ALTER TABLE jobs ADD COLUMN outcome_check_next_at INTEGER NOT NULL DEFAULT 0;

-- Jobs published before this migration were all published in their own
-- mode as far as the database can tell; preview.posted says whether
-- anything was written.
UPDATE jobs SET published_mode = mode
    WHERE state = 'done' AND dry_run = 0 AND mode IN ('apply', 'suggest')
      AND preview IS NOT NULL AND json_valid(preview) AND json_extract(preview, '$.posted') = 1;

-- The outcome step looks for unchecked published jobs every minute.
CREATE INDEX jobs_outcome_due ON jobs (finished_at)
    WHERE published_mode != '' AND outcome_checked_at = 0;

-- +goose Down
DROP INDEX jobs_outcome_due;
ALTER TABLE jobs DROP COLUMN outcome_check_next_at;
ALTER TABLE jobs DROP COLUMN outcome_check_tries;
ALTER TABLE jobs DROP COLUMN outcome_checked_at;
ALTER TABLE jobs DROP COLUMN outcome_check;
ALTER TABLE jobs DROP COLUMN published_mode;
