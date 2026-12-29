-- The last run of the host baseline. There is at most one. nodekeep-agent forgets
-- it when it restarts, which an apply can make necessary.
CREATE TABLE baseline_results (
    id           INTEGER PRIMARY KEY CHECK (id = 1),
    agent_run_id TEXT NOT NULL,
    finished_at  INTEGER NOT NULL,
    status       TEXT NOT NULL CHECK (status IN ('succeeded', 'failed')),
    message      TEXT NOT NULL,
    -- When the controls below were examined, and when the baseline was applied
    -- successfully. Both can be earlier than the last run.
    checked_at   INTEGER,
    applied_at   INTEGER
) STRICT;

CREATE TABLE baseline_controls (
    result_id  INTEGER NOT NULL REFERENCES baseline_results (id) ON DELETE CASCADE,
    control_id TEXT NOT NULL,
    status     TEXT NOT NULL CHECK (status IN ('pass', 'drifted', 'failed', 'unknown')),
    summary    TEXT NOT NULL,
    PRIMARY KEY (result_id, control_id)
) STRICT, WITHOUT ROWID;
