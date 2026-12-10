-- +goose Up
-- Conventions as in 00001.
--
-- connections.app_slug: the forge App's URL slug, learned from the forge the
-- first time the App's identity is fetched; '' until then. The UI builds the
-- install link from it, so it must survive restarts.
-- Owner: forge.
ALTER TABLE connections ADD COLUMN app_slug TEXT NOT NULL DEFAULT '';

-- repositories.last_error used to hold the raw error text of a failed poll.
-- It is shown to people now and is written as a sentence from here on, so
-- the old values go; the next poll of each repository writes a fresh one.
-- Owner: poller.
UPDATE repositories SET last_error = '' WHERE last_error <> '';

-- +goose Down
ALTER TABLE connections DROP COLUMN app_slug;
