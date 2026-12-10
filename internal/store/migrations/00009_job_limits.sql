-- +goose Up
-- Conventions as in 00001.

-- limits: the limits a job was launched with, as JSON
-- {"max_steps", "token_ceiling", "request_ceiling", "context_tokens",
-- "max_completion_tokens"}; '' until the first launch, and again after a
-- manual retry, which computes them anew. An automatic retry keeps them, so
-- a settings change never moves the limits under a job that already runs.
-- Owner: jobs.
ALTER TABLE jobs ADD COLUMN limits TEXT NOT NULL DEFAULT '';

-- job_token_budget used to be the limit people tuned and is now only a
-- ceiling against a runaway model, derived from the steps unless set; a
-- leftover value sized for the old meaning would keep failing jobs.
-- job_request_budget is gone: the request ceiling follows the steps.
DELETE FROM settings WHERE key IN ('job_token_budget', 'job_request_budget');

-- +goose Down
ALTER TABLE jobs DROP COLUMN limits;
