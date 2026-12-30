-- All times are Unix times in microseconds.
-- Everyone who is signed in, as the identity provider knows them.
CREATE TABLE users (
    subject      TEXT PRIMARY KEY,
    name         TEXT NOT NULL,
    username     TEXT NOT NULL,
    email        TEXT NOT NULL,
    groups       TEXT NOT NULL     -- JSON array
) STRICT;

CREATE TABLE sessions (
    id           TEXT PRIMARY KEY, -- SHA-256 of the token in the cookie
    subject      TEXT NOT NULL REFERENCES users (subject),
    host         TEXT NOT NULL,    -- address of the app that it is for, or '' for Nodekeep itself
    created_at   INTEGER NOT NULL,
    idle_at      INTEGER NOT NULL, -- ends then unless it is used
    expires_at   INTEGER NOT NULL
) STRICT;

CREATE TABLE runs (
    sequence    INTEGER PRIMARY KEY,
    id          TEXT NOT NULL UNIQUE,
    -- What was changed, as the contract names it, such as "show_secret".
    kind        TEXT NOT NULL DEFAULT '',
    -- What the change was about, such as the path of a secret.
    subject     TEXT NOT NULL DEFAULT '',
    title       TEXT NOT NULL,
    actor       TEXT NOT NULL,
    status      TEXT NOT NULL CHECK (status IN ('running', 'succeeded', 'failed', 'canceled')),
    started_at  INTEGER NOT NULL,
    finished_at INTEGER,
    summary     TEXT NOT NULL DEFAULT '',
    steps       TEXT NOT NULL,     -- JSON array
    -- The change that takes this run back, as JSON. Empty if nothing can.
    undo        TEXT NOT NULL DEFAULT '',
    undone_by   TEXT NOT NULL DEFAULT '',
    -- The change that repairs the node if the agent ends during this run, as JSON.
    recovery    TEXT NOT NULL DEFAULT '',
    -- The start of the node that a restart ends, after which the run goes on. Empty for a
    -- run that does not restart the node.
    boot        TEXT NOT NULL DEFAULT '',
    -- What to say if that restart does not happen.
    unchanged   TEXT NOT NULL DEFAULT '',
    -- The run that has started this one, if any did.
    parent      TEXT NOT NULL DEFAULT '',
    -- Name of the job whose run this is. Empty for all other runs.
    job         TEXT NOT NULL DEFAULT ''
) STRICT;

CREATE INDEX runs_of_jobs ON runs (job, sequence) WHERE job <> '';

CREATE TABLE run_lines (
    run_id    TEXT NOT NULL REFERENCES runs (id) ON DELETE CASCADE,
    sequence  INTEGER NOT NULL,
    logged_at INTEGER NOT NULL,
    level     TEXT NOT NULL CHECK (level IN ('info', 'warning', 'error')),
    text      TEXT NOT NULL,
    PRIMARY KEY (run_id, sequence)
) STRICT, WITHOUT ROWID;

CREATE TABLE audit_events (
    sequence    INTEGER PRIMARY KEY,
    occurred_at INTEGER NOT NULL,
    actor       TEXT NOT NULL,
    action      TEXT NOT NULL,
    target      TEXT NOT NULL,
    outcome     TEXT NOT NULL CHECK (outcome IN ('success', 'denied', 'failure')),
    detail      TEXT NOT NULL,
    run_id      TEXT NOT NULL,
    prev_hash   TEXT NOT NULL,
    hash        TEXT NOT NULL UNIQUE
) STRICT;

-- The hash chain makes changes evident. These triggers prevent accidental ones.
CREATE TRIGGER audit_events_no_update BEFORE UPDATE ON audit_events
BEGIN
    SELECT RAISE(ABORT, 'audit events are append-only');
END;
CREATE TRIGGER audit_events_no_delete BEFORE DELETE ON audit_events
BEGIN
    SELECT RAISE(ABORT, 'audit events are append-only');
END;

-- Texts that users edit, such as the compose.yaml of an application. Every version stays.
CREATE TABLE documents (
    kind       TEXT NOT NULL,
    name       TEXT NOT NULL,
    version    INTEGER NOT NULL,
    created_at INTEGER NOT NULL,
    actor      TEXT NOT NULL,
    content    TEXT NOT NULL,
    -- The document was removed in this version.
    removed    INTEGER NOT NULL CHECK (removed IN (0, 1)),
    PRIMARY KEY (kind, name, version)
) STRICT, WITHOUT ROWID;

-- What the node has found out, such as the vulnerabilities of an image. It could find it out
-- again.
CREATE TABLE facts (
    kind     TEXT NOT NULL,
    name     TEXT NOT NULL,
    found_at INTEGER NOT NULL,
    content  TEXT NOT NULL,
    PRIMARY KEY (kind, name)
) STRICT, WITHOUT ROWID;
