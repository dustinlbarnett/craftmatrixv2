-- Backups remember the modpack of their server.

BEGIN;

-- The row of volume_modpacks when the backup was made, or null without a pack.
-- A restore can bring the files to another server, and this has to follow them.
ALTER TABLE backups ADD COLUMN modpack jsonb;

UPDATE backups b SET modpack = to_jsonb(p) - 'volume_id' FROM volume_modpacks p WHERE p.volume_id = b.volume_id;

COMMIT;
