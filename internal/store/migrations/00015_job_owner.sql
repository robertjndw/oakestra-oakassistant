-- +goose Up
-- Conventions as in 00001.

-- owner: the part of the server that queued the job and decides what it
-- is for (jobs.Owner, registered under this name). Every row from before
-- the column belongs to the fixed features, whose owner is 'features'
-- (jobs.LegacyOwner), so a restart hands each job back to the code that
-- queued it.
-- Owner: jobs.
ALTER TABLE jobs ADD COLUMN owner TEXT NOT NULL DEFAULT 'features';

-- +goose Down
ALTER TABLE jobs DROP COLUMN owner;
