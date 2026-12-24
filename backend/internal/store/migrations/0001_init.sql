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
