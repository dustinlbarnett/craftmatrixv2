-- Changing the Minecraft version of a server, after a backup.

BEGIN;

ALTER TABLE job_batches DROP CONSTRAINT job_batches_kind_check,
    ADD CONSTRAINT job_batches_kind_check CHECK (kind IN
                    ('group_restart', 'proxy_assignment', 'deploy_with_proxy', 'remove_with_proxy',
                     'group_backup', 'restore_backup', 'change_version')),
    DROP CONSTRAINT job_batches_check1,                     -- of 0001: only for a proxy_assignment
    ADD CONSTRAINT job_batches_rollback_kind_check CHECK (rollback IS NULL OR kind IN ('proxy_assignment', 'change_version')),
    DROP CONSTRAINT job_batches_check2,
    ADD CONSTRAINT job_batches_previous_check CHECK (kind NOT IN ('proxy_assignment', 'change_version') OR previous IS NOT NULL);

ALTER TABLE backups DROP CONSTRAINT backups_origin_check,
    ADD CONSTRAINT backups_origin_check CHECK (origin IN ('manual', 'scheduled', 'before_restore', 'before_version_change')),
    ADD COLUMN image_reference text;                        -- that it ran on, null for backups from before this column

COMMIT;
