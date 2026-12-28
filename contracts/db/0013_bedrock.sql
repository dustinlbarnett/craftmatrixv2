-- Bedrock servers, which run Mojang's own server software.

BEGIN;

-- A Bedrock template can leave the version open. The newest one at the time of
-- the deployment is then used, because players get theirs without asking.
ALTER TABLE templates DROP CONSTRAINT templates_check;
ALTER TABLE templates ADD CONSTRAINT templates_check CHECK (
    (kind = 'server' AND software IN ('paper', 'fabric', 'forge') AND minecraft_version IS NOT NULL)
    OR (kind = 'server' AND software = 'bedrock')
    OR (kind = 'proxy' AND software = 'velocity'));

-- An installation that is in use gets a first template. New ones get theirs
-- together with the others when the control plane starts.
WITH used AS (SELECT 1 WHERE EXISTS (SELECT FROM approved_images)),
image AS (
    INSERT INTO approved_images (reference, kind) SELECT 'docker.io/itzg/minecraft-bedrock-server:latest', 'server' FROM used
    ON CONFLICT (reference) DO UPDATE SET kind = approved_images.kind RETURNING id, kind)
INSERT INTO templates (name, kind, software, image_id, memory_mb)
SELECT 'Bedrock', 'server', 'bedrock', id, 2048 FROM image
WHERE kind = 'server' AND NOT EXISTS (SELECT FROM templates WHERE lower(name) = 'bedrock' AND archived_at IS NULL);

COMMIT;
