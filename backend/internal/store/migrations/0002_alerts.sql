-- What the notifications (internal/alert) have said and what they never will.

-- 1 = never announced: known before notifications were on, or muted before it was announced. So are all rows there are.
ALTER TABLE pattern ADD COLUMN silent INTEGER NOT NULL DEFAULT 1 CHECK (silent IN (0, 1));
ALTER TABLE pattern ADD COLUMN notified_at INTEGER;     -- unix seconds; NULL = not announced

ALTER TABLE host ADD COLUMN silent_notified_at INTEGER; -- when its silence was announced; NULL = not silent

-- One row, made at the first start with notifications on.
CREATE TABLE alert_state (
    id             INTEGER PRIMARY KEY CHECK (id = 1),
    learning_until INTEGER NOT NULL,  -- patterns that arrive before are silent
    reminded_at    INTEGER NOT NULL   -- when the last daily reminder was due; begins as learning_until
) STRICT;
