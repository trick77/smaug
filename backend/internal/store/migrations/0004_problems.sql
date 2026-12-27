-- What the owner made of a pattern, see Pattern.State: beside muted_at at most one of known_at and done_at is set.

ALTER TABLE pattern ADD COLUMN known_at INTEGER;    -- unix seconds; seen, goes on
ALTER TABLE pattern ADD COLUMN done_at INTEGER;     -- unix seconds; taken for fixed
ALTER TABLE pattern ADD COLUMN returned_at INTEGER; -- unix seconds; logged again after done_at, NULL = not

-- Else everything ever logged would be a new problem. What is still to be announced stays one.
UPDATE pattern SET known_at = unixepoch()
WHERE muted_at IS NULL AND NOT (silent = 0 AND notified_at IS NULL AND level IN ('warn', 'error'));
