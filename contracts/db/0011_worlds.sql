-- A new world for an existing server, and worlds from CurseForge.

BEGIN;

ALTER TABLE jobs DROP CONSTRAINT jobs_type_check,
    ADD CONSTRAINT jobs_type_check CHECK (type IN
                    ('deploy', 'import', 'start', 'stop', 'restart', 'kill', 'remove',
                     'configure_instance', 'configure_proxy', 'sync_plugins', 'manage_players', 'delete_volume',
                     'backup', 'restore_backup', 'upload_backup', 'replace_world'));

ALTER TABLE job_batches DROP CONSTRAINT job_batches_kind_check,
    ADD CONSTRAINT job_batches_kind_check CHECK (kind IN
                    ('group_restart', 'proxy_assignment', 'deploy_with_proxy', 'remove_with_proxy',
                     'group_backup', 'restore_backup', 'change_version', 'replace_world'));

ALTER TABLE backups DROP CONSTRAINT backups_origin_check,
    ADD CONSTRAINT backups_origin_check CHECK (origin IN ('manual', 'scheduled', 'before_restore', 'before_version_change', 'before_world_change'));

-- The control plane downloads such a world and sends it to the host like an
-- upload. The ids are enough to start over after a restart.
ALTER TABLE imports DROP CONSTRAINT imports_source_check,
    ADD CONSTRAINT imports_source_check CHECK (source IN ('upload', 'folder', 'curseforge')),
    ADD COLUMN project_id text,                             -- CurseForge's own ids
    ADD COLUMN version_id text,
    ADD CONSTRAINT imports_curseforge_check CHECK (num_nonnulls(project_id, version_id) = CASE WHEN source = 'curseforge' THEN 2 ELSE 0 END);

COMMIT;
