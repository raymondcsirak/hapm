ALTER TABLE servers ADD COLUMN state TEXT NOT NULL DEFAULT 'active';
ALTER TABLE backends ADD COLUMN sticky INTEGER NOT NULL DEFAULT 0;
ALTER TABLE backends ADD COLUMN check_path TEXT NOT NULL DEFAULT '';

CREATE TABLE services (
    id             INTEGER PRIMARY KEY AUTOINCREMENT,
    enabled        INTEGER NOT NULL,
    name           TEXT NOT NULL,
    port           INTEGER NOT NULL, -- 0 if it has domains
    domains        TEXT NOT NULL,    -- JSON
    backend_id     INTEGER NOT NULL REFERENCES backends (id),
    proxy_protocol INTEGER NOT NULL
) STRICT;
