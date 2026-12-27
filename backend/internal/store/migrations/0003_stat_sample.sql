-- What the hub measured about itself (internal/meter), one row per 10 minutes.

CREATE TABLE stat_sample (
    time            INTEGER PRIMARY KEY,         -- the interval's start, unix seconds, a multiple of 600
    batches_ok      INTEGER NOT NULL DEFAULT 0,
    batches_refused INTEGER NOT NULL DEFAULT 0,
    lines           INTEGER NOT NULL DEFAULT 0,
    duplicates      INTEGER NOT NULL DEFAULT 0,
    ecs             INTEGER NOT NULL DEFAULT 0,
    raw             INTEGER NOT NULL DEFAULT 0,
    masked          INTEGER NOT NULL DEFAULT 0,
    notify_sent     INTEGER NOT NULL DEFAULT 0,
    notify_failed   INTEGER NOT NULL DEFAULT 0,
    delay_counts    TEXT NOT NULL,               -- JSON array of 17 integers, lines per delay bucket
    store_bytes     INTEGER                      -- the log store's size when the interval ended; NULL = not read
) STRICT;
