-- When the user last confirmed their identity for sensitive operations, or null
-- if they have not done so in this session.
ALTER TABLE sessions ADD COLUMN step_up_at INTEGER;
