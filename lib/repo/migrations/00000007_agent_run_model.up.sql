-- +goose Up

-- The role and model of each agent run (capable-model-tier-discovery), so an
-- inspector run can be checked against the builder run's family on the same
-- ticket.
ALTER TABLE agent_runs ADD COLUMN role TEXT NOT NULL DEFAULT '';
ALTER TABLE agent_runs ADD COLUMN model TEXT NOT NULL DEFAULT '';
ALTER TABLE agent_runs ADD COLUMN model_family TEXT NOT NULL DEFAULT '';


-- +goose Down

ALTER TABLE agent_runs DROP COLUMN IF EXISTS model_family;
ALTER TABLE agent_runs DROP COLUMN IF EXISTS model;
ALTER TABLE agent_runs DROP COLUMN IF EXISTS role;
