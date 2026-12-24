-- How far the hub has stored each stream of each container's log: an agent resumes there, and a line sent twice is
-- recognised. Per stream: the runtime delivers stdout and stderr out of timestamp order relative to each other.
CREATE TABLE log_cursor (
    host_id      INTEGER NOT NULL REFERENCES host(id) ON DELETE CASCADE,
    container_id TEXT NOT NULL,
    stream       TEXT NOT NULL CHECK (stream IN ('stdout', 'stderr')),
    ts           INTEGER NOT NULL,  -- unix NANOseconds: the runtime's timestamp of the last stored line
    n            INTEGER NOT NULL,  -- its running number among the stream's lines with exactly that timestamp
    updated_at   INTEGER NOT NULL,  -- unix seconds: when the hub last stored a line of this stream
    PRIMARY KEY (host_id, container_id, stream)
) STRICT, WITHOUT ROWID;

-- For pruning the cursors of containers long gone.
CREATE INDEX log_cursor_updated ON log_cursor (updated_at);
