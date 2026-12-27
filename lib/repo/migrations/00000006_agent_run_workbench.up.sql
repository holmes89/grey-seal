-- +goose Up

-- Agent workbench fields on agent runs (design-agent-workbench): the ticket a
-- run works on, where it ran, why it stopped and its handoff.
ALTER TABLE agent_runs ADD COLUMN ticket_uuid TEXT NOT NULL DEFAULT '';
ALTER TABLE agent_runs ADD COLUMN isolation TEXT NOT NULL DEFAULT '';
ALTER TABLE agent_runs ADD COLUMN stop_reason TEXT NOT NULL DEFAULT '';
ALTER TABLE agent_runs ADD COLUMN stop_detail TEXT NOT NULL DEFAULT '';
ALTER TABLE agent_runs ADD COLUMN handoff TEXT NOT NULL DEFAULT '';
ALTER TABLE agent_runs ADD COLUMN handoff_status TEXT NOT NULL DEFAULT '';

CREATE INDEX idx_agent_runs_ticket_uuid ON agent_runs(ticket_uuid);


-- +goose Down

DROP INDEX IF EXISTS idx_agent_runs_ticket_uuid;

ALTER TABLE agent_runs DROP COLUMN IF EXISTS handoff_status;
ALTER TABLE agent_runs DROP COLUMN IF EXISTS handoff;
ALTER TABLE agent_runs DROP COLUMN IF EXISTS stop_detail;
ALTER TABLE agent_runs DROP COLUMN IF EXISTS stop_reason;
ALTER TABLE agent_runs DROP COLUMN IF EXISTS isolation;
ALTER TABLE agent_runs DROP COLUMN IF EXISTS ticket_uuid;
