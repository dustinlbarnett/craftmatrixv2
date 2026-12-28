-- Hosts behind a firewall, which the control plane cannot connect to. They
-- connect to the control plane's own WireGuard port instead.

BEGIN;

ALTER TABLE hosts
    ADD COLUMN behind_firewall boolean NOT NULL DEFAULT false,
    ADD COLUMN passive_peers   boolean NOT NULL DEFAULT false,  -- the agent accepts hosts without an endpoint in its list
    ADD CHECK (NOT behind_firewall OR (network_mode = 'wireguard' AND wireguard_endpoint IS NULL));

ALTER TABLE wireguard_settings
    ADD COLUMN panel_endpoint text;                         -- where those hosts connect to. Null for the console's own name

COMMIT;
