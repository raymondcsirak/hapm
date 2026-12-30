# Architecture

## Overview

One image holds two long-running processes. Traffic never passes through the app.

```
                     ┌──────────────── hapm container ────────────────┐
 :80, :443, TCP ───► │  haproxy (master + worker) ───────────────────────► upstreams
                     │     ▲ master socket: reload                    │
                     │     ▲ stats socket: live state                 │
 :81 (admin UI) ───► │  hapm (API, embedded UI, renderer, ACME)       │
                     │     │                                          │
                     │     ▼                                          │
                     │  /data: SQLite, certificates, generations      │
                     └────────────────────────────────────────────────┘
```

- **s6-overlay** supervises both processes, so either can restart without the other.
- **haproxy** runs in master-worker mode and reads `/data/haproxy/current/haproxy.cfg`.
- **hapm** is a single Go binary that serves the API and the UI. It also answers HTTP-01 and TLS-ALPN-01 challenges, on Unix sockets. With host networking, an internal TCP port could clash with another service.
- Both run as the `haproxy` user. Only s6 and the start-up script, which fixes ownership of `/data`, run as root.
- Sockets live in `/run/hapm`, are mode `600`, and are never published.

### Startup

1. `hapm init` runs once. If `/data/haproxy/current` is missing, it writes a seed config that answers everything with a 404.
2. HAProxy starts from `current`. It does not wait for the app.
3. The app starts, renders the database state and applies it if it differs from `current`.

## Networking

HAPM is meant to run with **host networking** (`network_mode: host`). New TCP services then need no change to the container, and HAProxy sees the real client addresses. Published ports on a Docker network work too.

| | Host networking | Published ports |
|---|---|---|
| New TCP port | Works at once | Needs a change to the container |
| Address of another container | A port it publishes, such as `127.0.0.1:8080` | Its name, on a shared network |
| Admin port | `HAPM_ADMIN_ADDR` decides who can reach it | The published address decides |
| Host firewall | Applies, so open ports 80 and 443 | Docker's own rules bypass most firewalls |

- **Low ports:** both programs run as non-root, and the host does not let such users open ports below 1024. The binaries therefore carry the `cap_net_bind_service` file capability. If you drop capabilities, keep `NET_BIND_SERVICE`, or they will not start. `no-new-privileges` disables file capabilities, so it only works with published ports.
- **Container names** do not resolve with host networking. The status then shows the server as `unresolved`.
- **IPv6** is used if the machine has it. HAPM checks at each start, because HAProxy does not start if it cannot open an IPv6 port.
- **`HAPM_ADMIN_ADDR`** is the address of the admin port, `:81` by default. The compose file sets `127.0.0.1:81`.

## Files

`/data` is the only volume and holds everything that must survive. Replacing the container keeps hosts, users, sessions and history. Database upgrades run at start, and an older HAPM refuses a database that a newer one has changed.

```
/data
├── hapm.db                  SQLite, source of truth
├── secret.key               encrypts the secrets in the database
└── haproxy
    ├── current -> generations/42
    └── generations/42
        ├── haproxy.cfg
        ├── ports.json       ports in use, so preflight can skip them
        ├── certs.list       crt-list
        ├── certs/<id>.pem   chain + key, mode 600, for the certificates in use
        └── maps/*.map       domain -> host -> backend, and the HTTPS settings per host
```

Each generation is self-contained, including its certificates: `default-path config` makes its paths relative to its own directory. Domains live in map files, so routing stays readable and does not become a long list of ACLs.

## Apply pipeline

Every config change takes this path, one at a time behind a mutex.

| Step | Action | On failure |
|---|---|---|
| 1. Validate | Check the change in a database transaction: types, duplicate domains, port conflicts | Roll back, show field errors |
| 2. Render | Write a new generation directory from the full state | Roll back, delete directory |
| 3. Check | Run `haproxy -c` on it | Roll back, show HAProxy's message |
| 4. Preflight | Bind and release every **newly added** port | Roll back, name the port |
| 5. Switch | Atomically repoint `current` | Roll back |
| 6. Reload | Send `reload` to the master socket and read `Success=` | Repoint `current` to the previous generation, roll back |
| 7. Commit | Commit the transaction, record history | Repoint, reload the previous generation |

Step 4 is there because `haproxy -c` does not notice a busy port, and a reload that fails on a busy port refuses all new connections for about two seconds. See [HAProxy behaviour](haproxy-behaviour.md). It also misses maps that point to missing backends. Validation refuses a host whose backend does not exist, and a test checks the rendered map. A small race remains if another process takes the port between steps 4 and 6.

After the reload, HAPM checks that the old workers are stopping. If the system blocks the signal for that, HAPM closes their ports through the master socket, so that no visitor gets the old config, and ends each one when its last connection is done. A closed port stays in use until then, so a change that needs it back ends the old worker at once, open connections included. If that fails too, the change stays saved and the UI shows a warning.

If the app crashes between steps 6 and 7, HAProxy runs a config the database does not have. The startup comparison corrects that by reapplying the database state.

**Rollback** and **undo** restore a stored snapshot of the configuration into the database and send it through the same pipeline. Each entry of the history knows which change undo takes back after it (`undo_id`) and where that leads (`undo_to`), so undoing several times walks back one change at a time. It does not point `current` at an old directory, because the database and HAProxy would then disagree. Certificates are not part of a snapshot, so going back never brings back an old key.

Drain and maintenance take the same path. HAProxy could change them through its socket, but would forget them on the next reload.

## Traffic routing

HAPM opens `:443` once a host has a certificate, a TCP service has domains, or a certificate uses the TLS-ALPN-01 challenge. It is one TCP frontend. If a TCP service has domains, it reads the SNI, then either passes the raw connection to a passthrough backend or hands it to the TLS frontend over a Unix socket with PROXY protocol v2. That lets passthrough and terminated hosts share a port while keeping the client's address. The [reference config](reference/haproxy.cfg) shows it in full.

An exact domain goes before a wildcard, whether it is passed on or served.

Lookup order for HTTP is exact domain, then a one-level wildcard, then the default 404.

A client that asks `:443` for a name without a certificate gets a TLS error, not someone else's certificate. A host that has a certificate which also covers other hosts does not turn HTTPS on for those.

## Access lists and redirects

An access list has address rules, users, or both. The first rule that has the visitor's address decides, and with an "allow" rule everyone else is refused. Whoever gets past the rules needs a password if there are users. Optionally, allowed addresses skip the password and all others get in with one. HAProxy removes the password before the request goes to a server. TCP services can use lists without users.

A host sends visitors to a backend or redirects them. Forcing HTTPS comes first, so nobody types a password on a plain HTTP page of a host that has HTTPS, then the access list, then the redirect. Let's Encrypt's challenges for domains that HAPM manages skip all three.

Access lists are not part of a snapshot, like certificates, so going back never brings back an old password.

## TCP services

A TCP service links a port, or domains on `:443`, to a backend. HAProxy renders a second backend for it in TCP mode, `tcp_<id>`, because the one for hosts looks inside HTTP. Of the backend's settings, a service uses the servers, their weights and states, and the load balancing. It ignores HTTPS to servers, sticky cookies and the health check path, because it passes bytes on as they are.

## Traffic and metrics

HAPM reads HAProxy's counters every 10 seconds and keeps the last hour in memory: requests, errors and bytes per host, TCP service and backend, and the response time per backend. Hosts that share a backend also share its counters, so each request is also counted in a small table by host (`st_hosts`).

`/status` has the counters as they are now, also per server. A client that asks twice can work out what happened in between. They start at zero with every reload, and `worker` tells which HAProxy process did the counting.

`/metrics` on the admin port has HAProxy's own metrics for Prometheus, plus `hapm_proxy_info`, which gives `be_1` its name, and `hapm_certificate_expiry_timestamp_seconds`. It is off until you set `HAPM_METRICS_TOKEN`:

```yaml
scrape_configs:
  - job_name: hapm
    authorization: { credentials: the-token }
    static_configs: [{ targets: ["192.168.1.2:81"] }]
```

## Certificates

One worker in the app gets and renews certificates, one at a time.

1. A new automatic certificate is saved first, without its contents. The host that uses it stays plain HTTP until it arrives.
2. The worker asks Let's Encrypt for it. After a failure it waits 15 minutes, then 1 hour, then 6 hours between attempts, which stays below Let's Encrypt's limits. A user can skip the wait.
3. It installs the certificate through the apply pipeline, like any other change.
4. It renews when a third of the lifetime is left, if an enabled host still uses the certificate.

| Setting | Meaning |
|---|---|
| `HAPM_ACME_DIRECTORY` | Another ACME authority. The default is Let's Encrypt |
| `HAPM_DNS_SERVERS` | Servers to ask whether a DNS record is visible, such as `1.1.1.1`. Needed if your network has its own version of the domain, or blocks DNS to other servers |

A certificate uses one of three challenges:

| Challenge | How HAPM answers |
|---|---|
| HTTP-01 | HAProxy sends requests for `/.well-known/acme-challenge/` on `:80` to the app |
| TLS-ALPN-01 | HAProxy sends connections on `:443` that offer the protocol `acme-tls/1` to the app, which answers with a self-signed certificate that holds the proof |
| DNS-01 | The app adds a TXT record through Cloudflare's API, and removes it afterwards |

HAProxy intercepts HTTP-01 and TLS-ALPN-01 only for domains whose certificates use that challenge. Other hosts and passed-on domains receive theirs, so an upstream can run its own ACME client.

On a Docker network, servers can be container names. HAProxy starts even if a name does not resolve, looks it up again later, and keeps the last known address when a lookup fails.

## Data model

| Table | Key fields |
|---|---|
| `apps` | name, icon |
| `layouts` | app, positions of moved blocks on its map. Not part of the config, so it has no history |
| `proxy_hosts` | app, enabled, backend or redirect or neither, certificate (optional), force_https, hsts, access list |
| `domains` | name (unique across all hosts), host |
| `backends` | app, name, balance, check_path, sticky, advanced |
| `servers` | backend, position, address, port, weight, tls, tls_skip_verify, state |
| `services` | app, name, enabled, backend, port or domains, proxy_protocol |
| `certificates` | source (`acme` or `custom`), domains, challenge, dns_credential, encrypted chain and key, expires_at, error, next_attempt |
| `acme_accounts` | authority, encrypted key |
| `dns_credentials` | name, encrypted Cloudflare token |
| `access_lists` | name, allow and deny rules, users with password hashes, skip_password |
| `users`, `sessions` | password hash; every user can do everything |
| `applies` | action, error, state snapshot, user, time, app, undo_id, undo_to |
| `activity` | user, client address, action, time; the last 1000 logins and other actions that are not in `applies` |

[schema.sql](../internal/store/schema.sql) and the numbered files after it have the part that exists. The other fields and tables arrive with their milestones.

**Everything belongs to an app.** Hosts, TCP services and backends are in one app each, and link only within it. If a request does not name one, a new object joins the app of its backend or gets its own. Before apps existed, databases had only hosts, services and backends. The upgrade turns each backend, with everything linked to it, into an app, and each redirect into one of its own. Snapshots from that time get the same treatment when someone goes back to them.

**Hosts and backends are separate.** A host is a frontend: it links domains to one backend. Several hosts and TCP services can link to the same backend. If it is deleted, they stay, unconnected. A host can also be saved with a new backend in one change.

**A host without a certificate is plain HTTP.** The certificate is a choice per host.

`domains` is a separate table so the database itself prevents two hosts from claiming the same name.

### Load balancing types

| Type | Picks | Good for |
|---|---|---|
| `roundrobin` (default) | Each server in turn | Most services |
| `leastconn` | The server with the fewest connections | Long connections: WebSockets, databases |
| `random` | The less busy of two random servers | Many servers |
| `source` | By client address | Apps that keep sessions in memory |
| `uri` | By URL path | Caches |

All of them respect server weights. `source` and `uri` use consistent hashing, so losing a server moves only the clients or URLs it had. HAProxy's `first` is left out because it needs a connection limit per server.

### Restoring a backup

A restore replaces the database file, so it cannot be a change like the others:

1. Decrypt the file into a new directory in `/data`, open it as a database, and bring its schema up to date.
2. Render its config and run every check of the apply pipeline, without switching to it.
3. Rename the directory to `/data/restore` and exit. HAProxy keeps running, and s6 starts HAPM again.
4. At the start, before the database is opened, HAPM moves the files into place and then applies the config as always.

Until step 3, a failure changes nothing. Step 4 can be interrupted and starts over. The previous files stay in `/data` with the ending `.before-restore`.

## API

REST and JSON under `/api/v1`, described in [openapi.yaml](../internal/api/openapi.yaml), which will also generate the UI's client. The UI uses only this API. Writes go through the apply pipeline synchronously and return either the new state or the reason it was rejected.

Every change makes a new revision, which `GET /apps` and changes return in the `HAPM-Revision` header. The UI sends the revision that it shows with each change, and HAPM refuses it if that is not the current one. Without this, a page that has not heard of a new backend would remove it again when it saves the balancing type.

## Security

The admin UI controls all inbound traffic and holds private keys, so treat it as sensitive.

- **No default password.** First run prints a one-time setup token to the container log. `hapm reset-password` in the container replaces a forgotten password.
- **Sessions** use HttpOnly, SameSite cookies, last 30 days, and are stored as hashes. Logins are limited to five per minute and address. Requests from other sites are refused.
- **The admin port speaks plain HTTP**, so use it on a trusted network or through an SSH tunnel or VPN.
- **Private keys, Cloudflare tokens and ACME account keys** are encrypted in the database with `/data/secret.key`. The API never returns them. This protects a leaked database, not a leaked `/data` volume. The certificates in use are also in the current generation, readable only by the HAProxy user, because HAProxy needs them.
- **Forwarded headers** from clients are dropped, because anyone can send them.
- **The advanced field** is limited to an allowlist of directives (decision 15). The check uses HAProxy's quoting rules, because a quoted section keyword passes a simple text filter and `haproxy -c`.
- **Backups** hold every secret, so they are always encrypted, with a password that HAPM does not keep (decision 17). A download needs the user's own password again.
- **Failed logins** are recorded with the address but without the name, because people type passwords into the wrong field.
- **Port 81** should not be exposed to the internet. The example compose file binds it to `127.0.0.1`.
