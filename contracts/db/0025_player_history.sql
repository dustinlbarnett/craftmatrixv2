-- Who played on a server and when, read from its log.

BEGIN;

CREATE TABLE player_visits (                                -- Owner: M10
    instance_id uuid NOT NULL REFERENCES instances (id) ON DELETE CASCADE,
    name        text NOT NULL CHECK (name <> ''),
    joined_at   timestamptz NOT NULL,
    left_at     timestamptz,                                -- null: still playing, as far as the log was read
    PRIMARY KEY (instance_id, name, joined_at),
    CHECK (left_at >= joined_at)
);
CREATE INDEX player_visits_time_idx ON player_visits (instance_id, joined_at);
CREATE UNIQUE INDEX player_visits_open_key ON player_visits (instance_id, name) WHERE left_at IS NULL;

-- How far the log of each server was read.
CREATE TABLE player_history_reads (                         -- Owner: M10
    instance_id uuid PRIMARY KEY REFERENCES instances (id) ON DELETE CASCADE,
    since       timestamptz NOT NULL,                       -- nothing is known from before
    read_to     bigint NOT NULL,                            -- nanoseconds since 1970, because lines can be that close
    checked_at  timestamptz NOT NULL                        -- up to then, no line is missing
);

COMMIT;
