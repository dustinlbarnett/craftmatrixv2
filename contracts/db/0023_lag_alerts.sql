-- An alert when the game of a Java server runs slowly.

BEGIN;

ALTER TABLE alert_settings
    ADD COLUMN min_tps integer NOT NULL DEFAULT 15 CHECK (min_tps BETWEEN 5 AND 18);    -- ticks per second, where 20 is full speed

ALTER TABLE alerts DROP CONSTRAINT alerts_kind_check,
    ADD CONSTRAINT alerts_kind_check CHECK (kind IN
                ('host_offline', 'server_down', 'host_cpu', 'host_memory', 'host_disk', 'server_cpu', 'server_lag',
                 'backup_failed', 'backup_copy_failed', 'schedule_failed'));

COMMIT;
