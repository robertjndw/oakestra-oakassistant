-- +goose Up
-- Conventions as in 00001.
--
-- connections.handle: the login of an ordinary forge account that stands in
-- for the App's bot, '' for none. Forges let people request reviews from
-- and mention accounts, not Apps, so a review request or a "@handle"
-- command naming this login reaches the bot. Only the login is stored: the
-- addon never acts as that account and holds no credentials for it.
-- Owner: forge.
ALTER TABLE connections ADD COLUMN handle TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE connections DROP COLUMN handle;
