-- +goose Up

-- cap_skips: the last poll in which triggers were skipped by a cap on
-- automatic runs, as JSON {"at": <unix ms>, "count": n, "text": "..."}; ''
-- while that never happened. The next good poll clears last_error, and the
-- skipped triggers do not come again. text is a sentence for people.
-- Owner: poller.
ALTER TABLE repositories ADD COLUMN cap_skips TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE repositories DROP COLUMN cap_skips;
