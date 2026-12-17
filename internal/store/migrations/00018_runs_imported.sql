-- +goose Up
-- Conventions as in 00001.

-- imported: 1 for a run the one-off import of the fixed features wrote
-- (package legacyimport): a fix issue run carried over as a waiting run,
-- one that was ended with a note because its job could not be carried
-- over, or a record that the features handled an item (outcome
-- 'imported'), which keeps the same trigger from handling it again. Such a
-- run has no rows of what happened before it, so it is never retried.
-- Owner: engine.
ALTER TABLE runs ADD COLUMN imported INTEGER NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE runs DROP COLUMN imported;
