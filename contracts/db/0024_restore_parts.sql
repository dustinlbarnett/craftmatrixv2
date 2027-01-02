-- Bringing back only some files of a backup, or those of one player.

BEGIN;

ALTER TABLE jobs DROP CONSTRAINT jobs_type_check,
    ADD CONSTRAINT jobs_type_check CHECK (type IN
                    ('deploy', 'import', 'start', 'stop', 'restart', 'kill', 'remove',
                     'configure_instance', 'configure_proxy', 'sync_plugins', 'manage_players', 'delete_volume',
                     'backup', 'restore_backup', 'restore_files', 'upload_backup', 'replace_world'));

-- What the agent says is in the backup, as compressed JSON. It is stored when
-- somebody looks, and before only a storage has the backup. Null is not known.
ALTER TABLE backups ADD COLUMN contents bytea;

COMMIT;
