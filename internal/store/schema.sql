CREATE TABLE backends (
    id      INTEGER PRIMARY KEY AUTOINCREMENT,
    name    TEXT NOT NULL UNIQUE,
    balance TEXT NOT NULL
) STRICT;

CREATE TABLE servers (
    backend_id INTEGER NOT NULL REFERENCES backends (id) ON DELETE CASCADE,
    position   INTEGER NOT NULL,
    address    TEXT NOT NULL,
    port       INTEGER NOT NULL,
    weight     INTEGER NOT NULL,
    PRIMARY KEY (backend_id, position)
) STRICT;

CREATE TABLE proxy_hosts (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    enabled    INTEGER NOT NULL,
    backend_id INTEGER NOT NULL REFERENCES backends (id)
) STRICT;

-- The primary key keeps two hosts from claiming the same name.
CREATE TABLE domains (
    name     TEXT PRIMARY KEY,
    host_id  INTEGER NOT NULL REFERENCES proxy_hosts (id) ON DELETE CASCADE,
    position INTEGER NOT NULL
) STRICT;

CREATE TABLE users (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    username      TEXT NOT NULL UNIQUE,
    password_hash TEXT NOT NULL
) STRICT;

CREATE TABLE sessions (
    token_hash BLOB PRIMARY KEY, -- SHA-256, so a leaked database has no usable sessions
    user_id    INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    expires_at INTEGER NOT NULL
) STRICT;

CREATE TABLE applies (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    created_at INTEGER NOT NULL,
    username   TEXT NOT NULL,
    action     TEXT NOT NULL,
    error      TEXT NOT NULL, -- empty on success
    state      TEXT           -- JSON snapshot after the change, NULL on failure
) STRICT;
