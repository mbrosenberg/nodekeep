-- Runs now name what they work on and which commit they used. The user who
-- started a run is called its actor, as in the audit log.
ALTER TABLE runs RENAME COLUMN initiator TO actor;
ALTER TABLE runs ADD COLUMN target TEXT NOT NULL DEFAULT '';
ALTER TABLE runs ADD COLUMN commit_sha TEXT NOT NULL DEFAULT '';
-- ID under which nodekeep-agent performs the run. It lets the server find the
-- run again after a restart.
ALTER TABLE runs ADD COLUMN agent_run_id TEXT NOT NULL DEFAULT '';

CREATE TABLE run_logs (
    run_id    INTEGER NOT NULL REFERENCES runs (id) ON DELETE CASCADE,
    sequence  INTEGER NOT NULL,
    logged_at INTEGER NOT NULL,
    level     TEXT NOT NULL CHECK (level IN ('info', 'warn', 'error')),
    message   TEXT NOT NULL,
    PRIMARY KEY (run_id, sequence)
) STRICT, WITHOUT ROWID;
