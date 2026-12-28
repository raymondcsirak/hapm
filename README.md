# HAPM: HAProxy Proxy Manager

A self-hosted web UI for HAProxy, in one container. Point a domain at a service, get a certificate, and never open `haproxy.cfg`.

> **Status: early development.** The container runs HAProxy with one hard-coded demo host. There is no UI or HTTPS yet.

## Try it

```sh
docker compose up --build
```

Then open <http://demo.localhost>.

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
| [Scope and roadmap](docs/roadmap.md) | What v1 includes, what it leaves out, and milestones |
| [Architecture](docs/architecture.md) | Components, apply pipeline, data model, TLS, security |
| [HAProxy behaviour](docs/haproxy-behaviour.md) | Tested HAProxy facts the design depends on |
| [Decisions](docs/decisions.md) | Choices made, their reasons, and open questions |
| [Reference config](docs/reference/README.md) | A working example of the config HAPM should generate |
| [AGENTS.md](AGENTS.md) | Rules for contributors and coding agents |

## Licence

[MIT](LICENSE)
