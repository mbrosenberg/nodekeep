-- Whether a run has looked for something, and has found nothing new. The history folds such runs.
ALTER TABLE runs ADD COLUMN nothing_new INTEGER NOT NULL DEFAULT 0;
UPDATE runs SET nothing_new = 1 WHERE status = 'succeeded' AND (summary IN ('There is nothing newer.', 'No vulnerabilities.')
	OR (kind IN ('check_playbook', 'run_playbook') AND (summary LIKE '% would change nothing.' OR summary LIKE '% had nothing to change.')));

-- The history looks for the events of some days, and for everybody who stands in it. The events stay forever.
CREATE INDEX audit_events_by_time ON audit_events (occurred_at);
CREATE INDEX audit_events_by_actor ON audit_events (actor);
