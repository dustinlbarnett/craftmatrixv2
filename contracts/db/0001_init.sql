-- CraftMatrix M0 draft schema. PostgreSQL 16 or later.
-- "Owner" names the module that writes the table. Other modules may read it
-- or hold a foreign key to it, but change it only through the owner's code.
-- River creates its own tables with its own migrations. They are not here.
-- Columns ending in _enc hold AES-256-GCM ciphertext. The key is a file
-- outside the database and must be backed up with it.

BEGIN;

-- ---------------------------------------------------------------- M1 identity

CREATE TABLE users (                                        -- Owner: M1
    id                  uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    username            text NOT NULL CHECK (username ~ '^[A-Za-z0-9._-]{3,32}$'),
    password_hash       text NOT NULL,                      -- Argon2id, PHC string
    must_change_password boolean NOT NULL DEFAULT false,
    role                text NOT NULL CHECK (role IN ('viewer', 'operator', 'admin')),
    mfa_secret_enc      bytea,
    mfa_confirmed_at    timestamptz,
    mfa_last_step       bigint,                             -- last TOTP step used, stops replay
    disabled_at         timestamptz,
    created_at          timestamptz NOT NULL DEFAULT now(),
    updated_at          timestamptz NOT NULL DEFAULT now(),
    CHECK (mfa_confirmed_at IS NULL OR mfa_secret_enc IS NOT NULL)
);
CREATE UNIQUE INDEX users_username_key ON users (lower(username));

CREATE TABLE user_recovery_codes (                          -- Owner: M1
    user_id     uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    code_hash   bytea NOT NULL,
    used_at     timestamptz,
    last_tried_at timestamptz,
    last_error  text,                                       -- null while the agent is only unreachable
    PRIMARY KEY (user_id, code_hash)
);

CREATE TABLE sessions (                                     -- Owner: M1
    token_hash      bytea PRIMARY KEY,                      -- SHA-256 of the cookie value
    user_id         uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    csrf_token_hash bytea NOT NULL,
    mfa_passed      boolean NOT NULL DEFAULT false,
    source_ip       inet,
    created_at      timestamptz NOT NULL DEFAULT now(),
    last_used_at    timestamptz NOT NULL DEFAULT now(),
    expires_at      timestamptz NOT NULL
);
CREATE INDEX sessions_user_idx ON sessions (user_id);
CREATE INDEX sessions_expires_idx ON sessions (expires_at);

CREATE TABLE login_throttles (                              -- Owner: M1
    key             text PRIMARY KEY,                       -- 'user:<name>' or 'ip:<address>'
    failures        integer NOT NULL DEFAULT 0,
    window_started_at timestamptz NOT NULL DEFAULT now(),
    locked_until    timestamptz
);

CREATE TABLE audit_events (                                 -- Owner: M1, written through its interface
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    occurred_at timestamptz NOT NULL DEFAULT now(),
    actor_type  text NOT NULL CHECK (actor_type IN ('user', 'schedule', 'system')),
    actor_id    uuid,                                       -- no foreign key: history outlives the actor
    actor_name  text NOT NULL,
    source_ip   inet,
    action      text NOT NULL,                              -- API operationId, e.g. restartInstance
    target_type text,
    target_id   text,
    target_name text,
    outcome     text NOT NULL CHECK (outcome IN ('accepted', 'succeeded', 'failed', 'denied')),
    job_id      uuid,
    details     jsonb NOT NULL DEFAULT '{}'                 -- never secrets
);
CREATE INDEX audit_events_time_idx ON audit_events (occurred_at DESC);
CREATE INDEX audit_events_target_idx ON audit_events (target_type, target_id, occurred_at DESC);
CREATE INDEX audit_events_actor_idx ON audit_events (actor_id, occurred_at DESC);

CREATE FUNCTION audit_events_append_only() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'audit_events is append only';
END $$;
CREATE TRIGGER audit_events_no_change BEFORE UPDATE OR DELETE OR TRUNCATE ON audit_events
    FOR EACH STATEMENT EXECUTE FUNCTION audit_events_append_only();

-- ------------------------------------------------------------------- M2 hosts

CREATE TABLE wireguard_settings (                           -- Owner: M2, always one row
    only_row    boolean PRIMARY KEY DEFAULT true CHECK (only_row),
    subnet      cidr NOT NULL DEFAULT '10.213.0.0/24'       -- fixed once a WireGuard host is enrolled
                CHECK (masklen(subnet) = 24 AND (subnet << '10.0.0.0/8' OR subnet << '172.16.0.0/12' OR subnet << '192.168.0.0/16'))
);
INSERT INTO wireguard_settings DEFAULT VALUES;

CREATE TABLE hosts (                                        -- Owner: M2
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    name            text NOT NULL,
    agent_address   text NOT NULL,                          -- name or IP the control plane connects to
    agent_port      integer NOT NULL DEFAULT 9443 CHECK (agent_port BETWEEN 1 AND 65535),
    network_mode    text NOT NULL DEFAULT 'wireguard' CHECK (network_mode IN ('shared', 'wireguard')),
    private_address inet,                                   -- address that proxies on other hosts use
    wireguard_public_key text CHECK (length(wireguard_public_key) = 44),
    wireguard_endpoint text,
    network_revision text,                                  -- last host list that the agent applied
    backend_port_min integer NOT NULL DEFAULT 25600,        -- ASSUMPTION A3: range the host firewall opens
    backend_port_max integer NOT NULL DEFAULT 25699,        -- to the private subnet only
    status          text NOT NULL DEFAULT 'pending'
                    CHECK (status IN ('pending', 'online', 'offline')),
    agent_version   text,
    checks          jsonb NOT NULL DEFAULT '[]',            -- agent schema HostCheck
    engine          text CHECK (engine IN ('docker', 'podman')),
    engine_version  text,
    rootless        boolean,
    cpu_count       integer,
    memory_total_mb integer,
    memory_free_mb  integer,
    disk_total_mb   bigint,
    disk_free_mb    bigint,
    used_ports      integer[] NOT NULL DEFAULT '{}',        -- everything listening, not only instances
    last_seen_at    timestamptz,
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now(),
    removed_at      timestamptz,                            -- kept, because job history points here
    CHECK (network_mode = 'wireguard' OR (wireguard_public_key IS NULL AND wireguard_endpoint IS NULL)),
    CHECK (backend_port_min BETWEEN 1024 AND backend_port_max AND backend_port_max <= 65535)
);
CREATE UNIQUE INDEX hosts_name_key ON hosts (lower(name)) WHERE removed_at IS NULL;
CREATE UNIQUE INDEX hosts_private_address_key ON hosts (private_address) WHERE removed_at IS NULL;
CREATE UNIQUE INDEX hosts_wireguard_key ON hosts (wireguard_public_key) WHERE removed_at IS NULL;

CREATE TABLE host_enrollment_tokens (                       -- Owner: M2
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    host_id     uuid NOT NULL REFERENCES hosts (id) ON DELETE CASCADE,
    secret_enc  bytea NOT NULL,                             -- needed to check the agent's proof
    expires_at  timestamptz NOT NULL,
    used_at     timestamptz,
    created_by  uuid REFERENCES users (id) ON DELETE SET NULL,
    created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX host_enrollment_one_open_idx ON host_enrollment_tokens (host_id) WHERE used_at IS NULL;

CREATE TABLE agent_certificates (                           -- Owner: M2
    serial      text PRIMARY KEY,
    host_id     uuid NOT NULL REFERENCES hosts (id) ON DELETE CASCADE,
    sha256      bytea NOT NULL UNIQUE,
    not_before  timestamptz NOT NULL,
    not_after   timestamptz NOT NULL,
    revoked_at  timestamptz,
    CHECK (not_after > not_before)
);
CREATE INDEX agent_certificates_host_idx ON agent_certificates (host_id);

-- --------------------------------------------------------------- M3 inventory

CREATE TABLE approved_images (                              -- Owner: M3
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    reference   text NOT NULL UNIQUE,                       -- e.g. docker.io/itzg/minecraft-server:java21
    kind        text NOT NULL CHECK (kind IN ('server', 'proxy')),
    created_at  timestamptz NOT NULL DEFAULT now(),
    UNIQUE (id, kind)
);

CREATE TABLE templates (                                    -- Owner: M3
    id                  uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    name                text NOT NULL,
    kind                text NOT NULL,
    software            text NOT NULL,
    minecraft_version   text,                               -- servers only
    image_id            uuid NOT NULL,
    memory_mb           integer NOT NULL CHECK (memory_mb >= 256),
    cpu_limit           numeric(5, 2) CHECK (cpu_limit > 0),
    stop_timeout_seconds integer NOT NULL DEFAULT 120 CHECK (stop_timeout_seconds BETWEEN 10 AND 1800),
    settings            jsonb NOT NULL DEFAULT '{}',        -- API schema InstanceSettings
    forwarding_mod      text GENERATED ALWAYS AS (          -- mod the server needs behind Velocity
                        CASE software WHEN 'fabric' THEN 'fabricproxy-lite'
                                      WHEN 'forge' THEN 'proxy-compatible-forge' END) STORED,
    archived_at         timestamptz,
    created_at          timestamptz NOT NULL DEFAULT now(),
    updated_at          timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (image_id, kind) REFERENCES approved_images (id, kind),
    CHECK ((kind = 'server' AND software IN ('paper', 'fabric', 'forge') AND minecraft_version IS NOT NULL)
        OR (kind = 'proxy' AND software = 'velocity'))
);
CREATE UNIQUE INDEX templates_name_key ON templates (lower(name)) WHERE archived_at IS NULL;

CREATE TABLE volumes (                                      -- Owner: M3
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    host_id     uuid NOT NULL REFERENCES hosts (id),
    engine_name text NOT NULL,                              -- volume name on the host
    label       text NOT NULL,                              -- instance name when created, shown after removal
    template_id uuid REFERENCES templates (id),             -- default when the volume is used again
    minecraft_version text,                                 -- last version that loaded the world
    state       text NOT NULL DEFAULT 'attached'
                CHECK (state IN ('attached', 'retained', 'pending_deletion', 'deleted')),
    size_mb     bigint,
    created_at  timestamptz NOT NULL DEFAULT now(),
    retained_at timestamptz,
    delete_after timestamptz,                               -- end of the 7-day undo period
    deleted_at  timestamptz,
    UNIQUE (host_id, engine_name),
    UNIQUE (id, host_id),
    CHECK ((state = 'deleted') = (deleted_at IS NOT NULL)),
    CHECK (state <> 'pending_deletion' OR delete_after IS NOT NULL)
);

CREATE TABLE instances (                                    -- Owner: M3 (M2 updates observed_state)
    id                  uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    host_id             uuid NOT NULL REFERENCES hosts (id),
    template_id         uuid NOT NULL REFERENCES templates (id),
    volume_id           uuid,                               -- null once removed
    name                text NOT NULL CHECK (name ~ '^[a-z0-9][a-z0-9-]{0,38}[a-z0-9]$'),
    kind                text NOT NULL CHECK (kind IN ('server', 'proxy')),
    software            text NOT NULL,                      -- copied from the template at deployment
    minecraft_version   text,
    image_reference     text NOT NULL,
    image_digest        text,                               -- resolved by the agent at pull time
    source              text NOT NULL CHECK (source IN ('new', 'imported', 'existing_volume')),
    exposure            text NOT NULL DEFAULT 'direct' CHECK (exposure IN ('direct', 'proxy_only')),
    -- proxy_only without a proxy is allowed: the server runs but players cannot reach it.
    desired_state       text NOT NULL DEFAULT 'running' CHECK (desired_state IN ('running', 'stopped')),
    observed_state      text NOT NULL DEFAULT 'creating'
                        CHECK (observed_state IN ('creating', 'starting', 'running', 'stopping', 'stopped',
                                                  'unhealthy', 'crashed', 'missing', 'unknown', 'removed')),
    observed_at         timestamptz,
    players_online      integer,
    players_max         integer,
    eula_accepted_at    timestamptz,
    eula_accepted_by    uuid REFERENCES users (id) ON DELETE SET NULL,
    created_at          timestamptz NOT NULL DEFAULT now(),
    updated_at          timestamptz NOT NULL DEFAULT now(),
    removed_at          timestamptz,
    UNIQUE (id, host_id),
    UNIQUE (id, kind),
    FOREIGN KEY (volume_id, host_id) REFERENCES volumes (id, host_id),
    CHECK (kind = 'proxy' OR eula_accepted_at IS NOT NULL),
    CHECK (kind = 'server' OR exposure = 'direct'),
    CHECK ((removed_at IS NOT NULL) = (observed_state = 'removed')),
    CHECK ((removed_at IS NULL) = (volume_id IS NOT NULL))
);
CREATE UNIQUE INDEX instances_name_key ON instances (name) WHERE removed_at IS NULL;
CREATE UNIQUE INDEX instances_volume_key ON instances (volume_id);
CREATE INDEX instances_host_idx ON instances (host_id) WHERE removed_at IS NULL;

-- Every saved version of an instance's settings. Exposure is on the instance.
CREATE TABLE settings_revisions (                           -- Owner: M3
    instance_id         uuid NOT NULL REFERENCES instances (id) ON DELETE CASCADE,
    number              integer NOT NULL CHECK (number > 0),        -- 1 is the deployment
    state               text NOT NULL DEFAULT 'pending'
                        CHECK (state IN ('pending', 'active', 'failed', 'replaced')),
    memory_mb           integer NOT NULL CHECK (memory_mb >= 256),
    cpu_limit           numeric(5, 2) CHECK (cpu_limit > 0),
    stop_timeout_seconds integer NOT NULL DEFAULT 120 CHECK (stop_timeout_seconds BETWEEN 10 AND 1800),
    settings            jsonb NOT NULL DEFAULT '{}',        -- API schema InstanceSettings, complete
    error_message       text,
    changed_by          uuid REFERENCES users (id) ON DELETE SET NULL,
    created_at          timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (instance_id, number),
    CHECK ((state = 'failed') = (error_message IS NOT NULL))
);
CREATE UNIQUE INDEX settings_one_active_idx ON settings_revisions (instance_id) WHERE state = 'active';
CREATE UNIQUE INDEX settings_one_pending_idx ON settings_revisions (instance_id) WHERE state = 'pending';

-- Rows are deleted when the instance is removed, which frees the port.
CREATE TABLE instance_ports (                               -- Owner: M3
    instance_id     uuid NOT NULL,
    host_id         uuid NOT NULL,
    purpose         text NOT NULL CHECK (purpose IN ('game')),
    container_port  integer NOT NULL CHECK (container_port BETWEEN 1 AND 65535),
    host_port       integer CHECK (host_port BETWEEN 1024 AND 65535),
    protocol        text NOT NULL DEFAULT 'tcp' CHECK (protocol IN ('tcp', 'udp')),
    bind            text NOT NULL CHECK (bind IN ('public', 'private', 'none')),
    PRIMARY KEY (instance_id, purpose, protocol),
    FOREIGN KEY (instance_id, host_id) REFERENCES instances (id, host_id) ON DELETE CASCADE,
    UNIQUE (host_id, host_port, protocol),
    CHECK ((bind = 'none') = (host_port IS NULL))           -- none: only the shared container network
);

-- ------------------------------------------------------------ M3 proxy config

CREATE TABLE proxy_configs (                                -- Owner: M3
    proxy_id            uuid PRIMARY KEY,
    proxy_kind          text NOT NULL DEFAULT 'proxy' CHECK (proxy_kind = 'proxy'),
    forwarding_secret_enc bytea NOT NULL,                   -- Velocity modern forwarding
    forced_hosts        jsonb NOT NULL DEFAULT '[]',        -- API schema ForcedHost
    revision            integer NOT NULL DEFAULT 1,         -- goes up on every change
    applied_revision    integer NOT NULL DEFAULT 0,         -- last revision the agent confirmed
    updated_at          timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (proxy_id, proxy_kind) REFERENCES instances (id, kind) ON DELETE CASCADE,
    CHECK (applied_revision <= revision)
);

CREATE TABLE proxy_backends (                               -- Owner: M3
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    proxy_id        uuid NOT NULL REFERENCES proxy_configs (proxy_id) ON DELETE CASCADE,
    alias           text NOT NULL CHECK (alias ~ '^[^[:cntrl:]"\\]{1,64}$'),    -- imported names stay as they are
    default_order   integer CHECK (default_order > 0),      -- null: reachable, but not a landing server
    server_id       uuid UNIQUE,                            -- one proxy per server
    server_kind     text NOT NULL DEFAULT 'server' CHECK (server_kind = 'server'),
    -- Set instead of server_id for a server that the platform does not run yet.
    outside_address text,
    outside_port    integer CHECK (outside_port BETWEEN 1 AND 65535),
    host_id         uuid REFERENCES hosts (id) ON DELETE SET NULL,  -- host with that address
    online          boolean,
    seen_version    text,                                   -- from its status answer
    created_at      timestamptz NOT NULL DEFAULT now(),
    UNIQUE (proxy_id, default_order) DEFERRABLE INITIALLY DEFERRED,
    FOREIGN KEY (server_id, server_kind) REFERENCES instances (id, kind),
    CHECK ((server_id IS NULL) = (outside_address IS NOT NULL)),
    CHECK ((outside_address IS NULL) = (outside_port IS NULL)),
    CHECK (server_id IS NULL OR (host_id IS NULL AND online IS NULL AND seen_version IS NULL))
);
-- Upper and lower case make no difference, so that /server never has two matches.
CREATE UNIQUE INDEX proxy_backends_alias_key ON proxy_backends (proxy_id, lower(alias));

-- ------------------------------------------------------- M3 groups, schedules

CREATE TABLE groups (                                       -- Owner: M3
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    name        text NOT NULL,
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX groups_name_key ON groups (lower(name));

CREATE TABLE group_members (                                -- Owner: M3
    group_id    uuid NOT NULL REFERENCES groups (id) ON DELETE CASCADE,
    instance_id uuid NOT NULL REFERENCES instances (id) ON DELETE CASCADE,
    position    integer NOT NULL CHECK (position > 0),      -- restart order
    PRIMARY KEY (group_id, instance_id),
    UNIQUE (group_id, position) DEFERRABLE INITIALLY DEFERRED
);

CREATE TABLE schedules (                                    -- Owner: M3
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    name            text NOT NULL,
    action          text NOT NULL DEFAULT 'restart' CHECK (action = 'restart'),
    instance_id     uuid REFERENCES instances (id) ON DELETE CASCADE,
    group_id        uuid REFERENCES groups (id) ON DELETE CASCADE,
    cron            text NOT NULL,                          -- five fields
    timezone        text NOT NULL,                          -- IANA name, e.g. America/Chicago
    warning_seconds integer NOT NULL DEFAULT 300 CHECK (warning_seconds BETWEEN 0 AND 3600),
    enabled         boolean NOT NULL DEFAULT true,
    next_run_at     timestamptz,
    updated_by      uuid REFERENCES users (id) ON DELETE SET NULL,
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now(),
    CHECK (num_nonnulls(instance_id, group_id) = 1),
    CHECK (enabled = (next_run_at IS NOT NULL))
);
CREATE UNIQUE INDEX schedules_name_key ON schedules (lower(name));
CREATE INDEX schedules_due_idx ON schedules (next_run_at) WHERE enabled;

-- -------------------------------------------------------------------- M2 jobs

CREATE TABLE job_batches (                                  -- Owner: M2
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    kind            text NOT NULL CHECK (kind IN ('group_restart', 'proxy_assignment', 'deploy_with_proxy', 'remove_with_proxy')),
    group_id        uuid REFERENCES groups (id) ON DELETE SET NULL,
    label           text NOT NULL,                          -- group or proxy name when started
    state           text NOT NULL DEFAULT 'running'
                    CHECK (state IN ('running', 'succeeded', 'failed', 'canceled')),
    requested_by    uuid REFERENCES users (id) ON DELETE SET NULL,
    requester_name  text NOT NULL,                          -- user name, schedule name or 'system'
    schedule_id     uuid REFERENCES schedules (id) ON DELETE SET NULL,
    created_at      timestamptz NOT NULL DEFAULT now(),
    finished_at     timestamptz,
    previous        jsonb,                                  -- what a rollback restores, never secrets
    rollback        text CHECK (rollback IN ('running', 'succeeded', 'failed')),
    CHECK ((state = 'running') = (finished_at IS NULL)),
    CHECK (rollback IS NULL OR kind = 'proxy_assignment'),
    CHECK (kind <> 'proxy_assignment' OR previous IS NOT NULL)
);
CREATE UNIQUE INDEX job_batches_one_per_group_idx ON job_batches (group_id) WHERE state = 'running';

CREATE TABLE jobs (                                         -- Owner: M2
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),     -- also the agent operation id
    type            text NOT NULL CHECK (type IN
                    ('deploy', 'import', 'start', 'stop', 'restart', 'kill', 'remove',
                     'configure_instance', 'configure_proxy', 'sync_plugins', 'manage_players', 'delete_volume')),
    host_id         uuid NOT NULL REFERENCES hosts (id),
    instance_id     uuid REFERENCES instances (id),
    volume_id       uuid REFERENCES volumes (id),
    batch_id        uuid REFERENCES job_batches (id) ON DELETE CASCADE,
    batch_position  integer,
    schedule_id     uuid REFERENCES schedules (id) ON DELETE SET NULL,
    requested_by    uuid REFERENCES users (id) ON DELETE SET NULL,
    requester_name  text NOT NULL,                          -- user name, schedule name or 'system'
    state           text NOT NULL DEFAULT 'queued'
                    CHECK (state IN ('waiting', 'queued', 'running', 'disconnected',
                                     'succeeded', 'failed', 'canceled', 'skipped')),
    params          jsonb NOT NULL DEFAULT '{}',            -- never secrets
    progress        integer NOT NULL DEFAULT 0 CHECK (progress BETWEEN 0 AND 100),
    error_code      text,
    error_message   text,
    log_tail        text[],                                 -- recent server log lines on failure
    result          jsonb,
    river_job_id    bigint,
    created_at      timestamptz NOT NULL DEFAULT now(),
    started_at      timestamptz,
    finished_at     timestamptz,
    CHECK ((type = 'delete_volume') = (instance_id IS NULL)),
    CHECK (type <> 'delete_volume' OR volume_id IS NOT NULL),
    CHECK ((batch_id IS NULL) = (batch_position IS NULL)),
    CHECK (state NOT IN ('waiting', 'skipped') OR batch_id IS NOT NULL),
    CHECK ((state IN ('succeeded', 'failed', 'canceled', 'skipped')) = (finished_at IS NOT NULL)),
    CHECK ((state = 'failed') = (error_code IS NOT NULL)),
    UNIQUE (batch_id, batch_position)
);
-- Only one job can act on an instance, or on a volume, at a time.
CREATE UNIQUE INDEX jobs_one_active_per_instance_idx ON jobs (instance_id)
    WHERE state IN ('queued', 'running', 'disconnected');
CREATE UNIQUE INDEX jobs_one_active_per_volume_idx ON jobs (volume_id)
    WHERE type = 'delete_volume' AND state IN ('queued', 'running', 'disconnected');
CREATE INDEX jobs_created_idx ON jobs (created_at DESC);
CREATE INDEX jobs_instance_idx ON jobs (instance_id, created_at DESC);
CREATE INDEX jobs_open_host_idx ON jobs (host_id) WHERE finished_at IS NULL;

CREATE TABLE job_steps (                                    -- Owner: M2
    job_id      uuid NOT NULL REFERENCES jobs (id) ON DELETE CASCADE,
    position    integer NOT NULL,
    name        text NOT NULL,
    state       text NOT NULL DEFAULT 'pending'
                CHECK (state IN ('pending', 'running', 'succeeded', 'failed', 'skipped')),
    message     text,
    started_at  timestamptz,
    finished_at timestamptz,
    PRIMARY KEY (job_id, position)
);

-- The unique key means a due time can start only one restart.
CREATE TABLE schedule_runs (                                -- Owner: M3
    schedule_id uuid NOT NULL REFERENCES schedules (id) ON DELETE CASCADE,
    due_at      timestamptz NOT NULL,
    outcome     text NOT NULL CHECK (outcome IN ('started', 'skipped')),
    reason      text,                                       -- e.g. missed, instance_busy, host_offline
    job_id      uuid REFERENCES jobs (id) ON DELETE SET NULL,
    batch_id    uuid REFERENCES job_batches (id) ON DELETE SET NULL,
    PRIMARY KEY (schedule_id, due_at),
    CHECK (outcome = 'started' OR reason IS NOT NULL),
    CHECK (num_nonnulls(job_id, batch_id) <= 1)
);

-- ------------------------------------------------------------------ M6 import

CREATE TABLE imports (                                      -- Owner: M6
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),     -- also the upload id
    host_id         uuid NOT NULL REFERENCES hosts (id),
    content         text NOT NULL CHECK (content IN ('world', 'server', 'proxy')),
    source          text NOT NULL DEFAULT 'upload' CHECK (source IN ('upload', 'folder')),
    filename        text NOT NULL,                          -- or the name in the import folder
    size_bytes      bigint CHECK (size_bytes > 0),
    received_bytes  bigint NOT NULL DEFAULT 0,
    state           text NOT NULL DEFAULT 'uploading'
                    CHECK (state IN ('uploading', 'inspecting', 'ready', 'rejected', 'consumed', 'expired')),
    inspection      jsonb,                                  -- API schema ImportInspection
    error_code      text,
    error_message   text,
    instance_id     uuid REFERENCES instances (id),
    created_by      uuid REFERENCES users (id) ON DELETE SET NULL,
    created_at      timestamptz NOT NULL DEFAULT now(),
    expires_at      timestamptz NOT NULL,
    CHECK (received_bytes BETWEEN 0 AND size_bytes),
    CHECK (source = 'folder' OR size_bytes IS NOT NULL),
    CHECK (state NOT IN ('ready', 'consumed') OR inspection IS NOT NULL),
    CHECK (state <> 'consumed' OR instance_id IS NOT NULL),
    CHECK ((state = 'rejected') = (error_code IS NOT NULL))
);
CREATE INDEX imports_expires_idx ON imports (expires_at) WHERE state NOT IN ('consumed', 'expired');

-- ----------------------------------------------------------------- M9 plugins

CREATE TABLE plugin_sources (                               -- Owner: M9
    source      text PRIMARY KEY CHECK (source IN ('hangar', 'modrinth', 'curseforge')),
    enabled     boolean NOT NULL DEFAULT true,
    api_key_enc bytea,                                      -- CurseForge only. Saved after CurseForge accepted it
    updated_by  uuid REFERENCES users (id) ON DELETE SET NULL,
    updated_at  timestamptz NOT NULL DEFAULT now(),
    CHECK (source = 'curseforge' OR api_key_enc IS NULL)
);
-- CurseForge is on without a key, so that using it asks an Admin for one.
INSERT INTO plugin_sources (source) VALUES ('hangar'), ('modrinth'), ('curseforge');

-- Changes are staged and take effect at the next start. The files live on the
-- volume, so both tables belong to the volume and survive removing the server.
CREATE TABLE plugin_syncs (                                 -- Owner: M9
    volume_id       uuid PRIMARY KEY REFERENCES volumes (id) ON DELETE CASCADE,
    revision        integer NOT NULL DEFAULT 0,             -- goes up on every change
    applied_revision integer NOT NULL DEFAULT 0,            -- last revision that started well
    state           text NOT NULL DEFAULT 'applied' CHECK (state IN ('applied', 'staged', 'failed')),
    error_message   text,
    updated_at      timestamptz NOT NULL DEFAULT now(),
    CHECK (applied_revision <= revision),
    CHECK ((state = 'failed') = (error_message IS NOT NULL))
);

-- The active list is what runs now. The staged list is the complete wanted
-- list. It replaces the active one once the server starts with it.
CREATE TABLE volume_plugins (                               -- Owner: M9
    volume_id       uuid NOT NULL REFERENCES plugin_syncs (volume_id) ON DELETE CASCADE,
    list            text NOT NULL CHECK (list IN ('active', 'staged')),
    source          text NOT NULL CHECK (source IN ('hangar', 'modrinth', 'curseforge', 'manual')),
    project_id      text NOT NULL,                          -- the source's own id. For manual files, the file name
    version_id      text NOT NULL,                          -- the source's own id. For manual files, the SHA-256
    project_name    text,                                   -- not stored for CurseForge, whose terms
    version_name    text,                                   -- restrict saving API data
    project_url     text,
    file_name       text NOT NULL CHECK (file_name ~ '^[A-Za-z0-9][A-Za-z0-9._+-]{0,120}\.jar$'),
    size_bytes      bigint NOT NULL CHECK (size_bytes > 0),
    sha256          text NOT NULL CHECK (sha256 ~ '^[0-9a-f]{64}$'),
    enabled         boolean NOT NULL DEFAULT true,
    locked          boolean NOT NULL DEFAULT false,         -- forwarding mod of a server behind a proxy
    requires        text[] NOT NULL DEFAULT '{}',           -- 'source:project_id' of required projects
    installed_by    uuid REFERENCES users (id) ON DELETE SET NULL,
    installed_at    timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (volume_id, list, source, project_id),
    UNIQUE (volume_id, list, file_name),
    CHECK (enabled OR NOT locked),
    CHECK (source <> 'curseforge' OR num_nonnulls(project_name, version_name, project_url) = 0)
);

-- ------------------------------------------------------ M10 logs and metrics

CREATE TABLE retention_settings (                           -- Owner: M10, always one row
    only_row    boolean PRIMARY KEY DEFAULT true CHECK (only_row),
    log_days    integer NOT NULL DEFAULT 30 CHECK (log_days BETWEEN 30 AND 365),
    metric_days integer NOT NULL DEFAULT 30 CHECK (metric_days BETWEEN 30 AND 365)
);
INSERT INTO retention_settings DEFAULT VALUES;

-- An index of the logs that exist. The lines stay in files: on the host for
-- instances and agents, on the control plane's own volume for its logs.
CREATE TABLE log_sets (                                     -- Owner: M10
    id          uuid PRIMARY KEY,                           -- the instance id, the host id, or the nil uuid
    source      text NOT NULL CHECK (source IN ('instance', 'agent', 'control_plane')),
    host_id     uuid REFERENCES hosts (id),
    instance_id uuid REFERENCES instances (id),             -- kept after the server is removed
    first_day   date,
    last_day    date,
    size_bytes  bigint NOT NULL DEFAULT 0,                  -- compressed
    gaps        jsonb NOT NULL DEFAULT '[]',                -- [{"from", "to", "reason"}]
    updated_at  timestamptz NOT NULL DEFAULT now(),
    CHECK ((source = 'instance') = (instance_id IS NOT NULL)),
    CHECK ((source = 'control_plane') = (host_id IS NULL)),
    CHECK (id = coalesce(instance_id, host_id, '00000000-0000-0000-0000-000000000000')),
    CHECK (first_day <= last_day)
);

-- One row per minute. One partition per UTC day, so that old days are dropped
-- at once. M10 creates partitions ahead of time with the function below.
CREATE TABLE metric_samples (                               -- Owner: M10
    minute          timestamptz NOT NULL,
    host_id         uuid NOT NULL REFERENCES hosts (id),
    instance_id     uuid REFERENCES instances (id),         -- null: the whole host
    cpu_avg         real NOT NULL CHECK (cpu_avg >= 0),     -- CPU cores in use, 1.5 is one and a half
    cpu_peak        real NOT NULL,
    memory_avg_mb   integer NOT NULL CHECK (memory_avg_mb >= 0),
    memory_peak_mb  integer NOT NULL,
    disk_used_mb    bigint,                                 -- volume size, or used space on the host
    CHECK (cpu_peak >= cpu_avg AND memory_peak_mb >= memory_avg_mb),
    CHECK (minute = date_trunc('minute', minute, 'UTC')),
    UNIQUE NULLS NOT DISTINCT (host_id, instance_id, minute)
) PARTITION BY RANGE (minute);

CREATE FUNCTION create_metric_partition(day date) RETURNS void LANGUAGE plpgsql AS $$
BEGIN
    EXECUTE format('CREATE TABLE IF NOT EXISTS %I PARTITION OF metric_samples FOR VALUES FROM (%L) TO (%L)',
        'metric_samples_' || to_char(day, 'YYYYMMDD'),
        day::timestamp AT TIME ZONE 'UTC', (day + 1)::timestamp AT TIME ZONE 'UTC');
END $$;

COMMIT;
