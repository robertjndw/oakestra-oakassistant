-- +goose Up
-- Conventions as in 00001.
--
-- runs.repository_id and jobs.repository_id become nullable: a workflow
-- whose triggers have no item (a webhook, a schedule, a manual form) runs
-- without a repository, and so do the jobs of its agent steps that check
-- nothing out. NULL means none; code reads it as ''.
--
-- SQLite cannot drop NOT NULL in place, so both tables are rebuilt. Foreign
-- keys are on and goose runs this in one transaction, where PRAGMA
-- foreign_keys cannot be changed; dropping a table deletes its rows first,
-- and that delete cascades into every child table still referencing it. So
-- every child is copied aside and dropped before its parent, the parents
-- are rebuilt, the children recreated exactly as they were (columns,
-- constraints and indexes) and filled again, parents first.

CREATE TABLE m19_runs AS SELECT * FROM runs;
CREATE TABLE m19_run_steps AS SELECT * FROM run_steps;
CREATE TABLE m19_run_jobs AS SELECT * FROM run_jobs;
CREATE TABLE m19_run_events AS SELECT * FROM run_events;
CREATE TABLE m19_run_targets AS SELECT * FROM run_targets;
CREATE TABLE m19_jobs AS SELECT * FROM jobs;
CREATE TABLE m19_job_events AS SELECT * FROM job_events;
CREATE TABLE m19_job_changes AS SELECT * FROM job_changes;

DROP TABLE run_steps;
DROP TABLE run_jobs;
DROP TABLE run_events;
DROP TABLE run_targets;
DROP TABLE job_events;
DROP TABLE job_changes;
DROP TABLE runs;
DROP TABLE jobs;

-- runs as in 00016 and 00018, repository_id nullable. A run without a
-- repository has item_kind '' and item_number 0.
-- Owner: engine.
CREATE TABLE runs (
    id            TEXT PRIMARY KEY,
    workflow_id   TEXT NOT NULL REFERENCES workflows (id),
    version       INTEGER NOT NULL,
    repository_id TEXT REFERENCES repositories (id) ON DELETE CASCADE,
    item_kind     TEXT NOT NULL,
    item_number   INTEGER NOT NULL,
    dedupe_key    TEXT NOT NULL UNIQUE,
    state         TEXT NOT NULL,
    finally_state TEXT NOT NULL DEFAULT '',
    cond_state    TEXT NOT NULL DEFAULT '',
    decisions     TEXT NOT NULL DEFAULT '{}',
    data          TEXT NOT NULL DEFAULT '{}',
    automatic     INTEGER NOT NULL DEFAULT 0,
    author        TEXT NOT NULL DEFAULT '',
    dry_run       INTEGER NOT NULL DEFAULT 0,
    parent_run_id TEXT NOT NULL DEFAULT '',
    outcome       TEXT NOT NULL DEFAULT '',
    reason        TEXT NOT NULL DEFAULT '',
    end_step      TEXT NOT NULL DEFAULT '',
    end_event     TEXT NOT NULL DEFAULT '{}',
    end_row       TEXT NOT NULL DEFAULT '',
    note          TEXT NOT NULL DEFAULT '',
    next_at       INTEGER,
    watched_at    INTEGER NOT NULL DEFAULT 0,
    problem       TEXT NOT NULL DEFAULT '',
    problem_since INTEGER,
    created_at    INTEGER NOT NULL,
    updated_at    INTEGER NOT NULL,
    ended_at      INTEGER,
    imported      INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX runs_work ON runs (next_at) WHERE state IN ('running', 'waiting') OR finally_state = 'pending';
CREATE INDEX runs_item ON runs (repository_id, item_kind, item_number) WHERE state IN ('running', 'waiting');
CREATE INDEX runs_caps ON runs (repository_id, automatic, created_at);
CREATE INDEX runs_skipped ON runs (ended_at) WHERE state = 'skipped';
-- The flood cap of runs without a repository counts them per workflow.
CREATE INDEX runs_workflow_caps ON runs (workflow_id, automatic, state) WHERE repository_id IS NULL;

-- jobs as in 00001 and the ALTERs since, repository_id nullable.
-- Owner: jobs.
CREATE TABLE jobs (
    id                     TEXT PRIMARY KEY,
    repository_id          TEXT REFERENCES repositories (id) ON DELETE CASCADE,
    feature                TEXT NOT NULL,
    dedupe_key             TEXT NOT NULL UNIQUE,
    number                 INTEGER NOT NULL DEFAULT 0,
    head_sha               TEXT NOT NULL DEFAULT '',
    event                  TEXT NOT NULL DEFAULT '{}',
    state                  TEXT NOT NULL,
    attempt                INTEGER NOT NULL DEFAULT 0,
    service_name           TEXT NOT NULL DEFAULT '',
    service_id             TEXT NOT NULL DEFAULT '',
    token_hash             TEXT NOT NULL DEFAULT '',
    result                 TEXT,
    error                  TEXT NOT NULL DEFAULT '',
    state_since            INTEGER NOT NULL,
    created_at             INTEGER NOT NULL,
    started_at             INTEGER,
    finished_at            INTEGER,
    updated_at             INTEGER NOT NULL,
    subject_kind           TEXT NOT NULL DEFAULT '',
    subject_title          TEXT NOT NULL DEFAULT '',
    subject_url            TEXT NOT NULL DEFAULT '',
    mode                   TEXT NOT NULL DEFAULT '',
    dry_run                INTEGER NOT NULL DEFAULT 0,
    llm_endpoint_id        TEXT NOT NULL DEFAULT '',
    model                  TEXT NOT NULL DEFAULT '',
    deployed_at            INTEGER,
    service_deleted        INTEGER NOT NULL DEFAULT 0,
    next_attempt_at        INTEGER,
    publish_attempts       INTEGER NOT NULL DEFAULT 0,
    outcome                TEXT NOT NULL DEFAULT '',
    error_kind             TEXT NOT NULL DEFAULT '',
    preview                TEXT,
    transcript             TEXT,
    llm_requests           INTEGER NOT NULL DEFAULT 0,
    llm_prompt_tokens      INTEGER NOT NULL DEFAULT 0,
    llm_completion_tokens  INTEGER NOT NULL DEFAULT 0,
    retry_base             INTEGER NOT NULL DEFAULT 0,
    parent_job_id          TEXT NOT NULL DEFAULT '',
    bootstrap_hash         TEXT NOT NULL DEFAULT '',
    author                 TEXT NOT NULL DEFAULT '',
    automatic              INTEGER NOT NULL DEFAULT 0,
    decision_model         TEXT NOT NULL DEFAULT '',
    decision_endpoint_id   TEXT NOT NULL DEFAULT '',
    limits                 TEXT NOT NULL DEFAULT '',
    published_mode         TEXT NOT NULL DEFAULT '',
    outcome_check          TEXT,
    outcome_checked_at     INTEGER NOT NULL DEFAULT 0,
    outcome_check_tries    INTEGER NOT NULL DEFAULT 0,
    outcome_check_next_at  INTEGER NOT NULL DEFAULT 0,
    phase                  TEXT NOT NULL DEFAULT '',
    owner                  TEXT NOT NULL DEFAULT 'features',
    checkout_repository_id TEXT NOT NULL DEFAULT ''
);
CREATE INDEX jobs_state ON jobs (state);
CREATE INDEX jobs_repository ON jobs (repository_id, created_at);
CREATE INDEX jobs_subject ON jobs (repository_id, feature, number, finished_at);
CREATE INDEX jobs_automatic ON jobs (repository_id, automatic, created_at);
CREATE INDEX jobs_service_pending ON jobs (service_deleted, service_name)
    WHERE service_name != '' AND service_deleted = 0;
CREATE INDEX jobs_outcome_due ON jobs (finished_at)
    WHERE published_mode != '' AND outcome_checked_at = 0;

-- The children, exactly as 00002, 00013 and 00016 created them.
CREATE TABLE job_events (
    job_id  TEXT NOT NULL REFERENCES jobs (id) ON DELETE CASCADE,
    seq     INTEGER NOT NULL,
    at      INTEGER NOT NULL,
    message TEXT NOT NULL,
    PRIMARY KEY (job_id, seq)
);
CREATE TABLE job_changes (
    job_id     TEXT PRIMARY KEY REFERENCES jobs (id) ON DELETE CASCADE,
    base_sha   TEXT NOT NULL DEFAULT '',
    files      TEXT NOT NULL DEFAULT '[]',
    bytes      INTEGER NOT NULL DEFAULT 0,
    created_at INTEGER NOT NULL
);
CREATE TABLE run_steps (
    id                  TEXT PRIMARY KEY,
    run_id              TEXT NOT NULL REFERENCES runs (id) ON DELETE CASCADE,
    path                TEXT NOT NULL,
    iteration           TEXT NOT NULL DEFAULT '',
    step_id             TEXT NOT NULL DEFAULT '',
    kind                TEXT NOT NULL,
    uses                TEXT NOT NULL DEFAULT '',
    state               TEXT NOT NULL,
    outcome             TEXT NOT NULL DEFAULT '',
    outputs             TEXT NOT NULL DEFAULT '{}',
    event               TEXT NOT NULL DEFAULT '{}',
    preview             TEXT,
    inputs              TEXT NOT NULL DEFAULT '{}',
    claim               TEXT NOT NULL DEFAULT '',
    watch               TEXT NOT NULL DEFAULT '{}',
    error               TEXT NOT NULL DEFAULT '',
    note                TEXT NOT NULL DEFAULT '',
    attempt             INTEGER NOT NULL DEFAULT 1,
    tries               INTEGER NOT NULL DEFAULT 0,
    next_at             INTEGER,
    job_key             TEXT NOT NULL DEFAULT '',
    job_schema          TEXT NOT NULL DEFAULT '',
    job_id              TEXT NOT NULL DEFAULT '',
    deadline            INTEGER,
    outcome_due_at      INTEGER,
    outcome_check       TEXT NOT NULL DEFAULT '',
    outcome_tries       INTEGER NOT NULL DEFAULT 0,
    started_at          INTEGER NOT NULL,
    finished_at         INTEGER,
    updated_at          INTEGER NOT NULL,
    UNIQUE (run_id, path, iteration)
);
CREATE INDEX run_steps_job ON run_steps (job_key) WHERE job_key != '';
CREATE INDEX run_steps_outcome ON run_steps (outcome_due_at) WHERE outcome_due_at IS NOT NULL AND outcome_check = '';
CREATE INDEX run_steps_previous ON run_steps (step_id, finished_at) WHERE state = 'done' AND step_id != '';
CREATE TABLE run_jobs (
    job_key    TEXT PRIMARY KEY,
    run_id     TEXT NOT NULL REFERENCES runs (id) ON DELETE CASCADE,
    row_id     TEXT NOT NULL,
    job_id     TEXT NOT NULL DEFAULT '',
    changes    TEXT NOT NULL DEFAULT '',
    retired    INTEGER NOT NULL DEFAULT 0,
    cancelled  INTEGER NOT NULL DEFAULT 0,
    created_at INTEGER NOT NULL
);
CREATE INDEX run_jobs_row ON run_jobs (row_id);
CREATE INDEX run_jobs_job ON run_jobs (job_id) WHERE job_id != '';
CREATE INDEX run_jobs_cleanup ON run_jobs (job_key) WHERE (retired = 1 AND cancelled = 0) OR changes = 'release';
CREATE TABLE run_events (
    run_id     TEXT NOT NULL REFERENCES runs (id) ON DELETE CASCADE,
    trigger_id TEXT NOT NULL,
    use        TEXT NOT NULL,
    event      TEXT NOT NULL DEFAULT '{}',
    used_at    INTEGER,
    created_at INTEGER NOT NULL,
    PRIMARY KEY (run_id, trigger_id)
);
CREATE TABLE run_targets (
    run_id        TEXT NOT NULL REFERENCES runs (id) ON DELETE CASCADE,
    repository_id TEXT NOT NULL,
    item_kind     TEXT NOT NULL,
    item_number   INTEGER NOT NULL,
    PRIMARY KEY (run_id, repository_id, item_kind, item_number)
);
CREATE INDEX run_targets_item ON run_targets (repository_id, item_kind, item_number);

-- Columns are named, so the copy does not depend on the order CREATE TABLE
-- AS gave them.
INSERT INTO runs (id, workflow_id, version, repository_id, item_kind, item_number, dedupe_key, state, finally_state,
    cond_state, decisions, data, automatic, author, dry_run, parent_run_id, outcome, reason, end_step, end_event, end_row,
    note, next_at, watched_at, problem, problem_since, created_at, updated_at, ended_at, imported)
SELECT id, workflow_id, version, repository_id, item_kind, item_number, dedupe_key, state, finally_state,
    cond_state, decisions, data, automatic, author, dry_run, parent_run_id, outcome, reason, end_step, end_event, end_row,
    note, next_at, watched_at, problem, problem_since, created_at, updated_at, ended_at, imported FROM m19_runs;
INSERT INTO jobs (id, repository_id, feature, dedupe_key, number, head_sha, event, state, attempt, service_name,
    service_id, token_hash, result, error, state_since, created_at, started_at, finished_at, updated_at, subject_kind,
    subject_title, subject_url, mode, dry_run, llm_endpoint_id, model, deployed_at, service_deleted, next_attempt_at,
    publish_attempts, outcome, error_kind, preview, transcript, llm_requests, llm_prompt_tokens, llm_completion_tokens,
    retry_base, parent_job_id, bootstrap_hash, author, automatic, decision_model, decision_endpoint_id, limits,
    published_mode, outcome_check, outcome_checked_at, outcome_check_tries, outcome_check_next_at, phase, owner,
    checkout_repository_id)
SELECT id, repository_id, feature, dedupe_key, number, head_sha, event, state, attempt, service_name,
    service_id, token_hash, result, error, state_since, created_at, started_at, finished_at, updated_at, subject_kind,
    subject_title, subject_url, mode, dry_run, llm_endpoint_id, model, deployed_at, service_deleted, next_attempt_at,
    publish_attempts, outcome, error_kind, preview, transcript, llm_requests, llm_prompt_tokens, llm_completion_tokens,
    retry_base, parent_job_id, bootstrap_hash, author, automatic, decision_model, decision_endpoint_id, limits,
    published_mode, outcome_check, outcome_checked_at, outcome_check_tries, outcome_check_next_at, phase, owner,
    checkout_repository_id FROM m19_jobs;
INSERT INTO job_events (job_id, seq, at, message) SELECT job_id, seq, at, message FROM m19_job_events;
INSERT INTO job_changes (job_id, base_sha, files, bytes, created_at)
SELECT job_id, base_sha, files, bytes, created_at FROM m19_job_changes;
INSERT INTO run_steps (id, run_id, path, iteration, step_id, kind, uses, state, outcome, outputs, event, preview, inputs,
    claim, watch, error, note, attempt, tries, next_at, job_key, job_schema, job_id, deadline, outcome_due_at,
    outcome_check, outcome_tries, started_at, finished_at, updated_at)
SELECT id, run_id, path, iteration, step_id, kind, uses, state, outcome, outputs, event, preview, inputs,
    claim, watch, error, note, attempt, tries, next_at, job_key, job_schema, job_id, deadline, outcome_due_at,
    outcome_check, outcome_tries, started_at, finished_at, updated_at FROM m19_run_steps;
INSERT INTO run_jobs (job_key, run_id, row_id, job_id, changes, retired, cancelled, created_at)
SELECT job_key, run_id, row_id, job_id, changes, retired, cancelled, created_at FROM m19_run_jobs;
INSERT INTO run_events (run_id, trigger_id, use, event, used_at, created_at)
SELECT run_id, trigger_id, use, event, used_at, created_at FROM m19_run_events;
INSERT INTO run_targets (run_id, repository_id, item_kind, item_number)
SELECT run_id, repository_id, item_kind, item_number FROM m19_run_targets;

DROP TABLE m19_runs;
DROP TABLE m19_run_steps;
DROP TABLE m19_run_jobs;
DROP TABLE m19_run_events;
DROP TABLE m19_run_targets;
DROP TABLE m19_jobs;
DROP TABLE m19_job_events;
DROP TABLE m19_job_changes;

-- workflow_triggers: what a workflow's triggers without an item keep
-- outside the definition, one row per trigger of the current version,
-- matched by trigger_key on every save, so a webhook's address and secret
-- survive edits. trigger_key is the trigger's id, or its event and place
-- (schedule.due#1) for a trigger without one.
-- id: the trigger's public id, random, the {id} of a webhook's address;
-- it says nothing about the workflow.
-- secret: a webhook's shared secret, sealed with associated data
-- "workflow_triggers.secret:<id>"; '' until an admin sets one, and a
-- webhook without a secret accepts nothing.
-- next_due_at: a schedule's next due time, NULL for other triggers;
-- moved forward in the transaction that inserts the run of the time it
-- replaces, so one due time never gives two runs.
-- spec: what next_due_at was computed from (the trigger's with, as JSON),
-- so a save that leaves the schedule alone keeps its due time.
-- last_error: a sentence about the trigger's last failure, '' for none.
-- Owner: engine.
CREATE TABLE workflow_triggers (
    id            TEXT PRIMARY KEY,
    workflow_id   TEXT NOT NULL REFERENCES workflows (id) ON DELETE CASCADE,
    trigger_key   TEXT NOT NULL,
    event         TEXT NOT NULL,
    secret        TEXT NOT NULL DEFAULT '',
    next_due_at   INTEGER,
    spec          TEXT NOT NULL DEFAULT '',
    last_error    TEXT NOT NULL DEFAULT '',
    last_fired_at INTEGER,
    created_at    INTEGER NOT NULL,
    updated_at    INTEGER NOT NULL,
    UNIQUE (workflow_id, trigger_key)
);
CREATE INDEX workflow_triggers_due ON workflow_triggers (next_due_at) WHERE next_due_at IS NOT NULL;

-- +goose Down
-- Down refuses while runs or jobs without a repository exist: the old
-- tables cannot hold them, and dropping them silently would lose history.
-- The CHECK's name is the sentence SQLite reports.
CREATE TEMP TABLE m19_guard (
    n INTEGER CONSTRAINT "runs or jobs without a repository exist, so delete them before undoing migration 00019" CHECK (n = 0)
);
INSERT INTO m19_guard (n) SELECT (SELECT COUNT(*) FROM runs WHERE repository_id IS NULL)
    + (SELECT COUNT(*) FROM jobs WHERE repository_id IS NULL);
DROP TABLE m19_guard;

DROP TABLE workflow_triggers;

CREATE TABLE m19_runs AS SELECT * FROM runs;
CREATE TABLE m19_run_steps AS SELECT * FROM run_steps;
CREATE TABLE m19_run_jobs AS SELECT * FROM run_jobs;
CREATE TABLE m19_run_events AS SELECT * FROM run_events;
CREATE TABLE m19_run_targets AS SELECT * FROM run_targets;
CREATE TABLE m19_jobs AS SELECT * FROM jobs;
CREATE TABLE m19_job_events AS SELECT * FROM job_events;
CREATE TABLE m19_job_changes AS SELECT * FROM job_changes;

DROP TABLE run_steps;
DROP TABLE run_jobs;
DROP TABLE run_events;
DROP TABLE run_targets;
DROP TABLE job_events;
DROP TABLE job_changes;
DROP TABLE runs;
DROP TABLE jobs;

CREATE TABLE runs (
    id            TEXT PRIMARY KEY,
    workflow_id   TEXT NOT NULL REFERENCES workflows (id),
    version       INTEGER NOT NULL,
    repository_id TEXT NOT NULL REFERENCES repositories (id) ON DELETE CASCADE,
    item_kind     TEXT NOT NULL,
    item_number   INTEGER NOT NULL,
    dedupe_key    TEXT NOT NULL UNIQUE,
    state         TEXT NOT NULL,
    finally_state TEXT NOT NULL DEFAULT '',
    cond_state    TEXT NOT NULL DEFAULT '',
    decisions     TEXT NOT NULL DEFAULT '{}',
    data          TEXT NOT NULL DEFAULT '{}',
    automatic     INTEGER NOT NULL DEFAULT 0,
    author        TEXT NOT NULL DEFAULT '',
    dry_run       INTEGER NOT NULL DEFAULT 0,
    parent_run_id TEXT NOT NULL DEFAULT '',
    outcome       TEXT NOT NULL DEFAULT '',
    reason        TEXT NOT NULL DEFAULT '',
    end_step      TEXT NOT NULL DEFAULT '',
    end_event     TEXT NOT NULL DEFAULT '{}',
    end_row       TEXT NOT NULL DEFAULT '',
    note          TEXT NOT NULL DEFAULT '',
    next_at       INTEGER,
    watched_at    INTEGER NOT NULL DEFAULT 0,
    problem       TEXT NOT NULL DEFAULT '',
    problem_since INTEGER,
    created_at    INTEGER NOT NULL,
    updated_at    INTEGER NOT NULL,
    ended_at      INTEGER,
    imported      INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX runs_work ON runs (next_at) WHERE state IN ('running', 'waiting') OR finally_state = 'pending';
CREATE INDEX runs_item ON runs (repository_id, item_kind, item_number) WHERE state IN ('running', 'waiting');
CREATE INDEX runs_caps ON runs (repository_id, automatic, created_at);
CREATE INDEX runs_skipped ON runs (ended_at) WHERE state = 'skipped';

CREATE TABLE jobs (
    id                     TEXT PRIMARY KEY,
    repository_id          TEXT NOT NULL REFERENCES repositories (id) ON DELETE CASCADE,
    feature                TEXT NOT NULL,
    dedupe_key             TEXT NOT NULL UNIQUE,
    number                 INTEGER NOT NULL DEFAULT 0,
    head_sha               TEXT NOT NULL DEFAULT '',
    event                  TEXT NOT NULL DEFAULT '{}',
    state                  TEXT NOT NULL,
    attempt                INTEGER NOT NULL DEFAULT 0,
    service_name           TEXT NOT NULL DEFAULT '',
    service_id             TEXT NOT NULL DEFAULT '',
    token_hash             TEXT NOT NULL DEFAULT '',
    result                 TEXT,
    error                  TEXT NOT NULL DEFAULT '',
    state_since            INTEGER NOT NULL,
    created_at             INTEGER NOT NULL,
    started_at             INTEGER,
    finished_at            INTEGER,
    updated_at             INTEGER NOT NULL,
    subject_kind           TEXT NOT NULL DEFAULT '',
    subject_title          TEXT NOT NULL DEFAULT '',
    subject_url            TEXT NOT NULL DEFAULT '',
    mode                   TEXT NOT NULL DEFAULT '',
    dry_run                INTEGER NOT NULL DEFAULT 0,
    llm_endpoint_id        TEXT NOT NULL DEFAULT '',
    model                  TEXT NOT NULL DEFAULT '',
    deployed_at            INTEGER,
    service_deleted        INTEGER NOT NULL DEFAULT 0,
    next_attempt_at        INTEGER,
    publish_attempts       INTEGER NOT NULL DEFAULT 0,
    outcome                TEXT NOT NULL DEFAULT '',
    error_kind             TEXT NOT NULL DEFAULT '',
    preview                TEXT,
    transcript             TEXT,
    llm_requests           INTEGER NOT NULL DEFAULT 0,
    llm_prompt_tokens      INTEGER NOT NULL DEFAULT 0,
    llm_completion_tokens  INTEGER NOT NULL DEFAULT 0,
    retry_base             INTEGER NOT NULL DEFAULT 0,
    parent_job_id          TEXT NOT NULL DEFAULT '',
    bootstrap_hash         TEXT NOT NULL DEFAULT '',
    author                 TEXT NOT NULL DEFAULT '',
    automatic              INTEGER NOT NULL DEFAULT 0,
    decision_model         TEXT NOT NULL DEFAULT '',
    decision_endpoint_id   TEXT NOT NULL DEFAULT '',
    limits                 TEXT NOT NULL DEFAULT '',
    published_mode         TEXT NOT NULL DEFAULT '',
    outcome_check          TEXT,
    outcome_checked_at     INTEGER NOT NULL DEFAULT 0,
    outcome_check_tries    INTEGER NOT NULL DEFAULT 0,
    outcome_check_next_at  INTEGER NOT NULL DEFAULT 0,
    phase                  TEXT NOT NULL DEFAULT '',
    owner                  TEXT NOT NULL DEFAULT 'features',
    checkout_repository_id TEXT NOT NULL DEFAULT ''
);
CREATE INDEX jobs_state ON jobs (state);
CREATE INDEX jobs_repository ON jobs (repository_id, created_at);
CREATE INDEX jobs_subject ON jobs (repository_id, feature, number, finished_at);
CREATE INDEX jobs_automatic ON jobs (repository_id, automatic, created_at);
CREATE INDEX jobs_service_pending ON jobs (service_deleted, service_name)
    WHERE service_name != '' AND service_deleted = 0;
CREATE INDEX jobs_outcome_due ON jobs (finished_at)
    WHERE published_mode != '' AND outcome_checked_at = 0;

CREATE TABLE job_events (
    job_id  TEXT NOT NULL REFERENCES jobs (id) ON DELETE CASCADE,
    seq     INTEGER NOT NULL,
    at      INTEGER NOT NULL,
    message TEXT NOT NULL,
    PRIMARY KEY (job_id, seq)
);
CREATE TABLE job_changes (
    job_id     TEXT PRIMARY KEY REFERENCES jobs (id) ON DELETE CASCADE,
    base_sha   TEXT NOT NULL DEFAULT '',
    files      TEXT NOT NULL DEFAULT '[]',
    bytes      INTEGER NOT NULL DEFAULT 0,
    created_at INTEGER NOT NULL
);
CREATE TABLE run_steps (
    id                  TEXT PRIMARY KEY,
    run_id              TEXT NOT NULL REFERENCES runs (id) ON DELETE CASCADE,
    path                TEXT NOT NULL,
    iteration           TEXT NOT NULL DEFAULT '',
    step_id             TEXT NOT NULL DEFAULT '',
    kind                TEXT NOT NULL,
    uses                TEXT NOT NULL DEFAULT '',
    state               TEXT NOT NULL,
    outcome             TEXT NOT NULL DEFAULT '',
    outputs             TEXT NOT NULL DEFAULT '{}',
    event               TEXT NOT NULL DEFAULT '{}',
    preview             TEXT,
    inputs              TEXT NOT NULL DEFAULT '{}',
    claim               TEXT NOT NULL DEFAULT '',
    watch               TEXT NOT NULL DEFAULT '{}',
    error               TEXT NOT NULL DEFAULT '',
    note                TEXT NOT NULL DEFAULT '',
    attempt             INTEGER NOT NULL DEFAULT 1,
    tries               INTEGER NOT NULL DEFAULT 0,
    next_at             INTEGER,
    job_key             TEXT NOT NULL DEFAULT '',
    job_schema          TEXT NOT NULL DEFAULT '',
    job_id              TEXT NOT NULL DEFAULT '',
    deadline            INTEGER,
    outcome_due_at      INTEGER,
    outcome_check       TEXT NOT NULL DEFAULT '',
    outcome_tries       INTEGER NOT NULL DEFAULT 0,
    started_at          INTEGER NOT NULL,
    finished_at         INTEGER,
    updated_at          INTEGER NOT NULL,
    UNIQUE (run_id, path, iteration)
);
CREATE INDEX run_steps_job ON run_steps (job_key) WHERE job_key != '';
CREATE INDEX run_steps_outcome ON run_steps (outcome_due_at) WHERE outcome_due_at IS NOT NULL AND outcome_check = '';
CREATE INDEX run_steps_previous ON run_steps (step_id, finished_at) WHERE state = 'done' AND step_id != '';
CREATE TABLE run_jobs (
    job_key    TEXT PRIMARY KEY,
    run_id     TEXT NOT NULL REFERENCES runs (id) ON DELETE CASCADE,
    row_id     TEXT NOT NULL,
    job_id     TEXT NOT NULL DEFAULT '',
    changes    TEXT NOT NULL DEFAULT '',
    retired    INTEGER NOT NULL DEFAULT 0,
    cancelled  INTEGER NOT NULL DEFAULT 0,
    created_at INTEGER NOT NULL
);
CREATE INDEX run_jobs_row ON run_jobs (row_id);
CREATE INDEX run_jobs_job ON run_jobs (job_id) WHERE job_id != '';
CREATE INDEX run_jobs_cleanup ON run_jobs (job_key) WHERE (retired = 1 AND cancelled = 0) OR changes = 'release';
CREATE TABLE run_events (
    run_id     TEXT NOT NULL REFERENCES runs (id) ON DELETE CASCADE,
    trigger_id TEXT NOT NULL,
    use        TEXT NOT NULL,
    event      TEXT NOT NULL DEFAULT '{}',
    used_at    INTEGER,
    created_at INTEGER NOT NULL,
    PRIMARY KEY (run_id, trigger_id)
);
CREATE TABLE run_targets (
    run_id        TEXT NOT NULL REFERENCES runs (id) ON DELETE CASCADE,
    repository_id TEXT NOT NULL,
    item_kind     TEXT NOT NULL,
    item_number   INTEGER NOT NULL,
    PRIMARY KEY (run_id, repository_id, item_kind, item_number)
);
CREATE INDEX run_targets_item ON run_targets (repository_id, item_kind, item_number);

INSERT INTO runs (id, workflow_id, version, repository_id, item_kind, item_number, dedupe_key, state, finally_state,
    cond_state, decisions, data, automatic, author, dry_run, parent_run_id, outcome, reason, end_step, end_event, end_row,
    note, next_at, watched_at, problem, problem_since, created_at, updated_at, ended_at, imported)
SELECT id, workflow_id, version, repository_id, item_kind, item_number, dedupe_key, state, finally_state,
    cond_state, decisions, data, automatic, author, dry_run, parent_run_id, outcome, reason, end_step, end_event, end_row,
    note, next_at, watched_at, problem, problem_since, created_at, updated_at, ended_at, imported FROM m19_runs;
INSERT INTO jobs (id, repository_id, feature, dedupe_key, number, head_sha, event, state, attempt, service_name,
    service_id, token_hash, result, error, state_since, created_at, started_at, finished_at, updated_at, subject_kind,
    subject_title, subject_url, mode, dry_run, llm_endpoint_id, model, deployed_at, service_deleted, next_attempt_at,
    publish_attempts, outcome, error_kind, preview, transcript, llm_requests, llm_prompt_tokens, llm_completion_tokens,
    retry_base, parent_job_id, bootstrap_hash, author, automatic, decision_model, decision_endpoint_id, limits,
    published_mode, outcome_check, outcome_checked_at, outcome_check_tries, outcome_check_next_at, phase, owner,
    checkout_repository_id)
SELECT id, repository_id, feature, dedupe_key, number, head_sha, event, state, attempt, service_name,
    service_id, token_hash, result, error, state_since, created_at, started_at, finished_at, updated_at, subject_kind,
    subject_title, subject_url, mode, dry_run, llm_endpoint_id, model, deployed_at, service_deleted, next_attempt_at,
    publish_attempts, outcome, error_kind, preview, transcript, llm_requests, llm_prompt_tokens, llm_completion_tokens,
    retry_base, parent_job_id, bootstrap_hash, author, automatic, decision_model, decision_endpoint_id, limits,
    published_mode, outcome_check, outcome_checked_at, outcome_check_tries, outcome_check_next_at, phase, owner,
    checkout_repository_id FROM m19_jobs;
INSERT INTO job_events (job_id, seq, at, message) SELECT job_id, seq, at, message FROM m19_job_events;
INSERT INTO job_changes (job_id, base_sha, files, bytes, created_at)
SELECT job_id, base_sha, files, bytes, created_at FROM m19_job_changes;
INSERT INTO run_steps (id, run_id, path, iteration, step_id, kind, uses, state, outcome, outputs, event, preview, inputs,
    claim, watch, error, note, attempt, tries, next_at, job_key, job_schema, job_id, deadline, outcome_due_at,
    outcome_check, outcome_tries, started_at, finished_at, updated_at)
SELECT id, run_id, path, iteration, step_id, kind, uses, state, outcome, outputs, event, preview, inputs,
    claim, watch, error, note, attempt, tries, next_at, job_key, job_schema, job_id, deadline, outcome_due_at,
    outcome_check, outcome_tries, started_at, finished_at, updated_at FROM m19_run_steps;
INSERT INTO run_jobs (job_key, run_id, row_id, job_id, changes, retired, cancelled, created_at)
SELECT job_key, run_id, row_id, job_id, changes, retired, cancelled, created_at FROM m19_run_jobs;
INSERT INTO run_events (run_id, trigger_id, use, event, used_at, created_at)
SELECT run_id, trigger_id, use, event, used_at, created_at FROM m19_run_events;
INSERT INTO run_targets (run_id, repository_id, item_kind, item_number)
SELECT run_id, repository_id, item_kind, item_number FROM m19_run_targets;

DROP TABLE m19_runs;
DROP TABLE m19_run_steps;
DROP TABLE m19_run_jobs;
DROP TABLE m19_run_events;
DROP TABLE m19_run_targets;
DROP TABLE m19_jobs;
DROP TABLE m19_job_events;
DROP TABLE m19_job_changes;
