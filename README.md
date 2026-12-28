# HAPM: HAProxy Proxy Manager

A self-hosted web UI for HAProxy, in one container. Point a domain at a service, get a certificate, and never open `haproxy.cfg`.

> **Status: early development.** Everything on the [roadmap](docs/roadmap.md) for version 1 works, but there is no release yet.

## Try it

```sh
docker compose up --build
```

This uses the host's network, so ports 80 and 443 must be free.

1. Get the setup token: `docker compose logs hapm | grep 'setup token'`
2. Open <http://127.0.0.1:81> and create the first user. For a remote server, set `HAPM_ADMIN_ADDR` in `compose.yml` first, or use an SSH tunnel.
3. Add a host for `demo.localhost` with the server `127.0.0.1:8080`, then open <http://demo.localhost>.

![Hosts in HAPM, with the live state of each server](docs/images/hosts.png)

For HTTPS, edit the host and choose a new certificate from Let's Encrypt. That needs a real domain that points to your machine. A host without a certificate stays plain HTTP.

![Traffic of the last minutes, in total and per host](docs/images/traffic.png)

The [user guide](docs/guide.md) has the rest. Everything the UI does goes through an [API](internal/api/openapi.yaml). If you forget the password, `docker compose exec hapm hapm reset-password` prints a new one.

## Why

Nginx Proxy Manager showed that many people want a reverse proxy without config files. HAProxy has no free, mature equivalent, although it is stronger at several things those users run into:

- **Load balancing:** several upstreams per host, with health checks and draining.
- **TCP services:** databases, SSH, MQTT, game servers and TLS passthrough by SNI.
- **Live state:** see which server is up and how much traffic it takes.

## Who it is for

Homelab users and small teams running one proxy node who prefer a UI to config files.

It is not for fleets managed with Ansible, Puppet or GitOps. HAPM owns its HAProxy config completely, so it would fight those tools.

## Documentation

| Document | Contents |
|---|---|
| [User guide](docs/guide.md) | Installing, hosts, certificates, TCP services, backups, updates |
| [Scope and roadmap](docs/roadmap.md) | What v1 includes, what it leaves out, and milestones |
| [Architecture](docs/architecture.md) | Components, apply pipeline, data model, TLS, security |
| [HAProxy behaviour](docs/haproxy-behaviour.md) | Tested HAProxy facts the design depends on |
| [Decisions](docs/decisions.md) | Choices made, their reasons, and open questions |
| [Reference config](docs/reference/README.md) | A working example of the config HAPM should generate |
| [AGENTS.md](AGENTS.md) | Rules for contributors and coding agents |

## Licence

[MIT](LICENSE). The image also contains HAProxy (GPL-2.0) and other software; the licences are in `/usr/share/licenses` in the image.
