-- The performance history shows how fast the game of a Java server runs.

BEGIN;

-- Ticks per second, where 20 is full speed. Null while it is not known.
ALTER TABLE metric_samples
    ADD COLUMN tps_avg real,
    ADD COLUMN tps_low real,                                -- the lowest measurement in the minute
    ADD CHECK (tps_low >= 0 AND tps_avg >= tps_low AND tps_avg <= 20),
    ADD CHECK ((tps_avg IS NULL) = (tps_low IS NULL));

COMMIT;
