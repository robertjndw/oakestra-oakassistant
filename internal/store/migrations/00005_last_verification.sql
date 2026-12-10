-- +goose Up
-- Conventions as in 00001.
--
-- last_verification: the outcome of the last self-check, as JSON
-- {"checks": [...], "at": <unix ms>, "config": "<fingerprint>"}; '' until the
-- first check. The setup checklist shows it instead of checking again on
-- every page load (an LLM check costs a model call), and it survives a
-- restart. config fingerprints the settings that were checked, so a result
-- for an address, model or key that has changed since is not shown as
-- current.
-- Owner: llm.
ALTER TABLE llm_endpoints ADD COLUMN last_verification TEXT NOT NULL DEFAULT '';
-- Owner: forge.
ALTER TABLE connections ADD COLUMN last_verification TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE connections DROP COLUMN last_verification;
ALTER TABLE llm_endpoints DROP COLUMN last_verification;
