-- +goose Up
-- Conventions as in 00001.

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
-- webhook URL. Sealed with associated data "integrations.secret:<id>".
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
