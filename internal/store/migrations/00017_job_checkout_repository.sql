-- +goose Up
-- Conventions as in 00001.

-- checkout_repository_id: the repository whose read-only clone token the
-- job's runner was given, written when the runner fetches its spec and
-- before any change set can be uploaded. A change set can only have been
-- made in that repository, so a step that commits one goes by this column,
-- never by what the runner or a workflow input says. '' until the first
-- spec was served.
-- Owner: jobs.
ALTER TABLE jobs ADD COLUMN checkout_repository_id TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE jobs DROP COLUMN checkout_repository_id;
