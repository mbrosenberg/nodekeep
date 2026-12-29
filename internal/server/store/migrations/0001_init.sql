CREATE TABLE sessions (
    id               TEXT PRIMARY KEY, -- SHA-256 of the cookie value
    subject          TEXT NOT NULL,
    display_name     TEXT NOT NULL,
    email            TEXT NOT NULL,
    groups           TEXT NOT NULL,    -- JSON array
    method           TEXT NOT NULL,
    passkey          INTEGER NOT NULL,
    authenticated_at INTEGER NOT NULL, -- Unix time in microseconds, like all times
    created_at       INTEGER NOT NULL,
    last_seen_at     INTEGER NOT NULL,
    expires_at       INTEGER NOT NULL
) STRICT;
CREATE INDEX sessions_expires_at ON sessions (expires_at);

CREATE TABLE runs (
    id          INTEGER PRIMARY KEY,
    kind        TEXT NOT NULL,
    title       TEXT NOT NULL,
    status      TEXT NOT NULL CHECK (status IN ('running', 'succeeded', 'failed', 'canceled')),
    initiator   TEXT NOT NULL,
    started_at  INTEGER NOT NULL,
    finished_at INTEGER,
    summary     TEXT NOT NULL
) STRICT;
CREATE INDEX runs_started_at ON runs (started_at);

CREATE TABLE audit_events (
    sequence    INTEGER PRIMARY KEY,
    occurred_at INTEGER NOT NULL,
    actor       TEXT NOT NULL,
    action      TEXT NOT NULL,
    target      TEXT NOT NULL,
    outcome     TEXT NOT NULL CHECK (outcome IN ('success', 'denied', 'failure')),
    detail      TEXT NOT NULL,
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
