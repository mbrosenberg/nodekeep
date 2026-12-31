-- The things that a run is about, as a JSON array, so that their pages find it.
ALTER TABLE runs ADD COLUMN about TEXT NOT NULL DEFAULT '[]';
