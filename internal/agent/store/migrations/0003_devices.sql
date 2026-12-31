-- The browsers with which people have signed in.
CREATE TABLE devices (
    id       TEXT PRIMARY KEY,
    subject  TEXT NOT NULL REFERENCES users (subject),
    -- SHA-256 of the token in the cookie by which Nodekeep recognizes the browser. One that was
    -- signed in before this table existed has the hash of its session here until it signs in again.
    token    TEXT NOT NULL,
    browser  TEXT NOT NULL,    -- such as "Firefox on Windows"
    address  TEXT NOT NULL,    -- that of the last sign-in
    origin   TEXT NOT NULL,    -- from where that was: "home", "vpn", "internet", "tunnel", or ''
    known    INTEGER NOT NULL CHECK (known IN (0, 1)),
    first_at INTEGER NOT NULL, -- 0 if nobody knows
    last_at  INTEGER NOT NULL
) STRICT;

CREATE UNIQUE INDEX devices_by_token ON devices (subject, token);

-- The sessions at the identity provider with which a device has signed in.
CREATE TABLE provider_sessions (
    device TEXT NOT NULL REFERENCES devices (id) ON DELETE CASCADE,
    id     TEXT NOT NULL, -- '' for one that nobody knows
    at     INTEGER NOT NULL,
    PRIMARY KEY (device, id)
) STRICT;

-- The first sign-ins of devices that nobody had seen before. They stay here for the message to the
-- user, whatever happens to the device. An ID is never used again.
CREATE TABLE strangers (
    id      INTEGER PRIMARY KEY AUTOINCREMENT,
    subject TEXT NOT NULL REFERENCES users (subject),
    browser TEXT NOT NULL,
    origin  TEXT NOT NULL,
    at      INTEGER NOT NULL
) STRICT;

-- The domain at which somebody has signed in the last time since Nodekeep recognizes devices.
ALTER TABLE users ADD COLUMN device_domain TEXT NOT NULL DEFAULT '';
ALTER TABLE sessions ADD COLUMN device TEXT NOT NULL DEFAULT '';

-- Whoever is signed in already is no stranger. Nobody knows which sessions belong to the same
-- browser. A session for Nodekeep began 12 hours before its end, and one for an app 30 days.
UPDATE sessions SET device = lower(hex(randomblob(16)));
INSERT INTO devices SELECT device, subject, id, '', '', '', 1, 0, expires_at - CASE host WHEN '' THEN 12 ELSE 30 * 24 END * 3600000000 FROM sessions;
INSERT INTO provider_sessions SELECT device, '', expires_at FROM sessions;
