-- Schedules that start or stop servers, or send them a command.

BEGIN;

ALTER TABLE schedules DROP CONSTRAINT schedules_action_check,
    ADD CONSTRAINT schedules_action_check CHECK (action IN ('restart', 'backup', 'start', 'stop', 'command')),
    ADD COLUMN command text,                                 -- without a slash
    ADD CONSTRAINT schedules_command_only_for_commands CHECK ((action = 'command') = (command IS NOT NULL));

-- A command has no job, so its run says itself what went wrong.
ALTER TABLE schedule_runs DROP CONSTRAINT schedule_runs_outcome_check,
    ADD CONSTRAINT schedule_runs_outcome_check CHECK (outcome IN ('started', 'skipped', 'failed')),
    ADD COLUMN message text;

ALTER TABLE job_batches DROP CONSTRAINT job_batches_kind_check,
    ADD CONSTRAINT job_batches_kind_check CHECK (kind IN
                    ('group_restart', 'proxy_assignment', 'deploy_with_proxy', 'remove_with_proxy',
                     'group_backup', 'restore_backup', 'change_version', 'replace_world', 'bedrock_players',
                     'group_start', 'group_stop'));

COMMIT;
