-- Bans and a whitelist that cover every server. The files of each server stay
-- what the game reads, and the control plane brings them up to date.

BEGIN;

CREATE TABLE shared_players (                               -- Owner: M3
    list        text NOT NULL CHECK (list IN ('whitelist', 'ban')),
    name        text NOT NULL CHECK (name ~ '^[A-Za-z0-9_]{3,16}$'),
    reason      text,                                       -- of a ban
    added_by    text NOT NULL,                              -- user name
    changed_at  timestamptz NOT NULL,
    revision    bigint NOT NULL UNIQUE,                     -- goes up with every change to any entry
    removed     boolean NOT NULL DEFAULT false              -- stays, so that every server learns of it
);
CREATE UNIQUE INDEX shared_players_name_idx ON shared_players (list, lower(name));

-- How far the files of a server are. They are in its volume, so this stays
-- with the volume too. Without a row, the volume knows nothing yet.
CREATE TABLE shared_player_syncs (                          -- Owner: M3
    volume_id   uuid PRIMARY KEY REFERENCES volumes (id) ON DELETE CASCADE,
    revision    bigint NOT NULL,                            -- removals up to here have been made
    checked     boolean NOT NULL DEFAULT false,             -- all entries were there after the last start
    open        integer,                                    -- changes that were missing before the last job
    problem     text,
    tries       integer NOT NULL DEFAULT 0,
    retry_at    timestamptz                                 -- set after a problem
);

COMMIT;
