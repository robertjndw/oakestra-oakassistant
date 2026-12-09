-- +goose Up
-- Conventions as in 00001.
-- Owner: jobs.

-- jobs_service_pending: the ended jobs whose Oakestra service still has to
-- be deleted, which the job loop reads every tick next to the live states.
-- Partial, so its size follows that backlog, not the job history.
CREATE INDEX jobs_service_pending ON jobs (service_deleted, service_name)
    WHERE service_name != '' AND service_deleted = 0;

-- +goose Down
DROP INDEX jobs_service_pending;
