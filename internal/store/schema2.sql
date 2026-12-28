CREATE TABLE dns_credentials (
    id       INTEGER PRIMARY KEY AUTOINCREMENT,
    name     TEXT NOT NULL UNIQUE,
    provider TEXT NOT NULL,
    config   BLOB NOT NULL -- encrypted JSON
) STRICT;

CREATE TABLE certificates (
    id                INTEGER PRIMARY KEY AUTOINCREMENT,
    source            TEXT NOT NULL,
    domains           TEXT NOT NULL, -- JSON
    challenge         TEXT NOT NULL,
    dns_credential_id INTEGER REFERENCES dns_credentials (id),
    pem               BLOB,             -- encrypted chain and key, NULL until issued
    expires_at        INTEGER NOT NULL,
    error             TEXT NOT NULL,
    attempts          INTEGER NOT NULL,
    next_attempt      INTEGER NOT NULL
) STRICT;

CREATE TABLE acme_accounts (
    directory TEXT PRIMARY KEY,
    key       BLOB NOT NULL -- encrypted
) STRICT;

ALTER TABLE proxy_hosts ADD COLUMN certificate_id INTEGER REFERENCES certificates (id);
ALTER TABLE proxy_hosts ADD COLUMN force_https INTEGER NOT NULL DEFAULT 0;
ALTER TABLE proxy_hosts ADD COLUMN hsts INTEGER NOT NULL DEFAULT 0;
ALTER TABLE servers ADD COLUMN tls INTEGER NOT NULL DEFAULT 0;
ALTER TABLE servers ADD COLUMN tls_skip_verify INTEGER NOT NULL DEFAULT 0;
