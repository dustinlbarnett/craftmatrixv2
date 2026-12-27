-- Browsers that a person trusts, which skip the code at sign-in for 30 days.

BEGIN;

CREATE TABLE trusted_devices (                              -- Owner: M1
    token_hash  bytea PRIMARY KEY,                          -- SHA-256 of the cookie value
    user_id     uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    created_at  timestamptz NOT NULL DEFAULT now(),
    expires_at  timestamptz NOT NULL,
    CHECK (expires_at <= created_at + interval '720 hours') -- 30 days, whatever the clocks do in between
);
CREATE INDEX trusted_devices_user_idx ON trusted_devices (user_id);
CREATE INDEX trusted_devices_expires_idx ON trusted_devices (expires_at);

COMMIT;
