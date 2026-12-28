ALTER TABLE backends ADD COLUMN advanced TEXT NOT NULL DEFAULT '';

CREATE TABLE access_lists (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    name          TEXT NOT NULL UNIQUE,
    rules         TEXT NOT NULL, -- JSON
    users         TEXT NOT NULL, -- JSON, with password hashes
    skip_password INTEGER NOT NULL
) STRICT;

ALTER TABLE services ADD COLUMN access_list_id INTEGER REFERENCES access_lists (id);

-- SQLite cannot make backend_id optional in place. Both tables are copied, since
-- dropping proxy_hosts would delete its domains.
CREATE TABLE new_hosts (
    id             INTEGER PRIMARY KEY AUTOINCREMENT,
    enabled        INTEGER NOT NULL,
    backend_id     INTEGER REFERENCES backends (id), -- NULL with a redirect
    certificate_id INTEGER REFERENCES certificates (id),
    force_https    INTEGER NOT NULL,
    hsts           INTEGER NOT NULL,
    access_list_id INTEGER REFERENCES access_lists (id),
    redirect       TEXT -- JSON
) STRICT;
INSERT INTO new_hosts SELECT id, enabled, backend_id, certificate_id, force_https, hsts, NULL, NULL FROM proxy_hosts;
-- Keep counting where the old table stopped, even if its last hosts are gone.
DELETE FROM sqlite_sequence WHERE name = 'new_hosts';
INSERT INTO sqlite_sequence SELECT 'new_hosts', seq FROM sqlite_sequence WHERE name = 'proxy_hosts';

CREATE TABLE new_domains (
    name     TEXT PRIMARY KEY,
    host_id  INTEGER NOT NULL REFERENCES new_hosts (id) ON DELETE CASCADE,
    position INTEGER NOT NULL
) STRICT;
INSERT INTO new_domains SELECT name, host_id, position FROM domains;

DROP TABLE domains;
DROP TABLE proxy_hosts;
ALTER TABLE new_hosts RENAME TO proxy_hosts;
ALTER TABLE new_domains RENAME TO domains;
