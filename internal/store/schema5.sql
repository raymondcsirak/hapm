-- What people did, apart from config changes, which are in applies.
CREATE TABLE activity (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    created_at INTEGER NOT NULL,
    username   TEXT NOT NULL,
    address    TEXT NOT NULL, -- of the client
    action     TEXT NOT NULL
) STRICT;
