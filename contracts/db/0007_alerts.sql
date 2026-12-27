-- Alerts about servers and hosts, and the phones, browsers and Discord
-- channels that receive them.

BEGIN;

CREATE TABLE alert_settings (                               -- Owner: M12, always one row
    only_row        boolean PRIMARY KEY DEFAULT true CHECK (only_row),
    cpu_percent     integer NOT NULL DEFAULT 90 CHECK (cpu_percent BETWEEN 50 AND 100),
    memory_percent  integer NOT NULL DEFAULT 90 CHECK (memory_percent BETWEEN 50 AND 100),
    disk_percent    integer NOT NULL DEFAULT 90 CHECK (disk_percent BETWEEN 50 AND 100),
    minutes         integer NOT NULL DEFAULT 5 CHECK (minutes BETWEEN 2 AND 60),    -- for CPU and memory
    push_key_enc    bytea                                   -- signs push messages. Made at the first start
);
INSERT INTO alert_settings DEFAULT VALUES;

CREATE TABLE alerts (                                       -- Owner: M12
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    kind        text NOT NULL CHECK (kind IN
                ('host_offline', 'server_down', 'host_cpu', 'host_memory', 'host_disk', 'server_cpu',
                 'backup_failed', 'backup_copy_failed', 'schedule_failed')),
    subject_id  uuid NOT NULL,                              -- host, instance or schedule. No foreign key: history outlives it
    cause       text NOT NULL DEFAULT '',                   -- job, backup or run that failed, so that the next failure is a new alert
    title       text NOT NULL,
    detail      text NOT NULL,
    link        text NOT NULL,                              -- page of the console, such as /hosts/<id>
    opened_at   timestamptz NOT NULL DEFAULT now(),
    resolved_at timestamptz,
    CHECK (resolved_at >= opened_at)
);
CREATE UNIQUE INDEX alerts_one_open_idx ON alerts (kind, subject_id) WHERE resolved_at IS NULL;
CREATE INDEX alerts_opened_idx ON alerts (opened_at DESC);

CREATE TABLE alert_channels (                               -- Owner: M12
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    type         text NOT NULL CHECK (type IN ('push', 'discord')),
    user_id      uuid REFERENCES users (id) ON DELETE CASCADE,      -- whose phone or browser it is
    name         text NOT NULL,
    address_enc  bytea NOT NULL,                            -- webhook address, or what the browser gave for push
    address_hash bytea NOT NULL UNIQUE,                     -- SHA-256 of the address
    categories   text[] NOT NULL CHECK (categories <@ ARRAY['offline', 'performance', 'failure']),
    created_at   timestamptz NOT NULL DEFAULT now(),
    last_sent_at timestamptz,
    error        text,                                      -- why the last try did not work
    CHECK ((type = 'push') = (user_id IS NOT NULL))
);
CREATE INDEX alert_channels_user_idx ON alert_channels (user_id);

-- What still has to be sent, in order for each channel. Deleted once sent.
CREATE TABLE alert_messages (                               -- Owner: M12
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    channel_id  uuid NOT NULL REFERENCES alert_channels (id) ON DELETE CASCADE,
    content     jsonb NOT NULL,
    tries       integer NOT NULL DEFAULT 0,
    retry_at    timestamptz NOT NULL DEFAULT now(),
    created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX alert_messages_channel_idx ON alert_messages (channel_id, id);

COMMIT;
