-- +goose Up
-- Conventions as in 00001.
--
-- Connections stop being GitHub Apps in the schema: every platform adapter
-- keeps what an admin enters in connections.config (a JSON object of
-- strings, keyed by the platform's field keys) and what it learns from the
-- platform in connections.driver_state (a JSON object only the adapter
-- reads). The GitHub adapter's config is {"app_id": ...}; its state is
-- {"slug": ..., "installations": {login: id}}, either member left out when
-- unknown. private_key keeps its name: SecretBox binds the sealed value to
-- "connections.private_key:<id>", so a new name would stop stored secrets
-- from opening.
-- Owner: forge.
ALTER TABLE connections ADD COLUMN config TEXT NOT NULL DEFAULT '{}';
ALTER TABLE connections ADD COLUMN driver_state TEXT NOT NULL DEFAULT '{}';

UPDATE connections SET
    config = CASE WHEN app_id = '' THEN '{}' ELSE json_object('app_id', app_id) END,
    driver_state = json_patch(
        CASE WHEN app_slug = '' THEN '{}' ELSE json_object('slug', app_slug) END,
        CASE WHEN json_valid(installation_ids) AND installation_ids <> '{}'
             THEN json_object('installations', json(installation_ids)) ELSE '{}' END);

ALTER TABLE connections DROP COLUMN app_id;
ALTER TABLE connections DROP COLUMN app_slug;
ALTER TABLE connections DROP COLUMN installation_ids;

-- +goose Down
ALTER TABLE connections ADD COLUMN app_id TEXT NOT NULL DEFAULT '';
ALTER TABLE connections ADD COLUMN installation_ids TEXT NOT NULL DEFAULT '{}';
ALTER TABLE connections ADD COLUMN app_slug TEXT NOT NULL DEFAULT '';

UPDATE connections SET
    app_id = coalesce(json_extract(config, '$.app_id'), ''),
    app_slug = coalesce(json_extract(driver_state, '$.slug'), ''),
    installation_ids = coalesce(json_extract(driver_state, '$.installations'), '{}');

ALTER TABLE connections DROP COLUMN config;
ALTER TABLE connections DROP COLUMN driver_state;
