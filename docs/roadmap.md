# Scope and roadmap

## v1 scope

| Feature | Includes |
|---|---|
| Proxy hosts | One or more domains (including `*.example.com`) linked to a backend, WebSockets, force HTTPS, HSTS. A certificate is optional: a host without one is plain HTTP |
| Backends | One or more servers, usable by any number of hosts |
| Load balancing | Round robin, least connections, random, source address, URI; weights; health checks; sticky sessions; drain and maintenance |
| Certificates | Let's Encrypt through HTTP-01 and DNS-01, wildcards, custom uploads, automatic renewal |
| TCP services | Port to upstreams, and TLS passthrough by SNI on :443 |
| Redirects | Domain to URL, with a choice of status code and path handling |
| Access lists | Allow/deny by IP or CIDR, basic auth |
| Status | Live state and traffic per host and server, Prometheus endpoint |
| Advanced field | Extra HAProxy lines per host, restricted to an allowlist |
| Administration | Users, audit log, apply history with rollback, backup and restore |
| Networking | Host networking first; published ports also work |

## Not in v1

- Importing an existing `haproxy.cfg`
- Managing several nodes, HA or VRRP
- Docker label discovery
- WAF, GeoIP, CrowdSec
- HTTP/3
- OIDC login (first candidate after v1)

## Milestones

Each milestone ends with something that runs.

### M0: Walking skeleton

The image starts HAProxy and the app. One hard-coded proxy host goes through the full apply pipeline. HTTP only.

- [x] Container starts HAProxy from a seed config, with no database present
- [x] Killing the app does not interrupt traffic
- [x] An invalid config, or a port already in use, is rejected with no dropped connections
- [x] CI builds the image and runs these checks against real HAProxy

### M1: Proxy hosts over HTTP

Database and API:

- [x] First-run setup and login
- [x] Create, edit, disable and delete proxy hosts and the backends they link to
- [x] Several servers per backend, with weights and a choice of load balancing
- [x] Health state per server
- [x] Apply history and rollback
- [x] Host networking without root
- [x] Hosts, users and sessions survive a new container

UI:

- [x] Setup, login, and changing the password
- [x] A way back in after a forgotten password
- [x] Hosts and backends, with a shortcut that creates both at once
- [x] Health, history and rollback

### M2: TLS

- [ ] HTTP-01 and custom certificates, installed without a reload where possible
- [ ] Renewal, tested against a local ACME server such as Pebble
- [ ] DNS-01 with Cloudflare first, then the other lego providers
- [ ] A certificate is a choice per host: none, automatic or uploaded
- [ ] Force HTTPS and HSTS
- [ ] HTTPS to servers, with the option to accept a self-signed certificate

### M3: Beyond NPM

- [ ] TCP services and SNI passthrough
- [ ] Drain and maintenance that survive a reload
- [ ] Sticky sessions and HTTP health checks
- [ ] Traffic dashboard and Prometheus endpoint

### M4: v1.0

- [ ] Access lists, redirects, advanced field
- [ ] Audit log, backup and restore
- [ ] HAProxy's licence and source link in the image
- [ ] amd64 and arm64 images, user documentation, tested upgrades
