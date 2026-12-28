-- Bedrock players on a proxy, through the plugins Geyser and Floodgate.

BEGIN;

-- The second port of a proxy has one row for TCP and one for UDP. It is on
-- while these rows exist.
ALTER TABLE instance_ports DROP CONSTRAINT instance_ports_purpose_check,
    ADD CONSTRAINT instance_ports_purpose_check CHECK (purpose IN ('game', 'bedrock'));

-- What players type in to reach the host. Geyser passes it on to their game.
ALTER TABLE proxy_configs ADD COLUMN bedrock_address text;

ALTER TABLE volume_plugins DROP CONSTRAINT volume_plugins_source_check,
    ADD CONSTRAINT volume_plugins_source_check CHECK (source IN ('hangar', 'modrinth', 'curseforge', 'manual', 'geysermc'));

ALTER TABLE job_batches DROP CONSTRAINT job_batches_kind_check,
    ADD CONSTRAINT job_batches_kind_check CHECK (kind IN
                    ('group_restart', 'proxy_assignment', 'deploy_with_proxy', 'remove_with_proxy',
                     'group_backup', 'restore_backup', 'change_version', 'replace_world', 'bedrock_players')),
    DROP CONSTRAINT job_batches_rollback_kind_check,
    ADD CONSTRAINT job_batches_rollback_kind_check CHECK (rollback IS NULL OR kind IN ('proxy_assignment', 'change_version', 'bedrock_players')),
    DROP CONSTRAINT job_batches_previous_check,
    ADD CONSTRAINT job_batches_previous_check CHECK (kind NOT IN ('proxy_assignment', 'change_version', 'bedrock_players') OR previous IS NOT NULL);

COMMIT;
