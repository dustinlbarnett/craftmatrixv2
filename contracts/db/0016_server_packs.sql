-- Servers from an uploaded server pack.

BEGIN;

-- For an upload, project_id is the name of the file and version_id the id of
-- the upload. loader_version is empty if the pack does not say it, and then
-- every start installs the newest.
ALTER TABLE volume_modpacks DROP CONSTRAINT volume_modpacks_source_check,
    ADD CONSTRAINT volume_modpacks_source_check CHECK (source IN ('modrinth', 'curseforge', 'upload'));

COMMIT;
