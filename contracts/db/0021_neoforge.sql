-- NeoForge servers, which run mods like those of Fabric and Forge.

BEGIN;

ALTER TABLE templates DROP CONSTRAINT templates_check;
ALTER TABLE templates ADD CONSTRAINT templates_check CHECK (
    (kind = 'server' AND software IN ('paper', 'fabric', 'forge', 'neoforge') AND minecraft_version IS NOT NULL)
    OR (kind = 'server' AND software = 'bedrock')
    OR (kind = 'proxy' AND software = 'velocity'));

-- The same mod as for Forge. PostgreSQL 16 cannot change how a column is made.
ALTER TABLE templates DROP COLUMN forwarding_mod;
ALTER TABLE templates ADD COLUMN forwarding_mod text GENERATED ALWAYS AS (
    CASE software WHEN 'fabric' THEN 'fabricproxy-lite'
                  WHEN 'forge' THEN 'proxy-compatible-forge'
                  WHEN 'neoforge' THEN 'proxy-compatible-forge' END) STORED;

COMMIT;
