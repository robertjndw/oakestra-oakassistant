-- +goose Up
-- Conventions:
--   * Primary keys are TEXT ids from store.NewID ("r_01j..."), except for
--     tables keyed by what they describe (repo_features, settings).
--   * Timestamps are INTEGER unix milliseconds (UTC); NULL means "not yet".
--     Use store.Millis and store.FromMillis to convert.
--   * Booleans are INTEGER 0/1 with a NOT NULL DEFAULT.
--   * JSON documents are stored as TEXT and default to '[]' or '{}' so
--     readers never see NULL, except where NULL carries meaning (result).
--   * States and modes are stored as the same string the Go constant and the
--     HTTP API use. There are no CHECK constraints on them: SQLite cannot
--     alter a CHECK without rebuilding the table, so the owner validates.
--   * Columns holding secrets contain store.SecretBox output and '' when
--     unset. The API never returns them.

-- connections: one forge account the addon acts as, e.g. a GitHub App.
-- app_id is TEXT so forges with non-numeric ids fit. installation_ids maps
-- an account (org or user login) to its installation id.
-- Owner: forge.
CREATE TABLE connections (
    id               TEXT PRIMARY KEY,
    name             TEXT NOT NULL UNIQUE,
    kind             TEXT NOT NULL,                  -- "github"
    base_url         TEXT NOT NULL,                  -- API base, e.g. https://api.github.com
    app_id           TEXT NOT NULL DEFAULT '',
    private_key      TEXT NOT NULL DEFAULT '',       -- sealed PEM
    installation_ids TEXT NOT NULL DEFAULT '{}',     -- JSON object login -> installation id
    created_at       INTEGER NOT NULL,
    updated_at       INTEGER NOT NULL
);

-- llm_endpoints: OpenAI-compatible endpoints. At most one is the default,
-- used by repositories without their own (see llm_endpoints_one_default).
-- feature_models overrides default_model per feature id.
-- Owner: llm.
CREATE TABLE llm_endpoints (
    id             TEXT PRIMARY KEY,
    name           TEXT NOT NULL UNIQUE,
    base_url       TEXT NOT NULL,                    -- e.g. http://10.0.0.1:8095/v1
    api_key        TEXT NOT NULL DEFAULT '',         -- sealed
    default_model  TEXT NOT NULL,
    feature_models TEXT NOT NULL DEFAULT '{}',       -- JSON object feature -> model
    is_default     INTEGER NOT NULL DEFAULT 0,
    created_at     INTEGER NOT NULL,
    updated_at     INTEGER NOT NULL
);
CREATE UNIQUE INDEX llm_endpoints_one_default ON llm_endpoints (is_default) WHERE is_default = 1;

-- repositories: what the addon maintains. poll_state is the poller's
-- private document (cursors and ETags per stream); a NULL
-- poll_interval_ms means the default_poll_interval setting. Empty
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

-- repo_features: per repository and feature the mode (off, suggest,
-- apply) and feature options. A missing row means the feature's default
-- mode (suggest).
-- Owner: features.
CREATE TABLE repo_features (
    repository_id TEXT NOT NULL REFERENCES repositories (id) ON DELETE CASCADE,
    feature       TEXT NOT NULL,                     -- feature id, e.g. "pr_review"
    mode          TEXT NOT NULL DEFAULT 'suggest',
    options       TEXT NOT NULL DEFAULT '{}',        -- JSON object
    updated_at    INTEGER NOT NULL,
    PRIMARY KEY (repository_id, feature)
);

-- jobs: one feature run for one trigger, executed as one Oakestra one_shot
-- service. dedupe_key is (forge, repo, feature, number, head SHA or trigger
-- id) rendered as a string; UNIQUE makes enqueueing the same trigger twice a
-- conflict, so a retry reuses its row instead of inserting another.
-- service_name is the deterministic Oakestra name, written before the
-- service is created so a crashed server adopts instead of duplicating.
-- token_hash is the sha256 of the per-job runner token; the token itself is
-- never stored. Deleting a repository deletes its job history; its owner
-- must cancel running jobs first.
-- Owner: jobs.
CREATE TABLE jobs (
    id            TEXT PRIMARY KEY,
    repository_id TEXT NOT NULL REFERENCES repositories (id) ON DELETE CASCADE,
    feature       TEXT NOT NULL,
    dedupe_key    TEXT NOT NULL UNIQUE,
    number        INTEGER NOT NULL DEFAULT 0,        -- issue or pull request number
    head_sha      TEXT NOT NULL DEFAULT '',
    event         TEXT NOT NULL DEFAULT '{}',        -- JSON of the triggering event
    state         TEXT NOT NULL,                     -- queued, launching, running, publishing, done, failed, cancelled
    attempt       INTEGER NOT NULL DEFAULT 0,
    service_name  TEXT NOT NULL DEFAULT '',
    service_id    TEXT NOT NULL DEFAULT '',          -- '' until the service exists in Oakestra
    token_hash    TEXT NOT NULL DEFAULT '',
    result        TEXT,                              -- JSON, NULL until the runner posted one
    error         TEXT NOT NULL DEFAULT '',
    state_since   INTEGER NOT NULL,
    created_at    INTEGER NOT NULL,
    started_at    INTEGER,
    finished_at   INTEGER,
    updated_at    INTEGER NOT NULL
);
CREATE INDEX jobs_state ON jobs (state);
CREATE INDEX jobs_repository ON jobs (repository_id, created_at);

-- settings: small runtime configuration that survives restarts. Keys are
-- listed in internal/store/settings.go; values are JSON.
-- Owner: store (generic get/put helpers).
CREATE TABLE settings (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
);

-- +goose Down
DROP TABLE settings;
DROP TABLE jobs;
DROP TABLE repo_features;
DROP TABLE repositories;
DROP TABLE llm_endpoints;
DROP TABLE connections;
