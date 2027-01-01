-- The things that a run is about, and what is different after it, as JSON arrays. The pages of these
-- things find the run with the first, and the second says what it changes.
ALTER TABLE runs ADD COLUMN about TEXT NOT NULL DEFAULT '[]';
ALTER TABLE runs ADD COLUMN differences TEXT NOT NULL DEFAULT '[]';
