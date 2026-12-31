-- The browsers with which people have signed in.
CREATE TABLE devices (
    id       TEXT PRIMARY KEY,
    subject  TEXT NOT NULL REFERENCES users (subject),
    -- SHA-256 of the token in the cookie by which Nodekeep recognizes the browser. Empty until a
    -- browser that was signed in before this table existed signs in again.
    token    TEXT NOT NULL,
    browser  TEXT NOT NULL,    -- such as "Firefox on Windows"
    address  TEXT NOT NULL,    -- that of the last sign-in
    origin   TEXT NOT NULL,    -- from where that was: "home", "vpn", "internet", "tunnel", or ''
    provider TEXT NOT NULL,    -- the session at the identity provider that it began with
    known    INTEGER NOT NULL CHECK (known IN (0, 1)),
    first_at INTEGER NOT NULL, -- 0 if nobody knows
    last_at  INTEGER NOT NULL
) STRICT;

CREATE UNIQUE INDEX devices_by_token ON devices (subject, token) WHERE token <> '';

ALTER TABLE sessions ADD COLUMN device TEXT NOT NULL DEFAULT '';

-- Whoever is signed in already is no stranger. Nobody knows which sessions belong to the same
-- browser, but one has at most one session at each address.
CREATE TEMP TABLE placed AS
SELECT id, subject, 'before-' || row_number() OVER (PARTITION BY subject, host ORDER BY idle_at DESC, id) || '-' || subject AS device FROM sessions;
INSERT INTO devices SELECT DISTINCT device, subject, '', '', '', '', '', 1, 0, 0 FROM placed;
UPDATE sessions SET device = (SELECT device FROM placed WHERE placed.id = sessions.id);
DROP TABLE placed;
