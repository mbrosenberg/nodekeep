-- Results of vulnerability scans, backups, and restore tests. nodekeep-agent
-- forgets them when it restarts. agent_run_id is the ID under which it performed
-- the run. The run itself may be removed from the history earlier.
CREATE TABLE security_scans (
    id                  INTEGER PRIMARY KEY,
    agent_run_id        TEXT NOT NULL UNIQUE,
    finished_at         INTEGER NOT NULL,
    target_count        INTEGER NOT NULL,
    failed_target_count INTEGER NOT NULL,
    critical            INTEGER NOT NULL,
    high                INTEGER NOT NULL,
    medium              INTEGER NOT NULL,
    low                 INTEGER NOT NULL,
    unknown             INTEGER NOT NULL
) STRICT;

-- Findings of the latest scan.
CREATE TABLE vulnerabilities (
    scan_id           INTEGER NOT NULL REFERENCES security_scans (id) ON DELETE CASCADE,
    position          INTEGER NOT NULL,
    vulnerability_id  TEXT NOT NULL,
    package           TEXT NOT NULL,
    installed_version TEXT NOT NULL,
    fixed_version     TEXT NOT NULL,
    severity          TEXT NOT NULL CHECK (severity IN ('critical', 'high', 'medium', 'low', 'unknown')),
    target            TEXT NOT NULL,
    title             TEXT NOT NULL,
    PRIMARY KEY (scan_id, position)
) STRICT, WITHOUT ROWID;

CREATE TABLE backup_results (
    id                  INTEGER PRIMARY KEY,
    agent_run_id        TEXT NOT NULL UNIQUE,
    kind                TEXT NOT NULL CHECK (kind IN ('backup', 'restore_test')),
    finished_at         INTEGER NOT NULL,
    status              TEXT NOT NULL CHECK (status IN ('succeeded', 'failed')),
    snapshot_id         TEXT NOT NULL,
    verified_file_count INTEGER NOT NULL DEFAULT 0,
    duration_ms         INTEGER NOT NULL DEFAULT 0,
    message             TEXT NOT NULL
) STRICT;
CREATE INDEX backup_results_by_kind ON backup_results (kind, finished_at);

-- The latest search for updates of the operating system. There is at most one.
CREATE TABLE update_checks (
    id              INTEGER PRIMARY KEY CHECK (id = 1),
    checked_at      INTEGER NOT NULL,
    held_back_count INTEGER NOT NULL,
    reboot_required INTEGER NOT NULL CHECK (reboot_required IN (0, 1))
) STRICT;

CREATE TABLE pending_updates (
    check_id          INTEGER NOT NULL REFERENCES update_checks (id) ON DELETE CASCADE,
    position          INTEGER NOT NULL,
    package           TEXT NOT NULL,
    current_version   TEXT NOT NULL,
    candidate_version TEXT NOT NULL,
    security          INTEGER NOT NULL CHECK (security IN (0, 1)),
    origin            TEXT NOT NULL,
    PRIMARY KEY (check_id, position)
) STRICT, WITHOUT ROWID;
