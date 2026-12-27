-- Servers that were made from a modpack.

BEGIN;

-- The pack stays with the data, so it also survives removing the server.
CREATE TABLE volume_modpacks (                              -- Owner: M9
    volume_id       uuid PRIMARY KEY REFERENCES volumes (id) ON DELETE CASCADE,
    source          text NOT NULL CHECK (source IN ('modrinth', 'curseforge')),
    project_id      text NOT NULL,                          -- the source's own ids
    version_id      text NOT NULL,
    project_name    text,                                   -- not stored for CurseForge, whose terms
    version_name    text,                                   -- restrict saving API data
    project_url     text,
    loader_version  text NOT NULL,                          -- of Fabric or Forge. Every start installs exactly this one
    choices         jsonb NOT NULL DEFAULT '{}',            -- which mods to leave out or add, and uploaded files
    files_sha256    text CHECK (files_sha256 ~ '^[0-9a-f]{64}$'),   -- the pack's own files, once the host has everything
    installed_by    uuid REFERENCES users (id) ON DELETE SET NULL,
    installed_at    timestamptz NOT NULL DEFAULT now(),
    CHECK (source <> 'curseforge' OR num_nonnulls(project_name, version_name, project_url) = 0)
);

-- Its author chose the versions to work together, so updates are not offered.
ALTER TABLE volume_plugins ADD COLUMN from_modpack boolean NOT NULL DEFAULT false;

COMMIT;
