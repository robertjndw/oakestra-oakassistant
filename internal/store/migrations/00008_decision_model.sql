-- +goose Up
-- Conventions as in 00001.

-- decision_model: the structured decision model this endpoint serves
-- (POST /systemone or /decisions), '' for none. There is one decision model
-- for the whole addon, like there is one default endpoint, so at most one
-- row has it (llm_endpoints_one_decision). An endpoint with a decision model
-- may leave default_model empty: a decisions-only server that is never
-- asked to chat.
-- decision_api: which of the two routes the last decision check found
-- working ('systemone' or 'decisions'), '' until a check found one.
-- decision_verification: the last decision check as JSON, shaped like
-- last_verification (00005) with its own fingerprint of address, key and
-- decision model; '' until the first check.
-- Owner: llm.
ALTER TABLE llm_endpoints ADD COLUMN decision_model TEXT NOT NULL DEFAULT '';
ALTER TABLE llm_endpoints ADD COLUMN decision_api TEXT NOT NULL DEFAULT '';
ALTER TABLE llm_endpoints ADD COLUMN decision_verification TEXT NOT NULL DEFAULT '';
CREATE UNIQUE INDEX llm_endpoints_one_decision ON llm_endpoints ((decision_model != ''))
    WHERE decision_model != '';

-- decision_model and decision_endpoint_id: the decision model a job was
-- given at launch and the endpoint serving it, '' when the job had none
-- (none configured, or its last check failed). Kept on the job so the
-- proxy forces the model the launch decided on, not whatever is configured
-- when the runner asks.
-- Owner: jobs.
ALTER TABLE jobs ADD COLUMN decision_model TEXT NOT NULL DEFAULT '';
ALTER TABLE jobs ADD COLUMN decision_endpoint_id TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE jobs DROP COLUMN decision_endpoint_id;
ALTER TABLE jobs DROP COLUMN decision_model;
DROP INDEX llm_endpoints_one_decision;
ALTER TABLE llm_endpoints DROP COLUMN decision_verification;
ALTER TABLE llm_endpoints DROP COLUMN decision_api;
ALTER TABLE llm_endpoints DROP COLUMN decision_model;
