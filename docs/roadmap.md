# Scope and roadmap

## v1 scope

| Feature | Includes |
|---|---|
| Apps | Everything that belongs to one service on one homepage: a live map to build and change it, its traffic, its changes, and undo |
| Proxy hosts | One or more domains (including `*.example.com`) linked to a backend, WebSockets, force HTTPS, HSTS. A certificate is optional: a host without one is plain HTTP |
| Backends | One or more servers, usable by any number of hosts in the same app |
| Load balancing | Round robin, least connections, random, source address, URI; weights; health checks; sticky sessions; drain and maintenance |
| Certificates | Let's Encrypt through HTTP-01, TLS-ALPN-01 and DNS-01 with Cloudflare, wildcards, custom uploads, automatic renewal |
| TCP services | Port to upstreams, and TLS passthrough by SNI on :443 |
| Redirects | Domain to URL, with a choice of status code and path handling |
| Access lists | Allow/deny by IP or CIDR, basic auth |
| Status | Live state and traffic per host and server, Prometheus endpoint |
| Advanced field | Extra HAProxy lines per backend, restricted to an allowlist |
| Administration | Users, activity log, apply history with rollback, backup and restore |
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

- [x] HTTP-01 and custom certificates
- [x] Renewal, tested against a local ACME server
- [x] DNS-01 with Cloudflare, and TLS-ALPN-01
- [x] A certificate is a choice per host: none, automatic or uploaded
- [x] Force HTTPS and HSTS
- [x] HTTPS to servers, with the option to accept a self-signed certificate

### M3: Beyond NPM

- [x] TCP services and SNI passthrough
- [x] Drain and maintenance that survive a reload
- [x] Sticky sessions and HTTP health checks
- [x] Traffic dashboard and Prometheus endpoint

### M4: v1.0

- [x] Access lists, redirects, advanced field
- [x] Users, activity log, backup and restore
- [x] HAProxy's licence and source link in the image
- [x] amd64 and arm64 images, user documentation, tested upgrades

### M5: App maps

A UI of its own instead of Nginx Proxy Manager's lists.

- [x] Apps that own their hosts, TCP services and backends, with an upgrade that sorts existing ones into apps
- [x] A map per app, where frontends, load balancers and backends are built and connected
- [x] Real requests on the map, and an hour of traffic per app
- [x] Every change live at once, with undo
