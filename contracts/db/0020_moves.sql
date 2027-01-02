-- Moving a server to another host, and copying one.

BEGIN;

-- A backup that only carries the files of such a server. It is not listed, and
-- is deleted as soon as the files have arrived.
ALTER TABLE backups ADD COLUMN transfer boolean NOT NULL DEFAULT false;

-- The instance whose container is still on the host of this volume, although
-- the instance now runs elsewhere. A remove job without an instance removes the
-- container, and only then can the volume be deleted or used again.
ALTER TABLE volumes ADD COLUMN left_by uuid REFERENCES instances (id);

ALTER TABLE jobs DROP CONSTRAINT jobs_check,
    ADD CONSTRAINT jobs_check CHECK (CASE WHEN type = 'remove' THEN num_nonnulls(instance_id, volume_id) > 0
                    ELSE (type IN ('delete_volume', 'upload_backup')) = (instance_id IS NULL) END);

ALTER TABLE job_batches DROP CONSTRAINT job_batches_kind_check,
    ADD CONSTRAINT job_batches_kind_check CHECK (kind IN
                    ('group_restart', 'proxy_assignment', 'deploy_with_proxy', 'remove_with_proxy',
                     'group_backup', 'restore_backup', 'change_version', 'replace_world', 'bedrock_players',
                     'group_start', 'group_stop', 'copy_server', 'move_server')),
    DROP CONSTRAINT job_batches_rollback_kind_check,
    ADD CONSTRAINT job_batches_rollback_kind_check CHECK (rollback IS NULL OR kind IN ('proxy_assignment', 'change_version', 'bedrock_players', 'move_server')),
    DROP CONSTRAINT job_batches_previous_check,
    ADD CONSTRAINT job_batches_previous_check CHECK (kind NOT IN ('proxy_assignment', 'change_version', 'bedrock_players', 'move_server') OR previous IS NOT NULL);

COMMIT;
