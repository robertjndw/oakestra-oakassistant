-- +goose Up
-- Conventions as in 00001.

-- fix_runs: where the fix_issue feature stands on one issue, one row per
-- repository and issue. A new request on an issue whose run is stopped or
-- done starts over in the same row, keeping plan_revision counting so the
-- dedupe key of an implement job ("implement:<plan_revision>") never
-- repeats.
-- state: 'planning' (a plan job is under way), 'awaiting_approval' (the
-- plan is posted), 'implementing' (approved, the change is being written
-- or published), 'pr_open' (the pull request is open and its feedback is
-- answered), 'handed_over' (open, but the feedback round cap was reached
-- and people take over), 'stopped' (ended without a pull request, or by
-- /oak stop) and 'done' (the pull request was merged or closed).
-- plan: the validated plan block of the plan job's result (JSON), '' when
-- there is none. plan_comment_id is the bot's plan comment on the issue,
-- plan_posted_at when the forge says the current revision was written: a
-- thumbs-up older than that approved an earlier text and does not count.
-- approved_by: the login that approved the plan, '' when nobody had to.
-- base_sha: the default branch head the implement job was pinned to.
-- branch: the branch of this run, set before the first commit so that a
-- publish cut short in between finds its own branch again. commit_sha: the
-- bot's last commit on it.
-- feedback_rounds: feedback jobs that reached publishing. answered: JSON
-- array of the feedback already handled, namespaced by kind ("inline:123",
-- "review:45", "comment:67"). feedback_key: the dedupe key of the last
-- feedback job the watcher asked for, which it never asks for twice.
-- status: the last line of the plan comment as Markdown, '' while the
-- comment ends with its command reminder.
-- publish_job_id: the job whose publish last recorded progress, so its
-- retry does not count a revision or a round twice; job_commit_sha is the
-- commit that job made, '' when it made none.
-- watched_at: when the watcher last looked at the run; it takes the runs
-- it has not seen for longest first.
-- Owner: features/fixissue.
CREATE TABLE fix_runs (
    repository_id   TEXT NOT NULL REFERENCES repositories (id) ON DELETE CASCADE,
    issue           INTEGER NOT NULL,
    state           TEXT NOT NULL,
    plan            TEXT NOT NULL DEFAULT '',
    plan_comment_id INTEGER NOT NULL DEFAULT 0,
    plan_revision   INTEGER NOT NULL DEFAULT 0,
    plan_posted_at  INTEGER NOT NULL DEFAULT 0,
    approved_by     TEXT NOT NULL DEFAULT '',
    base_sha        TEXT NOT NULL DEFAULT '',
    branch          TEXT NOT NULL DEFAULT '',
    commit_sha      TEXT NOT NULL DEFAULT '',
    pr_number       INTEGER NOT NULL DEFAULT 0,
    feedback_rounds INTEGER NOT NULL DEFAULT 0,
    answered        TEXT NOT NULL DEFAULT '[]',
    feedback_key    TEXT NOT NULL DEFAULT '',
    status          TEXT NOT NULL DEFAULT '',
    publish_job_id  TEXT NOT NULL DEFAULT '',
    job_commit_sha  TEXT NOT NULL DEFAULT '',
    watched_at      INTEGER NOT NULL DEFAULT 0,
    created_at      INTEGER NOT NULL,
    updated_at      INTEGER NOT NULL,
    PRIMARY KEY (repository_id, issue)
);

-- The watcher reads the waiting runs of one repository after every poll.
CREATE INDEX fix_runs_waiting ON fix_runs (repository_id, watched_at)
    WHERE state IN ('awaiting_approval', 'pr_open', 'handed_over');
-- A command or feedback on a pull request finds its run by the number.
CREATE INDEX fix_runs_pull ON fix_runs (repository_id, pr_number) WHERE pr_number != 0;

-- +goose Down
DROP INDEX fix_runs_pull;
DROP INDEX fix_runs_waiting;
DROP TABLE fix_runs;
