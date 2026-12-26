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
