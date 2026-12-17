-- +goose Up
-- Conventions as in 00001.

-- workflows: one workflow an admin defined. version is the version that
-- new runs start with; every save writes a new workflow_versions row and
-- moves it. enabled 0 starts no new runs, live runs go on with the
-- version they pinned. A deleted workflow keeps its row (deleted_at set)
-- so its runs stay readable; its name is free again.
-- Owner: engine.
CREATE TABLE workflows (
    id         TEXT PRIMARY KEY,
    name       TEXT NOT NULL,
    enabled    INTEGER NOT NULL DEFAULT 1,
    version    INTEGER NOT NULL,
    deleted_at INTEGER,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
);
CREATE UNIQUE INDEX workflows_name ON workflows (name COLLATE NOCASE) WHERE deleted_at IS NULL;

-- workflow_versions: the definitions of a workflow, never changed once
-- written. definition is the canonical JSON (workflow.Definition.Encode);
-- created_by is the login of the admin who saved it, '' when unknown.
-- Owner: engine.
CREATE TABLE workflow_versions (
    workflow_id TEXT NOT NULL REFERENCES workflows (id) ON DELETE CASCADE,
    version     INTEGER NOT NULL,
    definition  TEXT NOT NULL,
    created_by  TEXT NOT NULL DEFAULT '',
    created_at  INTEGER NOT NULL,
    PRIMARY KEY (workflow_id, version)
);

-- workflow_repositories: the repositories the current version listens to,
-- resolved from its connection:owner/name references when it was saved.
-- assigned is 1 when the version has the issue.assigned_to_assistant
-- trigger, of which only one enabled workflow per repository may have.
-- Owner: engine.
CREATE TABLE workflow_repositories (
    workflow_id   TEXT NOT NULL REFERENCES workflows (id) ON DELETE CASCADE,
    repository_id TEXT NOT NULL REFERENCES repositories (id) ON DELETE CASCADE,
    assigned      INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (workflow_id, repository_id)
);
CREATE INDEX workflow_repositories_repo ON workflow_repositories (repository_id);

-- runs: one run of a workflow version on one issue or pull request.
-- state: 'running', 'waiting' (parked at a wait step), 'done', 'skipped'
-- (the workflow's condition said no), 'failed' or 'cancelled'.
-- dedupe_key: the trigger's once_per scope; unique, so the same trigger
-- never starts two runs. A rerun of a failed run under the same key renames
-- the old run's key (suffix |superseded:<id>) in the transaction that
-- inserts the new one.
-- finally_state: '' while the run is live or when it has nothing to run
-- afterwards, 'pending' while its finally steps run, 'done' after them.
-- cond_state: '' until the workflow's condition held, then 'yes'.
-- decisions: JSON object question -> {yes, probability, reason}; written
-- before the answer is acted on, so a retry never asks again.
-- data: JSON {"item": ..., "event": ...}, the trigger as templates read it.
-- automatic: 1 for runs from public input, which count against the flood
-- caps; author is whose issue, pull request or comment it was.
-- outcome, reason, end_step, end_event: how the run ended (run.outcome,
-- run.reason, run.step and run.event in finally); end_row is the run_steps
-- row that ended it, where a retry resumes. reason and note are sentences
-- for people, never raw errors.
-- next_at: when the tick must look again although nothing woke it (a wait's
-- timeout, a backoff); NULL means at once. watched_at: when the watcher
-- last looked at the run's watched events; it takes the oldest first.
-- problem: a sentence for people while the run cannot advance for a reason
-- that will not pass by itself (revoked credentials, a repository that is
-- gone), '' otherwise; problem_since is when it started, and a run stuck
-- longer than the engine allows fails at its current step.
-- Owner: engine.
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
    ended_at      INTEGER
);
-- The tick reads the runs that need work.
CREATE INDEX runs_work ON runs (next_at) WHERE state IN ('running', 'waiting') OR finally_state = 'pending';
-- Events find the live runs of their item.
CREATE INDEX runs_item ON runs (repository_id, item_kind, item_number) WHERE state IN ('running', 'waiting');
-- The flood caps count a repository's automatic runs.
CREATE INDEX runs_caps ON runs (repository_id, automatic, created_at);
-- Skipped runs are pruned after 30 days.
CREATE INDEX runs_skipped ON runs (ended_at) WHERE state = 'skipped';

-- run_steps: one step of a run, one row per step and loop iteration.
-- path is the step's place in the pinned definition (steps[2].repeat.steps[0],
-- finally[1]); iteration the indexes of the enclosing repeats joined by
-- dots ('' outside any). kind is 'uses', 'wait', 'repeat' or 'end'.
-- state: 'running' (an action that may be repeated, an agent's job, a
-- repeat that is not finished), 'waiting' (an open wait), 'done',
-- 'skipped', 'failed' or 'cancelled' (the run ended under it).
-- outputs: JSON object of the step's outputs (bounded); event: the event a
-- wait took; preview: what an action wrote or would write (NULL for none);
-- inputs: the resolved inputs, for people (bounded); claim: the action's
-- own document, saved before an external write and handed back on the
-- next try; watch: what later waits watch on this step's comment or pull
-- request (steps.Watch).
-- note: a sentence for people about what a step that finished did (steps.Result.Note,
-- "Dry run: no issue type was set."), bounded, cleared when the step is
-- retried; a skip or a failure has its sentence in error instead.
-- attempt counts manual retries (part of the job key), tries the failed
-- tries of the current attempt; next_at is when an action backs off to.
-- job_key is the current attempt's agent job key (see run_jobs), written
-- with the row before the job is queued; job_schema the result schema it
-- was queued with; job_id the job, once known.
-- deadline: a wait's timeout, from when it opened.
-- outcome_*: the outcome check of a step that wrote for real.
-- Owner: engine.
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

-- run_jobs: every agent job key a run handed out, one per step row and
-- attempt, written in the transaction that gives the row the key and so
-- before the job is queued. Cleanup goes by this ledger, not by the step
-- row, whose job_key and job_id a retry replaces: retired is 1 once the key
-- no longer serves its row (the row ended without using the job, the run
-- ended under it, a retry gave the row a new key); the sweep then cancels
-- the job if one exists and is live, found by job_id or by its key, and
-- releases its change set. cancelled is 1 once the job needs no cancelling:
-- the sweep told it, none was queued under the key, or its row used its
-- result; storing a job id found late sets it back to 0. changes: '' none, 'held' (a finished agent's
-- change set waits for the step that consumes it), 'release' (nobody needs
-- it any more) and 'released'.
-- Owner: engine.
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

-- run_events: what a run has taken from outside, so a redelivered event is
-- recognised. trigger_id is forge.Event.TriggerID for forge events, a key
-- of the watcher's own for watched ones, and 'seen:<kind>:<id>' for a
-- feedback item already counted. use: 'start' (it started the run),
-- 'wait', 'cancel', 'early' (a command kept for a wait still to come, in
-- event, taken when used_at is set) or 'seen' (a feedback item).
-- Owner: engine.
CREATE TABLE run_events (
    run_id     TEXT NOT NULL REFERENCES runs (id) ON DELETE CASCADE,
    trigger_id TEXT NOT NULL,
    use        TEXT NOT NULL,
    event      TEXT NOT NULL DEFAULT '{}',
    used_at    INTEGER,
    created_at INTEGER NOT NULL,
    PRIMARY KEY (run_id, trigger_id)
);

-- run_targets: the pull requests a run's steps opened, in whatever
-- repository the step acted on, so events on them (a command, the pull
-- request closing) reach the run although its item is the issue.
-- Owner: engine.
CREATE TABLE run_targets (
    run_id        TEXT NOT NULL REFERENCES runs (id) ON DELETE CASCADE,
    repository_id TEXT NOT NULL,
    item_kind     TEXT NOT NULL,
    item_number   INTEGER NOT NULL,
    PRIMARY KEY (run_id, repository_id, item_kind, item_number)
);
CREATE INDEX run_targets_item ON run_targets (repository_id, item_kind, item_number);

-- +goose Down
DROP INDEX run_targets_item;
DROP TABLE run_targets;
DROP TABLE run_events;
DROP INDEX run_jobs_cleanup;
DROP INDEX run_jobs_job;
DROP INDEX run_jobs_row;
DROP TABLE run_jobs;
DROP INDEX run_steps_previous;
DROP INDEX run_steps_outcome;
DROP INDEX run_steps_job;
DROP TABLE run_steps;
DROP INDEX runs_skipped;
DROP INDEX runs_caps;
DROP INDEX runs_item;
DROP INDEX runs_work;
DROP TABLE runs;
DROP INDEX workflow_repositories_repo;
DROP TABLE workflow_repositories;
DROP TABLE workflow_versions;
DROP INDEX workflows_name;
DROP TABLE workflows;
