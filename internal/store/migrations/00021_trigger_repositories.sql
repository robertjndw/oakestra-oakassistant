-- +goose Up
-- Conventions as in 00001.
--
-- A workflow listens through repository triggers, each naming its own
-- repositories, so a repository says which of them listen there: triggers is
-- a JSON list of the indexes of those repository triggers in the current
-- version's triggers. Rows written before were for definitions whose one
-- repository trigger is the lift of the older form, always at index 0. assigned
-- stays per repository: 1 when one of those triggers listens to
-- issue.assigned_to_assistant.
-- Owner: engine.
ALTER TABLE workflow_repositories ADD COLUMN triggers TEXT NOT NULL DEFAULT '[0]';

-- +goose Down
ALTER TABLE workflow_repositories DROP COLUMN triggers;
