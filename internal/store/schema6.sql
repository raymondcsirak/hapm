CREATE TABLE apps (
    id   INTEGER PRIMARY KEY AUTOINCREMENT,
    name TEXT NOT NULL,
    icon TEXT NOT NULL
) STRICT;

-- Where the user dragged the blocks on an app's map. This is not a change to the
-- config, so it is not in the history. It outlives the app, for when its deletion
-- is undone.
CREATE TABLE layouts (
    app_id    INTEGER PRIMARY KEY,
    positions TEXT NOT NULL -- JSON
) STRICT;

ALTER TABLE backends ADD COLUMN app_id INTEGER REFERENCES apps (id);
ALTER TABLE proxy_hosts ADD COLUMN app_id INTEGER REFERENCES apps (id);

-- Copied, because SQLite cannot make backend_id optional in place.
CREATE TABLE new_services (
    id             INTEGER PRIMARY KEY AUTOINCREMENT,
    app_id         INTEGER REFERENCES apps (id),
    enabled        INTEGER NOT NULL,
    name           TEXT NOT NULL,
    port           INTEGER NOT NULL, -- 0 if it has domains
    domains        TEXT NOT NULL,    -- JSON
    backend_id     INTEGER REFERENCES backends (id), -- NULL while it is not connected
    proxy_protocol INTEGER NOT NULL,
    access_list_id INTEGER REFERENCES access_lists (id)
) STRICT;
INSERT INTO new_services SELECT id, NULL, enabled, name, port, domains, backend_id, proxy_protocol, access_list_id FROM services;
-- Keep counting where the old table stopped, even if its last services are gone.
DELETE FROM sqlite_sequence WHERE name = 'new_services';
INSERT INTO sqlite_sequence SELECT 'new_services', seq FROM sqlite_sequence WHERE name = 'services';
DROP TABLE services;
ALTER TABLE new_services RENAME TO services;

-- Everything that shares a backend becomes one app. A redirect has no backend, so
-- it gets its own.
INSERT INTO apps (id, name, icon) SELECT id, name, '' FROM backends;
INSERT INTO apps (id, name, icon)
    SELECT h.id + (SELECT coalesce(max(id), 0) FROM backends), substr(d.name, 1, 100), ''
    FROM proxy_hosts h JOIN domains d ON d.host_id = h.id AND d.position = 0
    WHERE h.backend_id IS NULL;
UPDATE backends SET app_id = id;
UPDATE services SET app_id = backend_id;
UPDATE proxy_hosts SET app_id = coalesce(backend_id, id + (SELECT coalesce(max(id), 0) FROM backends));

ALTER TABLE applies ADD COLUMN app_id INTEGER NOT NULL DEFAULT 0;  -- 0 if it is not about one app
ALTER TABLE applies ADD COLUMN undo_id INTEGER NOT NULL DEFAULT 0; -- the change that "undo" takes back after this one, or 0
ALTER TABLE applies ADD COLUMN undo_to INTEGER NOT NULL DEFAULT 0; -- the change before that one, or 0 if it was the first
