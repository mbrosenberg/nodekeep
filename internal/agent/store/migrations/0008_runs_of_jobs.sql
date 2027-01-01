-- The lists of jobs show when each of them has started in the last day.
CREATE INDEX runs_of_jobs_by_time ON runs (started_at) WHERE job <> '';
