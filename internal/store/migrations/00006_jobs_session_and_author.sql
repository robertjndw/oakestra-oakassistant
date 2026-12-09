-- +goose Up
-- Conventions as in 00001.
-- Owner: jobs.

-- bootstrap_hash: the sha256 of the job token from the service definition
-- once the runner traded it for a session token at GET spec ('' before
-- that). token_hash holds the session token's hash from then on. The spent
-- hash is kept only to recognise a second use of the start token, which
-- means someone else read the service definition; the job is then stopped.
ALTER TABLE jobs ADD COLUMN bootstrap_hash TEXT NOT NULL DEFAULT '';

-- author: the login whose action triggered an automatic job ('' for
-- manual jobs and follow-ups). automatic: 1 for jobs the poller queued
-- from public input without a command of someone with write access. Both
-- feed the per-repository and per-author caps on automatic jobs.
ALTER TABLE jobs ADD COLUMN author TEXT NOT NULL DEFAULT '';
ALTER TABLE jobs ADD COLUMN automatic INTEGER NOT NULL DEFAULT 0;
CREATE INDEX jobs_automatic ON jobs (repository_id, automatic, created_at);

-- +goose Down
DROP INDEX jobs_automatic;
ALTER TABLE jobs DROP COLUMN automatic;
ALTER TABLE jobs DROP COLUMN author;
ALTER TABLE jobs DROP COLUMN bootstrap_hash;
