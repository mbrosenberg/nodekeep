-- Why containers did not start during a run, with the last lines that they have written. They go
-- together with the run.
CREATE TABLE crashes (
    run_id       TEXT NOT NULL REFERENCES runs (id) ON DELETE CASCADE,
    sequence     INTEGER NOT NULL,
    container_id TEXT NOT NULL,
    container    TEXT NOT NULL,
    workload     TEXT NOT NULL,
    service      TEXT NOT NULL,
    started_at   INTEGER NOT NULL,
    restarts     INTEGER NOT NULL,
    reason       TEXT NOT NULL,
    hint         TEXT NOT NULL,
    missing      TEXT NOT NULL,
    lines        TEXT NOT NULL,
    PRIMARY KEY (run_id, sequence)
) STRICT;

CREATE INDEX crashes_of_containers ON crashes (container_id);
