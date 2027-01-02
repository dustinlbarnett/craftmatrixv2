-- Roles on single servers, which add to the role that counts for all of them.

BEGIN;

ALTER TABLE users DROP CONSTRAINT users_role_check,
    ADD CONSTRAINT users_role_check CHECK (role IN ('limited', 'viewer', 'operator', 'admin'));

CREATE TABLE server_access (                                -- Owner: M1
    user_id     uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    instance_id uuid NOT NULL REFERENCES instances (id) ON DELETE CASCADE,
    role        text NOT NULL CHECK (role IN ('viewer', 'operator', 'admin')),
    PRIMARY KEY (user_id, instance_id)
);
CREATE INDEX server_access_instance_idx ON server_access (instance_id);

COMMIT;
