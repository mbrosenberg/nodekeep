-- Findings name the containers, the stack, and the part of the host that they
-- belong to. Findings of earlier scans belong to an image of an application, as
-- far as anyone knows.
ALTER TABLE vulnerabilities ADD COLUMN container_names TEXT NOT NULL DEFAULT '[]'; -- JSON array
ALTER TABLE vulnerabilities ADD COLUMN stack_name TEXT NOT NULL DEFAULT '';
ALTER TABLE vulnerabilities ADD COLUMN scope TEXT NOT NULL DEFAULT 'app' CHECK (scope IN ('host', 'platform', 'app'));

-- Targets of the latest scan: the images, and perhaps the host. A scan of some
-- of them keeps what is known about the others.
CREATE TABLE scanned_images (
    scan_id         INTEGER NOT NULL REFERENCES security_scans (id) ON DELETE CASCADE,
    position        INTEGER NOT NULL,
    image           TEXT NOT NULL,
    -- When the target was last scanned with success, if ever.
    scanned_at      INTEGER,
    container_names TEXT NOT NULL, -- JSON array
    stack_name      TEXT NOT NULL,
    scope           TEXT NOT NULL CHECK (scope IN ('host', 'platform', 'app')),
    critical        INTEGER NOT NULL,
    high            INTEGER NOT NULL,
    medium          INTEGER NOT NULL,
    low             INTEGER NOT NULL,
    unknown         INTEGER NOT NULL,
    failed          INTEGER NOT NULL CHECK (failed IN (0, 1)),
    PRIMARY KEY (scan_id, position)
) STRICT, WITHOUT ROWID;
