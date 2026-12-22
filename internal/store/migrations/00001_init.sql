-- +goose Up
-- Conventions:
--   * Primary keys are TEXT ids from store.NewID ("r_01j..."), except for
--     tables keyed by what they describe (settings, run_jobs, run_events).
--   * Timestamps are INTEGER unix milliseconds (UTC); NULL means "not yet".
--     Use store.Millis and store.FromMillis to convert.
--   * Booleans are INTEGER 0/1 with a NOT NULL DEFAULT.
--   * JSON documents are stored as TEXT and default to '[]' or '{}' so
--     readers never see NULL, except where NULL carries meaning (result).
--   * States are stored as the same string the Go constant and the HTTP API
--     use. There are no CHECK constraints on them: SQLite cannot alter a
--     CHECK without rebuilding the table, so the owner validates.
--   * Columns holding secrets contain store.SecretBox output and '' when
--     unset, sealed with "<table>.<column>:<id>" as associated data. The API
--     never returns them.
--   * New schema changes are new migrations; an applied one is never edited.

-- connections: one forge account the addon acts as. Every platform adapter
-- keeps what an admin enters in config (a JSON object of strings, keyed by
-- the platform's field keys) and what it learns from the platform in
-- driver_state (a JSON object only the adapter reads). The GitHub adapter's
-- config is {"app_id": ...}; its state is {"slug": ..., "installations":
-- {login: id}}, either member left out when unknown.
-- secret: the platform's credential (a GitHub App's PEM key), sealed.
-- handle: the login of an ordinary forge account that stands in for the
-- bot, '' for none. Forges let people request reviews from and mention
-- accounts, not Apps, so a review request or a "@handle" command naming
-- this login reaches the bot. Only the login is stored: the addon never acts
-- as that account and holds no credentials for it.
-- last_verification: the outcome of the last self-check, as JSON
-- {"checks": [...], "at": <unix ms>, "config": "<fingerprint>"}; '' until
-- the first check. The setup checklist shows it instead of checking again on
-- every page load, and config fingerprints what was checked, so a result for
-- settings that have changed since is not shown as current.
-- Owner: forge.
CREATE TABLE connections (
    id                TEXT PRIMARY KEY,
    name              TEXT NOT NULL UNIQUE,
    kind              TEXT NOT NULL,                 -- "github"
    base_url          TEXT NOT NULL,                 -- API base, e.g. https://api.github.com
    config            TEXT NOT NULL DEFAULT '{}',
    driver_state      TEXT NOT NULL DEFAULT '{}',
    secret            TEXT NOT NULL DEFAULT '',      -- sealed
    handle            TEXT NOT NULL DEFAULT '',
    last_verification TEXT NOT NULL DEFAULT '',
    created_at        INTEGER NOT NULL,
    updated_at        INTEGER NOT NULL
);

-- llm_endpoints: OpenAI-compatible endpoints. At most one is the default,
-- used by repositories without their own (see llm_endpoints_one_default).
-- kit_models overrides default_model per runner kit id.
-- last_verification: the last self-check, shaped like connections'.
-- decision_model: the structured decision model this endpoint serves
-- (POST /systemone or /decisions), '' for none. There is one decision model
-- for the whole addon, like there is one default endpoint, so at most one
-- row has it (llm_endpoints_one_decision). An endpoint with a decision model
-- may leave default_model empty: a decisions-only server that is never
-- asked to chat.
-- decision_api: which of the two routes the last decision check found
-- working ('systemone' or 'decisions'), '' until a check found one.
-- decision_verification: the last decision check as JSON, shaped like
-- last_verification with its own fingerprint of address, key and decision
-- model; '' until the first check.
-- Owner: llm.
CREATE TABLE llm_endpoints (
    id                    TEXT PRIMARY KEY,
    name                  TEXT NOT NULL UNIQUE,
    base_url              TEXT NOT NULL,             -- e.g. http://10.0.0.1:8095/v1
    api_key               TEXT NOT NULL DEFAULT '',  -- sealed
    default_model         TEXT NOT NULL,
    kit_models        TEXT NOT NULL DEFAULT '{}', -- JSON object kit -> model
    is_default            INTEGER NOT NULL DEFAULT 0,
    last_verification     TEXT NOT NULL DEFAULT '',
    decision_model        TEXT NOT NULL DEFAULT '',
    decision_api          TEXT NOT NULL DEFAULT '',
    decision_verification TEXT NOT NULL DEFAULT '',
    created_at            INTEGER NOT NULL,
    updated_at            INTEGER NOT NULL
);
CREATE UNIQUE INDEX llm_endpoints_one_default ON llm_endpoints (is_default) WHERE is_default = 1;
CREATE UNIQUE INDEX llm_endpoints_one_decision ON llm_endpoints ((decision_model != ''))
    WHERE decision_model != '';

-- repositories: what the addon maintains. poll_state is the poller's
-- private document (cursors and ETags per stream); a NULL
-- poll_interval_ms means the default_poll_interval setting. last_error is
-- a sentence for people, never a raw error. Empty
-- placement_cluster/placement_node leave job placement to Oakestra;
-- both set pin jobs with a direct constraint.
-- Owner: forge for the row, poller for poll_state/last_polled_at/last_error.
CREATE TABLE repositories (
    id                TEXT PRIMARY KEY,
    connection_id     TEXT NOT NULL REFERENCES connections (id),
    owner             TEXT NOT NULL,
    name              TEXT NOT NULL,
    enabled           INTEGER NOT NULL DEFAULT 1,
    poll_interval_ms  INTEGER,
    poll_state        TEXT NOT NULL DEFAULT '{}',
    last_polled_at    INTEGER,
    last_error        TEXT NOT NULL DEFAULT '',
    llm_endpoint_id   TEXT REFERENCES llm_endpoints (id),   -- NULL means the default endpoint
    model             TEXT NOT NULL DEFAULT '',             -- '' means the endpoint's model
    reproduce         INTEGER NOT NULL DEFAULT 0,
    setup_command     TEXT NOT NULL DEFAULT '',
    test_command      TEXT NOT NULL DEFAULT '',
    agent_notes       TEXT NOT NULL DEFAULT '',
    placement_cluster TEXT NOT NULL DEFAULT '',
    placement_node    TEXT NOT NULL DEFAULT '',
    created_at        INTEGER NOT NULL,
    updated_at        INTEGER NOT NULL,
    UNIQUE (connection_id, owner, name)
);

-- settings: small runtime configuration that survives restarts. Keys are
-- listed in internal/store/settings.go; values are JSON.
-- Owner: store (generic get/put helpers).
CREATE TABLE settings (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
);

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
-- resolved from the connection:owner/name references of its repository
-- triggers when it was saved. triggers is a JSON list of the indexes of the
-- repository triggers naming the repository, in the current version's
-- triggers. assigned is 1 when one of those triggers listens to
-- issue.assigned_to_assistant, which only one enabled workflow per
-- repository may do.
-- Owner: engine.
CREATE TABLE workflow_repositories (
    workflow_id   TEXT NOT NULL REFERENCES workflows (id) ON DELETE CASCADE,
    repository_id TEXT NOT NULL REFERENCES repositories (id) ON DELETE CASCADE,
    assigned      INTEGER NOT NULL DEFAULT 0,
    triggers      TEXT NOT NULL,
    PRIMARY KEY (workflow_id, repository_id)
);
CREATE INDEX workflow_repositories_repo ON workflow_repositories (repository_id);

-- workflow_triggers: what a workflow's triggers without an item keep
-- outside the definition, one row per trigger of the current version,
-- matched by trigger_key on every save, so a webhook's address and secret
-- survive edits. trigger_key is the trigger's id, or its event and place
-- (schedule.due#1) for a trigger without one.
-- id: the trigger's public id, random, the {id} of a webhook's address;
-- it says nothing about the workflow.
-- secret: a webhook's shared secret, sealed; '' until an admin sets one, and
-- a webhook without a secret accepts nothing.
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

-- runs: one run of a workflow version, on one issue or pull request, or
-- without an item (repository_id NULL, item_kind '', item_number 0) for a
-- workflow whose triggers have none (a webhook, a schedule, a manual form).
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
    ended_at      INTEGER
);
-- The tick reads the runs that need work.
CREATE INDEX runs_work ON runs (next_at) WHERE state IN ('running', 'waiting') OR finally_state = 'pending';
-- Events find the live runs of their item.
CREATE INDEX runs_item ON runs (repository_id, item_kind, item_number) WHERE state IN ('running', 'waiting');
-- The flood caps count a repository's automatic runs.
CREATE INDEX runs_caps ON runs (repository_id, automatic, created_at);
-- The flood cap of runs without a repository counts them per workflow.
CREATE INDEX runs_workflow_caps ON runs (workflow_id, automatic, state) WHERE repository_id IS NULL;
-- Skipped runs are pruned after 30 days.
CREATE INDEX runs_skipped ON runs (ended_at) WHERE state = 'skipped';

-- run_steps: one step of a run, one row per step and loop iteration.
-- path is the step's place in the pinned definition (steps[2].repeat.steps[0],
-- finally[1]); iteration the indexes of the enclosing repeats joined by
-- dots ('' outside any). kind is 'uses', 'wait', 'repeat', 'end', 'branch'
-- or 'parallel'; a branch's outcome is the arm it took.
-- state: 'running' (an action that may be repeated, an agent's job, a
-- repeat that is not finished), 'waiting' (an open wait), 'done',
-- 'skipped', 'failed' or 'cancelled' (the run ended under it).
-- outputs: JSON object of the step's outputs (bounded); event: the event a
-- wait took; preview: what an action wrote or would write (NULL for none);
-- inputs: the resolved inputs, for people (bounded); claim: the action's
-- own document, saved before an external write and handed back on the
-- next try; watch: what later waits watch on this step's comment or pull
-- request (steps.Watch).
-- note: a sentence for people about what a step that finished did
-- (steps.Result.Note), bounded, cleared when the step is retried; a skip or
-- a failure has its sentence in error instead.
-- attempt counts manual retries (part of the job key), tries the failed
-- tries of the current attempt; next_at is when an action backs off to.
-- job_key is the current attempt's agent job key (see run_jobs), written
-- with the row before the job is queued; job_schema the result schema it
-- was queued with; job_id the job, once known.
-- deadline: a wait's timeout, from when it opened.
-- outcome_*: the outcome check of a step that wrote for real.
-- Owner: engine.
CREATE TABLE run_steps (
    id             TEXT PRIMARY KEY,
    run_id         TEXT NOT NULL REFERENCES runs (id) ON DELETE CASCADE,
    path           TEXT NOT NULL,
    iteration      TEXT NOT NULL DEFAULT '',
    step_id        TEXT NOT NULL DEFAULT '',
    kind           TEXT NOT NULL,
    uses           TEXT NOT NULL DEFAULT '',
    state          TEXT NOT NULL,
    outcome        TEXT NOT NULL DEFAULT '',
    outputs        TEXT NOT NULL DEFAULT '{}',
    event          TEXT NOT NULL DEFAULT '{}',
    preview        TEXT,
    inputs         TEXT NOT NULL DEFAULT '{}',
    claim          TEXT NOT NULL DEFAULT '',
    watch          TEXT NOT NULL DEFAULT '{}',
    error          TEXT NOT NULL DEFAULT '',
    note           TEXT NOT NULL DEFAULT '',
    attempt        INTEGER NOT NULL DEFAULT 1,
    tries          INTEGER NOT NULL DEFAULT 0,
    next_at        INTEGER,
    job_key        TEXT NOT NULL DEFAULT '',
    job_schema     TEXT NOT NULL DEFAULT '',
    job_id         TEXT NOT NULL DEFAULT '',
    deadline       INTEGER,
    outcome_due_at INTEGER,
    outcome_check  TEXT NOT NULL DEFAULT '',
    outcome_tries  INTEGER NOT NULL DEFAULT 0,
    started_at     INTEGER NOT NULL,
    finished_at    INTEGER,
    updated_at     INTEGER NOT NULL,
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
-- result; storing a job id found late sets it back to 0. changes: '' none,
-- 'held' (a finished agent's change set waits for the step that consumes
-- it), 'release' (nobody needs it any more) and 'released'.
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

-- jobs: one agent job, executed as one Oakestra one_shot service per
-- attempt. dedupe_key is the owner's idempotency key; UNIQUE makes queuing
-- the same key twice a conflict, so the same trigger never yields two jobs.
-- repository_id: NULL for a job of a run without an item whose agent checks
-- nothing out. Deleting a repository deletes its job history; its owner
-- must cancel running jobs first.
-- kit: the runner kit the job runs; phase the kind of job
-- within it (fix: 'plan', 'implement', 'feedback'), '' for kits with
-- one kind. owner: the part of the server that queued the job and decides
-- what it is for (jobs.Owner, registered under this name).
-- number, head_sha, subject_*: the item and commit the job is about, what
-- the UI lists (subject_kind is 'pull', 'issue' or '' for none), copied
-- from the trigger so the list needs no forge call.
-- state: queued, launching, running, done, failed, cancelled.
-- service_name: the deterministic Oakestra name, written before the
-- service is created so a crashed server adopts instead of duplicating;
-- service_id is '' until the service exists in Oakestra; service_deleted is
-- 1 once it is gone (the orphan scan treats every name of a row with 0 as
-- owned). deployed_at: the instance was requested; a server that adopts a
-- service after a crash deploys only when this is NULL and the service has
-- no instance.
-- token_hash: the sha256 of the token the job API accepts now (the start
-- token, then the session token); bootstrap_hash the spent start token's,
-- kept only to recognise its second use, which stops the job. Tokens
-- themselves are never stored.
-- dry_run: the job belongs to a dry run. author: who triggered it, when
-- known.
-- llm_endpoint_id/model: resolved when the job launches; the LLM proxy
-- resolves the key again per request so a rotated key takes effect.
-- decision_model and decision_endpoint_id: the decision model a job was
-- given at launch and the endpoint serving it, '' when the job had none;
-- kept so the proxy forces the model the launch decided on.
-- limits: the limits a job was launched with, as JSON {"max_steps",
-- "token_ceiling", "request_ceiling", "context_tokens",
-- "max_completion_tokens"}; '' until the first launch. An automatic retry
-- keeps them, so a settings change never moves the limits under a job.
-- next_attempt_at: a queued job (retry backoff) is not launched before it.
-- outcome: the runner's stop reason ("finished", "max_steps", ...);
-- error_kind its classification of an incomplete run (auth, quota,
-- transient, ...), which decides whether the attempt is retried.
-- transcript: JSON summary of the agent run (no message bodies).
-- checkout_repository_id: the repository whose read-only clone token the
-- runner was given, written when it fetches its spec and before any change
-- set can be uploaded; a step that commits a change set goes by this column,
-- never by what the runner or a workflow input says. '' until then.
-- Owner: jobs.
CREATE TABLE jobs (
    id                     TEXT PRIMARY KEY,
    repository_id          TEXT REFERENCES repositories (id) ON DELETE CASCADE,
    owner                  TEXT NOT NULL,
    kit                    TEXT NOT NULL,
    phase                  TEXT NOT NULL DEFAULT '',
    dedupe_key             TEXT NOT NULL UNIQUE,
    number                 INTEGER NOT NULL DEFAULT 0,
    head_sha               TEXT NOT NULL DEFAULT '',
    subject_kind           TEXT NOT NULL DEFAULT '',
    subject_title          TEXT NOT NULL DEFAULT '',
    subject_url            TEXT NOT NULL DEFAULT '',
    event                  TEXT NOT NULL DEFAULT '{}',
    state                  TEXT NOT NULL,
    attempt                INTEGER NOT NULL DEFAULT 0,
    dry_run                INTEGER NOT NULL DEFAULT 0,
    author                 TEXT NOT NULL DEFAULT '',
    service_name           TEXT NOT NULL DEFAULT '',
    service_id             TEXT NOT NULL DEFAULT '',
    service_deleted        INTEGER NOT NULL DEFAULT 0,
    deployed_at            INTEGER,
    token_hash             TEXT NOT NULL DEFAULT '',
    bootstrap_hash         TEXT NOT NULL DEFAULT '',
    llm_endpoint_id        TEXT NOT NULL DEFAULT '',
    model                  TEXT NOT NULL DEFAULT '',
    decision_model         TEXT NOT NULL DEFAULT '',
    decision_endpoint_id   TEXT NOT NULL DEFAULT '',
    limits                 TEXT NOT NULL DEFAULT '',
    next_attempt_at        INTEGER,
    outcome                TEXT NOT NULL DEFAULT '',
    error_kind             TEXT NOT NULL DEFAULT '',
    result                 TEXT,                     -- JSON, NULL until the runner posted one
    transcript             TEXT,
    error                  TEXT NOT NULL DEFAULT '',
    llm_requests           INTEGER NOT NULL DEFAULT 0,
    llm_prompt_tokens      INTEGER NOT NULL DEFAULT 0,
    llm_completion_tokens  INTEGER NOT NULL DEFAULT 0,
    checkout_repository_id TEXT NOT NULL DEFAULT '',
    state_since            INTEGER NOT NULL,
    created_at             INTEGER NOT NULL,
    started_at             INTEGER,
    finished_at            INTEGER,
    updated_at             INTEGER NOT NULL
);
CREATE INDEX jobs_state ON jobs (state);
CREATE INDEX jobs_repository ON jobs (repository_id, created_at);
-- The ended jobs whose Oakestra service still has to be deleted, which the
-- job loop reads every tick next to the live states. Partial, so its size
-- follows that backlog, not the job history.
CREATE INDEX jobs_service_pending ON jobs (service_deleted, service_name)
    WHERE service_name != '' AND service_deleted = 0;

-- job_events: progress lines a runner posted, for the UI. Capped per job
-- by the job API.
-- Owner: jobs.
CREATE TABLE job_events (
    job_id  TEXT NOT NULL REFERENCES jobs (id) ON DELETE CASCADE,
    seq     INTEGER NOT NULL,
    at      INTEGER NOT NULL,
    message TEXT NOT NULL,
    PRIMARY KEY (job_id, seq)
);

-- job_changes: the files an editing job's runner uploaded for its current
-- attempt (jobapi.ChangeSet), one row per job, replaced by a later upload
-- of the same attempt. base_sha is the commit the runner checked out;
-- files is the JSON array of jobapi.FileChange (contents base64, as on the
-- wire); bytes is the size of that JSON, for the UI and for bounds checks
-- without reading it. The row is deleted when the job launches another
-- attempt and when it reaches a terminal state, unless its owner keeps
-- change sets (jobs.ChangeKeeper) and has not released it yet.
-- Owner: jobs.
CREATE TABLE job_changes (
    job_id     TEXT PRIMARY KEY REFERENCES jobs (id) ON DELETE CASCADE,
    base_sha   TEXT NOT NULL DEFAULT '',
    files      TEXT NOT NULL DEFAULT '[]',
    bytes      INTEGER NOT NULL DEFAULT 0,
    created_at INTEGER NOT NULL
);

-- integrations: outside services a workflow's steps send to (an HTTP API or
-- a chat service's incoming webhook). Workflows name an integration, never
-- an address or a credential, so a template can neither move a request to
-- another host nor read a secret.
-- name: unique without regard to ASCII case (the pattern allows nothing
-- else), so "Team-Chat" and "team-chat" cannot name two integrations.
-- kind: http, slack, mattermost or discord.
-- base_url: for http the scheme, host, port and base path every request
-- stays beneath. For the chat kinds the webhook URL is itself the
-- credential, so it lives sealed in secret and base_url keeps only its
-- scheme and host, for display.
-- auth: none, bearer, basic or header (http only; the chat kinds use none).
-- username (basic) and header_name (header) are the parts that are not
-- secret; secret is the token, password or header value, or a chat kind's
-- webhook URL.
-- allow_private_network: lets requests reach loopback and private
-- addresses; link-local and cloud metadata addresses stay refused.
-- Owner: integrations.
CREATE TABLE integrations (
    id                    TEXT PRIMARY KEY,
    name                  TEXT NOT NULL COLLATE NOCASE UNIQUE,
    kind                  TEXT NOT NULL CHECK (kind IN ('http', 'slack', 'mattermost', 'discord')),
    base_url              TEXT NOT NULL,
    auth                  TEXT NOT NULL DEFAULT 'none' CHECK (auth IN ('none', 'bearer', 'basic', 'header')),
    username              TEXT NOT NULL DEFAULT '',
    header_name           TEXT NOT NULL DEFAULT '',
    secret                TEXT NOT NULL DEFAULT '',          -- sealed
    allow_private_network INTEGER NOT NULL DEFAULT 0,
    created_at            INTEGER NOT NULL,
    updated_at            INTEGER NOT NULL
);

-- +goose Down
DROP TABLE integrations;
DROP TABLE job_changes;
DROP TABLE job_events;
DROP TABLE jobs;
DROP TABLE run_targets;
DROP TABLE run_events;
DROP TABLE run_jobs;
DROP TABLE run_steps;
DROP TABLE runs;
DROP TABLE workflow_triggers;
DROP TABLE workflow_repositories;
DROP TABLE workflow_versions;
DROP TABLE workflows;
DROP TABLE settings;
DROP TABLE repositories;
DROP TABLE llm_endpoints;
DROP TABLE connections;
