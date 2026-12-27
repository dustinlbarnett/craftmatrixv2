-- Data packs, and resource packs that servers offer to their players.

BEGIN;

-- Where a data pack came from. The folder on the host says which packs there
-- are, so a row without its file means nothing.
CREATE TABLE data_packs (                                   -- Owner: M9
    volume_id     uuid NOT NULL REFERENCES volumes (id) ON DELETE CASCADE,
    file_name     text NOT NULL CHECK (file_name ~ '^[A-Za-z0-9][A-Za-z0-9._+-]{0,120}\.zip$'),
    source        text NOT NULL CHECK (source IN ('modrinth', 'curseforge', 'manual')),
    project_id    text NOT NULL,                            -- the file name for manual
    version_id    text NOT NULL,                            -- the SHA-256 for manual
    project_name  text,                                     -- null for CurseForge, whose terms do not allow keeping it
    version_name  text,
    project_url   text,
    size_bytes    bigint NOT NULL CHECK (size_bytes > 0),   -- tells whether the file is still the same
    installed_by  uuid REFERENCES users (id) ON DELETE SET NULL,
    installed_at  timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (volume_id, file_name),
    UNIQUE (volume_id, source, project_id)
);

-- What is behind the address in the settings of a server. The choice itself is
-- in settings_revisions.
CREATE TABLE resource_packs (                               -- Owner: M9
    place         text PRIMARY KEY,                         -- the SHA-1 if hosted, otherwise the address
    hosted        boolean NOT NULL,                         -- the control plane has the file
    sha1          text NOT NULL CHECK (sha1 ~ '^[0-9a-f]{40}$'),
    file_name     text NOT NULL,
    source        text NOT NULL CHECK (source IN ('modrinth', 'curseforge', 'manual')),
    project_id    text NOT NULL,
    version_id    text NOT NULL,
    project_name  text,
    version_name  text,
    project_url   text,
    size_bytes    bigint NOT NULL CHECK (size_bytes > 0),
    last_used_at  timestamptz NOT NULL DEFAULT now(),       -- deleted 30 days after the last server stopped offering it
    CHECK (NOT hosted OR place = sha1)
);

COMMIT;
