# User guide

- [Install](#install)
- [Add a host](#add-a-host)
- [HTTPS](#https)
- [Backends and load balancing](#backends-and-load-balancing)
- [TCP services](#tcp-services)
- [Redirects](#redirects)
- [Access lists](#access-lists)
- [Monitoring](#monitoring)
- [Undo a change](#undo-a-change)
- [Users](#users)
- [Backup and restore](#backup-and-restore)
- [Update](#update)
- [Settings of the container](#settings-of-the-container)
- [When something does not work](#when-something-does-not-work)

## Install

You need Docker with Compose, and ports 80 and 443 free. There is no released image yet, so build it from the source:

```sh
git clone https://github.com/raymondcsirak/hapm
cd hapm
docker compose up -d --build
docker compose logs hapm | grep 'setup token'
```

Open <http://127.0.0.1:81>, enter the token, and create your user.

**On a remote server**, the example only opens the admin page to the server itself. Either use a tunnel, `ssh -L 8181:127.0.0.1:81 your-server`, and open <http://127.0.0.1:8181>, or set `HAPM_ADMIN_ADDR` in `compose.yml` to the server's address in your own network, such as `192.168.1.10:81`. The admin page has no HTTPS, so keep it off the internet.

### Host network or published ports

The example uses the network of the host. HAPM then reaches everything the host reaches, including `127.0.0.1`, sees the real address of every visitor, and a new TCP service needs no change to the container.

With Docker Desktop on a Mac or on Windows, first turn on host networking in its settings, under Resources, Network.

Published ports work too. Replace `network_mode: host` with this, and add a line for the port of every TCP service:

```yaml
    ports:
      - "80:80"
      - "443:443"
      - "127.0.0.1:81:81"
```

Remove `HAPM_ADMIN_ADDR` in that case. Servers in other containers must share a Docker network with HAPM; use their service names as addresses. `127.0.0.1` is then the container itself, not the host.

## Add a host

A host connects one or more domains to a backend, which is a group of servers. Point the domain's DNS record at your machine, then open **Hosts**, **Add host**, and enter the domain and the address and port of the server.

- `*.example.com` covers every direct subdomain. A host with the exact name wins.
- Several hosts can use the same backend. Choose the existing one under **Send traffic to**.
- WebSockets work without a setting.
- The server gets the visitor's address in `X-Forwarded-For` and `X-Real-IP`, and the protocol in `X-Forwarded-Proto`. Values that the visitor sent are removed.

A change is live when the dialog closes. If HAProxy does not accept it, nothing changes and the dialog says why.

## HTTPS

Each host has its own choice under **HTTPS**: no certificate, a new one from Let's Encrypt, or one that is already there. Without a certificate the host is plain HTTP, which is fine inside your network.

For a certificate from Let's Encrypt, you prove that the domain is yours in one of two ways:

| Way | Needs | Use it for |
|---|---|---|
| Through port 80 | The domain points to this machine, and port 80 is reachable from the internet | Most public sites |
| Through DNS | An account at one of about 250 DNS providers, with an API key | Wildcards, and servers that the internet cannot reach |

Add the DNS account under **Certificates**. Give its key only the right to edit the DNS records of that domain. HAPM stores the key encrypted and never shows it again.

HAPM renews certificates by itself. **Certificates** shows when each one ends, and the reason if a renewal failed. It keeps trying, and the old certificate stays in use.

You can also upload a certificate. The file must have the whole chain, with your certificate first. HAPM cannot renew those: upload the new one in its place before the old one ends.

**Tell browsers to use only HTTPS (HSTS)** cannot be taken back quickly. Browsers remember it for a year, so first check that HTTPS works.

## Backends and load balancing

A backend with several servers spreads its visitors over them and skips a server that is down.

| Type | Picks | Good for |
|---|---|---|
| Round robin | Each server in turn | Most services |
| Least connections | The server with the fewest connections | WebSockets and other long connections |
| Random | The less busy of two random servers | Many servers |
| Client address | Always the same server for an address | Apps that keep sessions in memory |
| URL | Always the same server for a path | Caches |

- **Weight:** a server with weight 2 gets twice as much as one with weight 1.
- **Health check path:** HAPM normally checks only that the port is open. With a path, the server must also answer it with a status from 200 to 399.
- **Keep each visitor on one server** uses a cookie. It works better than the visitor's address when many people share one address.
- **The server speaks HTTPS:** for servers that only accept HTTPS. Accept a self-signed certificate only for servers in your own network.

**To update a server without interruption,** set it to *Drain* on the backends page. New visitors go to the other servers. When its open connections are down to zero, set it to *Maintenance*, update it, and set it back to *Active*. HAPM remembers the state over restarts.

**The advanced field** takes HAProxy lines for one backend, for example:

```
http-request set-header X-Team "home lab"
timeout server 10m
compression algo gzip
```

Only lines that cannot harm the rest of the configuration are allowed. The error names the directives you can use.

## TCP services

A TCP service forwards connections without looking inside, for databases, SSH, MQTT or game servers. It has either:

- **a port of its own,** which must be free on the machine, or
- **domains on port 443.** HAProxy reads the domain from the start of the HTTPS connection and passes it on without decrypting it, so the server keeps its own certificate.

The server sees HAPM's address instead of the visitor's. If the server understands the PROXY protocol, turn on **Send the visitor's address**. A server that does not expect it will refuse every connection.

UDP is not possible, because HAProxy does not forward it.

## Redirects

Edit a host and let its visitors get a redirect instead of a backend. **Keep the path** turns `old.example.com/a?b` into `new.example.com/a?b`. Browsers remember a permanent redirect, so use a temporary one until you are sure.

## Access lists

An access list decides who can open a host, by address, by password, or both. HAPM goes through the addresses from top to bottom and the first match decides. **Access** shows in words what a list does.

- Passwords use the browser's own login window. Use them only on hosts with HTTPS, and do not reuse a password from elsewhere: HAProxy checks them on every request, so the stored form is weaker than usual.
- TCP services can use lists with addresses, but not with users.
- If all visitors seem to have the same address, something in front of HAPM hides it. That is normal with Docker Desktop.

## Monitoring

**Traffic** shows the last hour, for all hosts together and each one alone. It starts empty after a restart of the container.

For a longer history, set `HAPM_METRICS_TOKEN` to a long random text and let Prometheus read `/metrics` on the admin port:

```yaml
scrape_configs:
  - job_name: hapm
    authorization:
      credentials: the same text
    static_configs:
      - targets: ["192.168.1.10:81"]
```

`hapm_proxy_info` connects HAProxy's internal names, such as `be_1`, to the names you gave.

## Undo a change

**History** lists every change to hosts, backends, services and access lists. **Go back to this** restores the state right after that change, and is itself a change that you can undo.

## Users

Add users under **Settings**. All of them can do everything, and the history shows who did what. **Activity** lists logins, failed logins and other actions.

If you forgot your password, another user can delete your user and add it again. Or run this on the server, which prints a new password:

```sh
docker compose exec hapm hapm reset-password        # the first user
docker compose exec hapm hapm reset-password ann    # someone else
```

## Backup and restore

**Settings** has a backup as one file, with hosts, certificates and their keys, DNS accounts, users and the history. It is encrypted with a password that you choose. HAPM does not keep that password, so a backup without it is worthless.

To restore on a new machine, install HAPM and choose **Restore a backup instead** on the setup page. In a running HAPM, the same is under **Settings**. HAPM checks the backup first and changes nothing if this machine cannot run it, for example because a port is taken. Afterwards, log in with a user from the backup.

For automatic backups, stop the container and copy the `data` folder. Such a copy is not encrypted and has all your private keys.

## Update

```sh
git pull
docker compose up -d --build
```

Sites are down for the moment in which Docker replaces the container. The database is brought up to date at the start. An older version refuses to run with a newer database, so download a backup first if you may want to go back.

## Settings of the container

| Variable | Default | Meaning |
|---|---|---|
| `HAPM_ADMIN_ADDR` | `:81` | Address and port of the admin page. The example sets `127.0.0.1:81` |
| `HAPM_METRICS_TOKEN` | none | Turns on `/metrics` and protects it |
| `HAPM_DNS_SERVERS` | those of the system | DNS servers, separated by commas, that HAPM asks whether a DNS check is ready. Useful if your own DNS server answers differently from the internet |
| `HAPM_ACME_DIRECTORY` | Let's Encrypt | Another certificate authority that uses ACME. `https://acme-staging-v02.api.letsencrypt.org/directory` is for tests: browsers do not trust its certificates, but its limits are higher |

Everything that must survive is in `/data`.

## When something does not work

| You see | Likely reason |
|---|---|
| 404 "Not found" | No enabled host has this domain |
| 503 | All servers of the backend are down. **Backends** shows the state of each |
| 502, or "plain HTTP request was sent to HTTPS port" | The server speaks HTTPS. Turn that on in the backend |
| A redirect loop | The server redirects to HTTPS by itself. Make it trust `X-Forwarded-Proto`, or let HAPM connect to it with HTTPS |
| "port … is not available" when saving | Another program has the port. `ss -ltnp` on the host shows which |
| No certificate | **Certificates** has the answer of Let's Encrypt. Usually the domain does not point here yet, or port 80 is closed in the router |

### "HAProxy did not stop its old processes"

After a change, HAProxy starts a new process and tells the old one to stop. If that fails, and HAPM cannot stop it either, some visitors would still get the old configuration. Restart the container, and please report it with the log.

### AppArmor

Some systems do not let the processes in a container send signals to each other. This was seen with Docker's AppArmor profile on Ubuntu 26.04. HAPM works around it, so changes need nothing from you. Two things are left:

- `docker stop` can take 10 seconds.
- If HAProxy's own process crashes, it cannot restart itself. Your sites are then down until you restart the container.

If the second matters to you, turn the profile off for this container in `compose.yml`:

```yaml
    security_opt:
      - apparmor=unconfined
```

This removes one layer of protection around the container. Docker's other limits stay, and HAPM and HAProxy do not run as root.

### Logs

`docker compose logs hapm` has the log of HAPM and HAProxy. Your sites keep running if only the admin page is down.
