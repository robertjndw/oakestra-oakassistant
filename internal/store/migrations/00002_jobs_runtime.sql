-- +goose Up
-- What the job state machine, the job API and the admin API need beyond
-- the jobs row of 00001. Conventions as in 00001.
-- Owner: jobs (both tables).

-- subject_*: what the UI lists (kind is "pull" or "issue"), copied from
-- the trigger so the list needs no forge call.
-- mode: the feature mode when the job was created; the publisher uses the
-- repository's mode at publish time and this one only for dry runs.
-- dry_run: the publisher renders preview and writes nothing to the forge.
-- llm_endpoint_id/model: resolved when the job launches; the LLM proxy
-- resolves the key again per request so a rotated key takes effect.
-- deployed_at: the instance was requested; a server that adopts a
-- service after a crash deploys only when this is NULL and the service
-- has no instance.
-- service_deleted: 1 once the Oakestra service of service_name is gone.
-- The orphan scan treats every name of a row with 0 as owned.
-- next_attempt_at: a queued job (retry backoff) or a publishing job
-- (forge backoff) is not touched before this time.
-- outcome: the runner's stop reason ("finished", "max_steps", ...).
-- error_kind: the runner's classification of an incomplete run (auth,
-- quota, transient, ...); it decides whether the attempt is retried.
-- preview: JSON of what the publisher posted, or would post on a dry
-- run. transcript: JSON summary of the agent run (no message bodies).
ALTER TABLE jobs ADD COLUMN subject_kind TEXT NOT NULL DEFAULT '';
ALTER TABLE jobs ADD COLUMN subject_title TEXT NOT NULL DEFAULT '';
ALTER TABLE jobs ADD COLUMN subject_url TEXT NOT NULL DEFAULT '';
ALTER TABLE jobs ADD COLUMN mode TEXT NOT NULL DEFAULT '';
ALTER TABLE jobs ADD COLUMN dry_run INTEGER NOT NULL DEFAULT 0;
ALTER TABLE jobs ADD COLUMN llm_endpoint_id TEXT NOT NULL DEFAULT '';
ALTER TABLE jobs ADD COLUMN model TEXT NOT NULL DEFAULT '';
ALTER TABLE jobs ADD COLUMN deployed_at INTEGER;
ALTER TABLE jobs ADD COLUMN service_deleted INTEGER NOT NULL DEFAULT 0;
ALTER TABLE jobs ADD COLUMN next_attempt_at INTEGER;
ALTER TABLE jobs ADD COLUMN publish_attempts INTEGER NOT NULL DEFAULT 0;
ALTER TABLE jobs ADD COLUMN outcome TEXT NOT NULL DEFAULT '';
ALTER TABLE jobs ADD COLUMN error_kind TEXT NOT NULL DEFAULT '';
ALTER TABLE jobs ADD COLUMN preview TEXT;
ALTER TABLE jobs ADD COLUMN transcript TEXT;
ALTER TABLE jobs ADD COLUMN llm_requests INTEGER NOT NULL DEFAULT 0;
ALTER TABLE jobs ADD COLUMN llm_prompt_tokens INTEGER NOT NULL DEFAULT 0;
ALTER TABLE jobs ADD COLUMN llm_completion_tokens INTEGER NOT NULL DEFAULT 0;

-- The previous review round and the per-subject listing look jobs up by
-- subject.
CREATE INDEX jobs_subject ON jobs (repository_id, feature, number, finished_at);

-- job_events: progress lines a runner posted, for the UI. Capped per job
-- by the job API.
CREATE TABLE job_events (
    job_id  TEXT NOT NULL REFERENCES jobs (id) ON DELETE CASCADE,
    seq     INTEGER NOT NULL,
    at      INTEGER NOT NULL,
    message TEXT NOT NULL,
    PRIMARY KEY (job_id, seq)
);

-- +goose Down
DROP TABLE job_events;
DROP INDEX jobs_subject;
ALTER TABLE jobs DROP COLUMN llm_completion_tokens;
ALTER TABLE jobs DROP COLUMN llm_prompt_tokens;
ALTER TABLE jobs DROP COLUMN llm_requests;
ALTER TABLE jobs DROP COLUMN transcript;
ALTER TABLE jobs DROP COLUMN preview;
ALTER TABLE jobs DROP COLUMN error_kind;
ALTER TABLE jobs DROP COLUMN outcome;
ALTER TABLE jobs DROP COLUMN publish_attempts;
ALTER TABLE jobs DROP COLUMN next_attempt_at;
ALTER TABLE jobs DROP COLUMN service_deleted;
ALTER TABLE jobs DROP COLUMN deployed_at;
ALTER TABLE jobs DROP COLUMN model;
ALTER TABLE jobs DROP COLUMN llm_endpoint_id;
ALTER TABLE jobs DROP COLUMN dry_run;
ALTER TABLE jobs DROP COLUMN mode;
ALTER TABLE jobs DROP COLUMN subject_url;
ALTER TABLE jobs DROP COLUMN subject_title;
ALTER TABLE jobs DROP COLUMN subject_kind;
