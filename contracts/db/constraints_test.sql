-- Checks the rules the schema enforces. Run on an empty database after
-- all migrations, with psql -v ON_ERROR_STOP=1. Leaves nothing behind.
BEGIN;
CREATE FUNCTION pg_temp.must_fail(what text, stmt text) RETURNS void LANGUAGE plpgsql AS $$
BEGIN
    BEGIN
        EXECUTE stmt;
        SET CONSTRAINTS ALL IMMEDIATE;
    EXCEPTION WHEN integrity_constraint_violation OR raise_exception THEN
        RETURN;
    END;
    RAISE EXCEPTION USING MESSAGE = 'allowed but must fail: ' || what, ERRCODE = 'assert_failure';
END $$;

INSERT INTO hosts (id, name, agent_address) VALUES
    ('00000000-0000-4000-8000-00000000000a', 'a', 'a'), ('00000000-0000-4000-8000-00000000000b', 'b', 'b');
INSERT INTO approved_images (id, reference, kind) VALUES
    ('00000000-0000-4000-8000-000000000011', 'server', 'server'), ('00000000-0000-4000-8000-000000000012', 'proxy', 'proxy');
INSERT INTO templates (id, name, kind, software, minecraft_version, image_id, memory_mb) VALUES
    ('00000000-0000-4000-8000-000000000021', 'fabric', 'server', 'fabric', '1.21.4', '00000000-0000-4000-8000-000000000011', 2048),
    ('00000000-0000-4000-8000-000000000022', 'velocity', 'proxy', 'velocity', NULL, '00000000-0000-4000-8000-000000000012', 512);
INSERT INTO volumes (id, host_id, engine_name, label)
    SELECT ('00000000-0000-4000-8000-00000000003' || n)::uuid, '00000000-0000-4000-8000-00000000000a', 'v' || n, 'v' || n FROM generate_series(1, 5) n;
INSERT INTO instances (id, host_id, template_id, volume_id, name, kind, software, image_reference, source, exposure, eula_accepted_at) VALUES
    ('00000000-0000-4000-8000-000000000041', '00000000-0000-4000-8000-00000000000a', '00000000-0000-4000-8000-000000000021', '00000000-0000-4000-8000-000000000031', 's1', 'server', 'fabric', 'x', 'new', 'proxy_only', now()),
    ('00000000-0000-4000-8000-000000000042', '00000000-0000-4000-8000-00000000000a', '00000000-0000-4000-8000-000000000022', '00000000-0000-4000-8000-000000000032', 'p1', 'proxy', 'velocity', 'x', 'new', 'direct', NULL),
    ('00000000-0000-4000-8000-000000000043', '00000000-0000-4000-8000-00000000000a', '00000000-0000-4000-8000-000000000022', '00000000-0000-4000-8000-000000000033', 'p2', 'proxy', 'velocity', 'x', 'new', 'direct', NULL);
INSERT INTO instance_ports VALUES ('00000000-0000-4000-8000-000000000042', '00000000-0000-4000-8000-00000000000a', 'game', 25565, 25565, 'tcp', 'public');
INSERT INTO proxy_configs (proxy_id, forwarding_secret_enc) VALUES ('00000000-0000-4000-8000-000000000042', 'x'), ('00000000-0000-4000-8000-000000000043', 'x');
INSERT INTO proxy_backends (proxy_id, server_id, alias) VALUES ('00000000-0000-4000-8000-000000000042', '00000000-0000-4000-8000-000000000041', 's1');
INSERT INTO jobs (type, host_id, instance_id, state, requester_name) VALUES ('restart', '00000000-0000-4000-8000-00000000000a', '00000000-0000-4000-8000-000000000041', 'running', 'x');

SELECT pg_temp.must_fail('two active jobs on one instance', $$INSERT INTO jobs (type, host_id, instance_id, requester_name) VALUES ('stop', '00000000-0000-4000-8000-00000000000a', '00000000-0000-4000-8000-000000000041', 'x')$$);
SELECT pg_temp.must_fail('failed job without an error code', $$UPDATE jobs SET state = 'failed', finished_at = now()$$);
SELECT pg_temp.must_fail('server behind two proxies', $$INSERT INTO proxy_backends (proxy_id, server_id, alias) VALUES ('00000000-0000-4000-8000-000000000043', '00000000-0000-4000-8000-000000000041', 's1')$$);
SELECT pg_temp.must_fail('proxy behind a proxy', $$INSERT INTO proxy_backends (proxy_id, server_id, alias) VALUES ('00000000-0000-4000-8000-000000000043', '00000000-0000-4000-8000-000000000042', 'p')$$);
SELECT pg_temp.must_fail('port used twice on a host', $$INSERT INTO instance_ports VALUES ('00000000-0000-4000-8000-000000000043', '00000000-0000-4000-8000-00000000000a', 'game', 25565, 25565, 'tcp', 'public')$$);
SELECT pg_temp.must_fail('port row on the wrong host', $$INSERT INTO instance_ports VALUES ('00000000-0000-4000-8000-000000000043', '00000000-0000-4000-8000-00000000000b', 'game', 25565, 25565, 'tcp', 'public')$$);
SELECT pg_temp.must_fail('server without the EULA', $$UPDATE instances SET eula_accepted_at = NULL WHERE name = 's1'$$);
INSERT INTO templates (name, kind, software, minecraft_version, image_id, memory_mb) VALUES ('neoforge', 'server', 'neoforge', '1.21.1', '00000000-0000-4000-8000-000000000011', 2048);
SELECT pg_temp.must_fail('vanilla template', $$UPDATE templates SET software = 'vanilla' WHERE name = 'fabric'$$);
SELECT pg_temp.must_fail('Java template without a version', $$UPDATE templates SET minecraft_version = NULL WHERE name = 'fabric'$$);
INSERT INTO templates (name, kind, software, image_id, memory_mb) VALUES ('bedrock', 'server', 'bedrock', '00000000-0000-4000-8000-000000000011', 2048);
SELECT pg_temp.must_fail('Bedrock proxy', $$UPDATE templates SET kind = 'proxy', image_id = '00000000-0000-4000-8000-000000000012' WHERE name = 'bedrock'$$);
SELECT pg_temp.must_fail('proxy image on a server template', $$UPDATE templates SET image_id = '00000000-0000-4000-8000-000000000012' WHERE name = 'fabric'$$);
SELECT pg_temp.must_fail('schedule with two targets or none', $$INSERT INTO schedules (name, cron, timezone, next_run_at) VALUES ('x', '0 4 * * *', 'UTC', now())$$);
SELECT pg_temp.must_fail('pending deletion without a date', $$UPDATE volumes SET state = 'pending_deletion' WHERE label = 'v5'$$);
INSERT INTO plugin_syncs (volume_id) VALUES ('00000000-0000-4000-8000-000000000031');
INSERT INTO volume_plugins (volume_id, list, source, project_id, version_id, file_name, size_bytes, sha256) VALUES ('00000000-0000-4000-8000-000000000031', 'active', 'curseforge', '1', '1', 'x.jar', 1, repeat('a', 64));
SELECT pg_temp.must_fail('a key for a source that needs none', $$UPDATE plugin_sources SET api_key_enc = 'x' WHERE source = 'hangar'$$);
SELECT pg_temp.must_fail('undoable change without what was before', $$INSERT INTO job_batches (kind, label, requester_name) VALUES ('bedrock_players', 'x', 'x')$$);
SELECT pg_temp.must_fail('plugin file outside its folder', $$INSERT INTO volume_plugins (volume_id, list, source, project_id, version_id, file_name, size_bytes, sha256) VALUES ('00000000-0000-4000-8000-000000000031', 'active', 'hangar', 'x', '1', '../x.jar', 1, repeat('a', 64))$$);
INSERT INTO volume_modpacks (volume_id, source, project_id, version_id, loader_version) VALUES ('00000000-0000-4000-8000-000000000031', 'curseforge', '1', '1', '47.4.10');
SELECT pg_temp.must_fail('stored name of a CurseForge modpack', $$UPDATE volume_modpacks SET project_name = 'x'$$);
SELECT create_metric_partition('2026-01-01');
INSERT INTO metric_samples VALUES ('2026-01-01 00:00Z', '00000000-0000-4000-8000-00000000000a', NULL, 1, 2, 10, 20, 5);
SELECT pg_temp.must_fail('the same host minute twice', $$INSERT INTO metric_samples VALUES ('2026-01-01 00:00Z', '00000000-0000-4000-8000-00000000000a', NULL, 1, 2, 10, 20, 5)$$);
SELECT pg_temp.must_fail('average TPS under the lowest', $$UPDATE metric_samples SET tps_avg = 10, tps_low = 12$$);
SELECT pg_temp.must_fail('average TPS without the lowest', $$UPDATE metric_samples SET tps_avg = 10$$);
SELECT pg_temp.must_fail('public WireGuard range', $$UPDATE wireguard_settings SET subnet = '8.8.8.0/24'$$);
SELECT pg_temp.must_fail('logs kept under 30 days', $$UPDATE retention_settings SET log_days = 29$$);
INSERT INTO log_sets (id, source, host_id, instance_id) VALUES ('00000000-0000-4000-8000-000000000041', 'instance', '00000000-0000-4000-8000-00000000000a', '00000000-0000-4000-8000-000000000041');
SELECT pg_temp.must_fail('deleting an instance that has logs', $$DELETE FROM instances WHERE name = 's1'$$);
SELECT pg_temp.must_fail('Host behind a firewall without WireGuard', $$INSERT INTO hosts (name, agent_address, network_mode, behind_firewall) VALUES ('fw', '192.0.2.98', 'shared', true)$$);
SELECT pg_temp.must_fail('WireGuard key on a shared network', $$INSERT INTO hosts (name, agent_address, network_mode, wireguard_public_key) VALUES ('wg', '192.0.2.99', 'shared', repeat('A', 43) || '=')$$);
INSERT INTO proxy_backends (proxy_id, alias, outside_address, outside_port) VALUES ('00000000-0000-4000-8000-000000000042', 'Old Lobby', 'localhost', 25566);
SELECT pg_temp.must_fail('entry with neither server nor address', $$INSERT INTO proxy_backends (proxy_id, alias) VALUES ('00000000-0000-4000-8000-000000000042', 'x')$$);
SELECT pg_temp.must_fail('entry with both server and address', $$UPDATE proxy_backends SET outside_address = 'a', outside_port = 1 WHERE alias = 's1'$$);
SELECT pg_temp.must_fail('same name in other case', $$INSERT INTO proxy_backends (proxy_id, alias, outside_address, outside_port) VALUES ('00000000-0000-4000-8000-000000000042', 'old lobby', 'b', 1)$$);
SELECT pg_temp.must_fail('quote in a name', $$INSERT INTO proxy_backends (proxy_id, alias, outside_address, outside_port) VALUES ('00000000-0000-4000-8000-000000000042', 'a"b', 'b', 1)$$);
INSERT INTO settings_revisions (instance_id, number, state, memory_mb) VALUES ('00000000-0000-4000-8000-000000000041', 1, 'active', 2048), ('00000000-0000-4000-8000-000000000041', 2, 'pending', 4096);
SELECT pg_temp.must_fail('two pending settings revisions', $$INSERT INTO settings_revisions (instance_id, number, memory_mb) VALUES ('00000000-0000-4000-8000-000000000041', 3, 4096)$$);
SELECT pg_temp.must_fail('two active settings revisions', $$UPDATE settings_revisions SET state = 'active' WHERE number = 2$$);
INSERT INTO audit_events (actor_type, actor_name, action, outcome) VALUES ('system', 'system', 'x', 'accepted');
SELECT pg_temp.must_fail('changing the audit log', $$DELETE FROM audit_events$$);
DO $$ BEGIN
    ASSERT (SELECT forwarding_mod FROM templates WHERE name = 'fabric') = 'fabricproxy-lite';
    ASSERT (SELECT forwarding_mod FROM templates WHERE name = 'neoforge') = 'proxy-compatible-forge';
END $$;
-- Removing a server frees its name and volume.
UPDATE instances SET removed_at = now(), observed_state = 'removed', volume_id = NULL WHERE name = 'p2';
SELECT pg_temp.must_fail('backup schedule that keeps everything', $$INSERT INTO schedules (name, action, instance_id, cron, timezone, next_run_at) VALUES ('b', 'backup', '00000000-0000-4000-8000-000000000041', '0 4 * * *', 'UTC', now())$$);
SELECT pg_temp.must_fail('finished backup without a size', $$INSERT INTO backups (host_id, instance_id, volume_id, name, kind, software, origin, requester_name, state) VALUES ('00000000-0000-4000-8000-00000000000a', '00000000-0000-4000-8000-000000000041', '00000000-0000-4000-8000-000000000031', 's1', 'server', 'fabric', 'manual', 'x', 'ready')$$);
INSERT INTO backup_storage (id, name, provider, endpoint, region, bucket, access_key_id, secret_key_enc) VALUES ('00000000-0000-4000-8000-000000000051', 'b2', 'backblaze', 'https://s3.example.com', 'r', 'b', 'k', 'x');
SELECT pg_temp.must_fail('restart schedule with a storage', $$INSERT INTO schedules (name, action, instance_id, cron, timezone, next_run_at, storage_id) VALUES ('b', 'restart', '00000000-0000-4000-8000-000000000041', '0 4 * * *', 'UTC', now(), '00000000-0000-4000-8000-000000000051')$$);
SELECT pg_temp.must_fail('command schedule without a command', $$INSERT INTO schedules (name, action, instance_id, cron, timezone, next_run_at) VALUES ('b', 'command', '00000000-0000-4000-8000-000000000041', '0 4 * * *', 'UTC', now())$$);
SELECT pg_temp.must_fail('start schedule with a command', $$INSERT INTO schedules (name, action, instance_id, cron, timezone, next_run_at, command) VALUES ('b', 'start', '00000000-0000-4000-8000-000000000041', '0 4 * * *', 'UTC', now(), 'list')$$);
SELECT pg_temp.must_fail('copy without a storage', $$INSERT INTO backups (host_id, instance_id, volume_id, name, kind, software, origin, requester_name, copy_state) VALUES ('00000000-0000-4000-8000-00000000000a', '00000000-0000-4000-8000-000000000041', '00000000-0000-4000-8000-000000000031', 's1', 'server', 'fabric', 'manual', 'x', 'waiting')$$);
SELECT pg_temp.must_fail('upload with an instance', $$INSERT INTO jobs (type, host_id, instance_id, requester_name) VALUES ('upload_backup', '00000000-0000-4000-8000-00000000000a', '00000000-0000-4000-8000-000000000041', 'x')$$);
INSERT INTO alerts (kind, subject_id, title, detail, link) VALUES ('server_down', '00000000-0000-4000-8000-000000000041', 't', 'd', '/');
SELECT pg_temp.must_fail('the same open alert twice', $$INSERT INTO alerts (kind, subject_id, title, detail, link) VALUES ('server_down', '00000000-0000-4000-8000-000000000041', 't', 'd', '/')$$);
SELECT pg_temp.must_fail('a lag alert at nearly full speed', $$UPDATE alert_settings SET min_tps = 19$$);
SELECT pg_temp.must_fail('phone without a user', $$INSERT INTO alert_channels (type, name, address_enc, address_hash, categories) VALUES ('push', 'x', 'x', 'x', '{offline}')$$);
SELECT pg_temp.must_fail('unknown alert category', $$INSERT INTO alert_channels (type, name, address_enc, address_hash, categories) VALUES ('discord', 'x', 'x', 'x', '{weather}')$$);
INSERT INTO users (id, username, password_hash, role) VALUES ('00000000-0000-4000-8000-000000000061', 'robin', 'x', 'viewer');
INSERT INTO trusted_devices (token_hash, user_id, expires_at) VALUES ('x', '00000000-0000-4000-8000-000000000061', now() + interval '30 days');
SELECT pg_temp.must_fail('trusting a device for over 30 days', $$UPDATE trusted_devices SET expires_at = now() + interval '31 days'$$);
INSERT INTO data_packs (volume_id, file_name, source, project_id, version_id, size_bytes) VALUES ('00000000-0000-4000-8000-000000000031', 'x.zip', 'manual', 'x.zip', '1', 1);
SELECT pg_temp.must_fail('data pack outside its folder', $$INSERT INTO data_packs (volume_id, file_name, source, project_id, version_id, size_bytes) VALUES ('00000000-0000-4000-8000-000000000031', '../x.zip', 'manual', 'y', '1', 1)$$);
SELECT pg_temp.must_fail('the same data pack twice', $$INSERT INTO data_packs (volume_id, file_name, source, project_id, version_id, size_bytes) VALUES ('00000000-0000-4000-8000-000000000031', 'y.zip', 'manual', 'x.zip', '2', 1)$$);
SELECT pg_temp.must_fail('served resource pack under another name than its SHA-1', $$INSERT INTO resource_packs (place, hosted, sha1, file_name, source, project_id, version_id, size_bytes) VALUES ('x', true, repeat('a', 40), 'x.zip', 'manual', 'x.zip', '1', 1)$$);
SELECT pg_temp.must_fail('CurseForge world without its ids', $$INSERT INTO imports (host_id, content, source, filename, size_bytes, expires_at) VALUES ('00000000-0000-4000-8000-00000000000a', 'world', 'curseforge', 'x.zip', 1, now())$$);
INSERT INTO player_visits (instance_id, name, joined_at) VALUES ('00000000-0000-4000-8000-000000000041', 'Alex', now());
SELECT pg_temp.must_fail('a player who is there twice', $$INSERT INTO player_visits (instance_id, name, joined_at) VALUES ('00000000-0000-4000-8000-000000000041', 'Alex', now() + interval '1 hour')$$);
SELECT pg_temp.must_fail('leaving before joining', $$UPDATE player_visits SET left_at = joined_at - interval '1 second'$$);
ROLLBACK;
\echo constraints ok
