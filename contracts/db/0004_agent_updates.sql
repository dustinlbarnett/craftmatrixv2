-- Updates of the agents from the console.

BEGIN;

ALTER TABLE hosts
    ADD COLUMN agent_arch   text CHECK (agent_arch IN ('amd64', 'arm64')),  -- null if the console cannot update this agent
    ADD COLUMN agent_update jsonb;                          -- one that runs or failed: id, state, version, message, started_at, sent_at

COMMIT;
