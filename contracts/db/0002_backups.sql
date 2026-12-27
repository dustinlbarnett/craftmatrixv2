-- Backups of servers and proxies: on demand, on a schedule, and before a
-- restore. The archives are files on the host. Only the list is here.

BEGIN;

ALTER TABLE jobs DROP CONSTRAINT jobs_type_check,
    ADD CONSTRAINT jobs_type_check CHECK (type IN
                    ('deploy', 'import', 'start', 'stop', 'restart', 'kill', 'remove',
                     'configure_instance', 'configure_proxy', 'sync_plugins', 'manage_players', 'delete_volume',
                     'backup', 'restore_backup'));

ALTER TABLE job_batches DROP CONSTRAINT job_batches_kind_check,
    ADD CONSTRAINT job_batches_kind_check CHECK (kind IN
                    ('group_restart', 'proxy_assignment', 'deploy_with_proxy', 'remove_with_proxy',
                     'group_backup', 'restore_backup'));

ALTER TABLE schedules DROP CONSTRAINT schedules_action_check,
    ADD CONSTRAINT schedules_action_check CHECK (action IN ('restart', 'backup')),
    ADD COLUMN keep integer CHECK (keep BETWEEN 1 AND 100),  -- newest backups kept of each instance
    ADD CONSTRAINT schedules_keep_only_for_backups CHECK ((action = 'backup') = (keep IS NOT NULL));

CREATE TABLE backups (                                      -- Owner: M3
    id                uuid PRIMARY KEY DEFAULT gen_random_uuid(),   -- also the name of the file on the host
    host_id           uuid NOT NULL REFERENCES hosts (id),
    instance_id       uuid NOT NULL REFERENCES instances (id),
    volume_id         uuid NOT NULL REFERENCES volumes (id),
    -- As they were when the backup was made. The instance can be gone since.
    name              text NOT NULL,
    kind              text NOT NULL CHECK (kind IN ('server', 'proxy')),
    software          text NOT NULL,
    minecraft_version text,
    origin            text NOT NULL CHECK (origin IN ('manual', 'scheduled', 'before_restore')),
    schedule_id       uuid REFERENCES schedules (id) ON DELETE SET NULL,
    requester_name    text NOT NULL,                        -- user or schedule name
    note              text,
    state             text NOT NULL DEFAULT 'creating' CHECK (state IN ('creating', 'ready', 'deleting')),
    size_bytes        bigint,                               -- of the compressed file
    plugins           jsonb,                                -- M9's list of installed plugins at that time
    delete_after      timestamptz,                          -- null keeps it until something deletes it
    created_at        timestamptz NOT NULL DEFAULT now(),
    CHECK (state <> 'ready' OR size_bytes IS NOT NULL)
);
CREATE INDEX backups_volume_idx ON backups (volume_id, created_at DESC);
CREATE INDEX backups_instance_idx ON backups (instance_id, created_at DESC);
CREATE INDEX backups_schedule_idx ON backups (schedule_id, volume_id, created_at DESC) WHERE schedule_id IS NOT NULL;
CREATE INDEX backups_unfinished_idx ON backups (host_id) WHERE state <> 'ready' OR delete_after IS NOT NULL;

COMMIT;
