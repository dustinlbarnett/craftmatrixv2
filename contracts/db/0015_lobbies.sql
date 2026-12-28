-- Portals in a lobby to the other servers behind its proxy.

BEGIN;

-- What an Admin has set for a lobby. Whether a server is one follows from its
-- plugins, so a row can also be left from before.
CREATE TABLE lobbies (                                      -- Owner: M3
    server_id           uuid PRIMARY KEY REFERENCES instances ON DELETE CASCADE,
    -- Entries of proxy_backends without a portal. That table is written anew
    -- with each change of a proxy, so there is no reference. Unknown ids do no harm.
    hidden              uuid[] NOT NULL DEFAULT '{}',
    updated_at          timestamptz NOT NULL DEFAULT now()
);

ALTER TABLE volume_plugins DROP CONSTRAINT volume_plugins_source_check,
    ADD CONSTRAINT volume_plugins_source_check CHECK (source IN ('hangar', 'modrinth', 'curseforge', 'manual', 'geysermc', 'craftmatrix'));

COMMIT;
