-- Copies of backups in cloud storage that speaks the S3 protocol.

BEGIN;

CREATE TABLE backup_storage (                               -- Owner: M3
    id                  uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    name                text NOT NULL UNIQUE,
    provider            text NOT NULL CHECK (provider IN ('aws', 'backblaze', 'cloudflare', 'wasabi', 'digitalocean', 'other')),
    endpoint            text NOT NULL,                      -- address without a path
    region              text NOT NULL,
    bucket              text NOT NULL,
    prefix              text NOT NULL DEFAULT '',
    access_key_id       text NOT NULL,
    secret_key_enc      bytea NOT NULL,
    upload_limit_mbit   integer CHECK (upload_limit_mbit > 0),
    created_at          timestamptz NOT NULL DEFAULT now()
);

ALTER TABLE schedules
    ADD COLUMN storage_id   uuid REFERENCES backup_storage (id),
    ADD COLUMN keep_on_host boolean NOT NULL DEFAULT true,
    ADD CONSTRAINT schedules_storage_only_for_backups CHECK (action = 'backup' OR storage_id IS NULL);

ALTER TABLE backups
    ADD COLUMN on_host        boolean NOT NULL DEFAULT true,    -- the host has the file, or may have it
    ADD COLUMN keep_on_host   boolean NOT NULL DEFAULT true,    -- false deletes it there once the copy is ready
    ADD COLUMN storage_id     uuid REFERENCES backup_storage (id),
    ADD COLUMN copy_state     text CHECK (copy_state IN ('waiting', 'uploading', 'finishing', 'ready', 'failed')),
    ADD COLUMN copy_tries     integer NOT NULL DEFAULT 0,
    ADD COLUMN copy_retry_at  timestamptz,
    ADD COLUMN copy_error     text,
    ADD COLUMN copy_parts     text[],                       -- ETags, while finishing
    ADD COLUMN upload_id      text,                         -- of an upload that is neither finished nor dropped
    ADD COLUMN object_key     text,
    ADD COLUMN object_version text,                         -- in a bucket that keeps old versions
    ADD COLUMN sha256         text,
    ADD COLUMN agent_info     jsonb,                        -- goes to the host that restores the copy
    ADD CONSTRAINT backups_copy_has_storage CHECK ((storage_id IS NULL) = (copy_state IS NULL)),
    ADD CONSTRAINT backups_copy_is_complete CHECK (copy_state <> 'ready' OR (object_key IS NOT NULL AND sha256 IS NOT NULL AND agent_info IS NOT NULL));
CREATE INDEX backups_storage_idx ON backups (storage_id) WHERE storage_id IS NOT NULL;

-- An upload is not about an instance, so that the server can be used meanwhile.
ALTER TABLE jobs DROP CONSTRAINT jobs_type_check,
    ADD CONSTRAINT jobs_type_check CHECK (type IN
                    ('deploy', 'import', 'start', 'stop', 'restart', 'kill', 'remove',
                     'configure_instance', 'configure_proxy', 'sync_plugins', 'manage_players', 'delete_volume',
                     'backup', 'restore_backup', 'upload_backup')),
    DROP CONSTRAINT jobs_check,
    ADD CONSTRAINT jobs_check CHECK ((type IN ('delete_volume', 'upload_backup')) = (instance_id IS NULL));

COMMIT;
