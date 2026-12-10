-- +goose Up
-- Retry budget and follow-up jobs. Conventions as in 00001.
-- Owner: jobs.

-- retry_base: the attempt count when the job was last requeued by hand
-- (admin retry or a comment command). Automatic retries are counted from
-- here, so a manual retry gets the full automatic budget again while
-- attempt keeps growing and every attempt keeps its own service name.
-- parent_job_id: the job whose published result queued this one as a
-- follow-up (issue_triage -> bug_enrichment); '' otherwise. A job with a
-- parent never queues follow-ups itself, which bounds every chain at one
-- step.
ALTER TABLE jobs ADD COLUMN retry_base INTEGER NOT NULL DEFAULT 0;
ALTER TABLE jobs ADD COLUMN parent_job_id TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE jobs DROP COLUMN parent_job_id;
ALTER TABLE jobs DROP COLUMN retry_base;
