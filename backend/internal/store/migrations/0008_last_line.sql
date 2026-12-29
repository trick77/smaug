-- Unix seconds: the newest line's own time, never after the hub's clock at its arrival. When a pattern's lines came
-- before this is not known: each counts as just logged.

ALTER TABLE pattern ADD COLUMN last_line_at INTEGER NOT NULL DEFAULT 0;
UPDATE pattern SET last_line_at = unixepoch();
