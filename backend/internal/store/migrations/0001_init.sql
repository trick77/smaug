-- The hub's own state. Log lines live in VictoriaLogs, never here. Times are INTEGER unix seconds.

-- An enrolled host; its agent authenticates with a token stored only as its hash.
CREATE TABLE host (
    id            INTEGER PRIMARY KEY,
    name          TEXT NOT NULL UNIQUE,
    token_hash    BLOB NOT NULL UNIQUE,        -- SHA-256 of the agent token
    created_at    INTEGER NOT NULL,
    last_seen     INTEGER,                     -- last accepted hello; NULL = never
    agent_version TEXT NOT NULL DEFAULT '',
    reported_name TEXT NOT NULL DEFAULT '',    -- hostname the agent reports; display only, never identity
    containers    TEXT NOT NULL DEFAULT '[]',  -- JSON list of the running containers the agent saw last
    collect_error TEXT NOT NULL DEFAULT ''
) STRICT;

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

-- Read-only API tokens: a client without the session cookie (an agent on another machine) reads logs with one.
CREATE TABLE api_token (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,  -- never reused: a stale page must not revoke a newer token
    name         TEXT NOT NULL,
    token_hash   BLOB NOT NULL UNIQUE,               -- SHA-256 of the token
    prefix       TEXT NOT NULL,                      -- the token's start, to tell tokens apart in the list and the log
    created_at   INTEGER NOT NULL,
    expires_at   INTEGER,                            -- NULL = never
    last_used_at INTEGER                             -- to the minute; NULL = never
) STRICT;

-- A pattern is what log lines have in common once their variables are masked. Lines carry its id in the log store.
CREATE TABLE pattern (
    id         TEXT PRIMARY KEY,   -- 16 hex: hash of app, level, template, raw
    app        TEXT NOT NULL,
    level      TEXT NOT NULL,      -- '' = none
    template   TEXT NOT NULL,
    raw        INTEGER NOT NULL CHECK (raw IN (0, 1)),  -- 1 = from lines without the common format
    first_seen INTEGER NOT NULL,   -- unix seconds, the hub's clock when its first line arrived
    muted_at   INTEGER             -- unix seconds; NULL = not muted
) STRICT, WITHOUT ROWID;
