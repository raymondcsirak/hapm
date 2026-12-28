# Scope and roadmap

## v1 scope

| Feature | Includes |
|---|---|
| Proxy hosts | One or more domains (including `*.example.com`) to one or more upstreams, force HTTPS, HSTS, WebSockets |
| Load balancing | Round robin, least connections, source; health checks; sticky sessions; drain and maintenance |
| Certificates | Let's Encrypt through HTTP-01 and DNS-01, wildcards, custom uploads, automatic renewal |
| TCP services | Port to upstreams, and TLS passthrough by SNI on :443 |
| Redirects | Domain to URL, with a choice of status code and path handling |
| Access lists | Allow/deny by IP or CIDR, basic auth |
| Status | Live state and traffic per host and server, Prometheus endpoint |
| Advanced field | Extra HAProxy lines per host, restricted to an allowlist |
| Administration | Users, audit log, apply history with rollback, backup and restore |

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

- [ ] First-run setup and login
- [ ] Create, edit, disable and delete proxy hosts with several upstreams
- [ ] Health state shown per server
- [ ] Apply history and rollback

### M2: TLS

- [ ] HTTP-01 and custom certificates, installed without a reload where possible
- [ ] Renewal, tested against a local ACME server such as Pebble
- [ ] DNS-01 with Cloudflare first, then the other lego providers
- [ ] Force HTTPS and HSTS

### M3: Beyond NPM

- [ ] TCP services and SNI passthrough
- [ ] Drain and maintenance that survive a reload
- [ ] Traffic dashboard and Prometheus endpoint

### M4: v1.0

- [ ] Access lists, redirects, advanced field
- [ ] Audit log, backup and restore
- [ ] HAProxy's licence and source link in the image
- [ ] amd64 and arm64 images, user documentation, tested upgrades
