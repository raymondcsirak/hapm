# User guide

- [Install](#install)
- [Build an app](#build-an-app)
- [HTTPS](#https)
- [Load balancing](#load-balancing)
- [TCP ports](#tcp-ports)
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

The example uses the network of the host. HAPM then reaches everything the host reaches, including `127.0.0.1`, sees the real address of every visitor, and a new TCP port needs no change to the container.

With Docker Desktop on a Mac or on Windows, first turn on host networking in its settings, under Resources, Network.

Published ports work too. Replace `network_mode: host` with this, and add a line for every TCP port:

```yaml
    ports:
      - "80:80"
      - "443:443"
      - "127.0.0.1:81:81"
```

Remove `HAPM_ADMIN_ADDR` in that case. Servers in other containers must share a Docker network with HAPM; use their service names as addresses. `127.0.0.1` is then the container itself, not the host.

## Build an app

An app is one thing you run, such as Jellyfin or a website. The front page shows all of them, and each has a homepage with its map, its traffic and its latest changes.

Choose **New app**, give it a name, and draw how traffic flows:

1. **A frontend** is where people arrive. Choose **Web address** and type a domain. The domain's DNS record must point at your machine.
2. **A backend** is a machine that answers. Click the node on the right side of the frontend, and type its address and port, such as `192.168.1.20:8080`.
3. **A load balancer** appears on the line once you click the node again and add a second backend. Click it to choose how visitors are spread.

Every block is live as soon as you have finished it. If HAProxy does not accept it, nothing changes and the block says why.

| To | Do this |
|---|---|
| Change a block | Click it. Its settings open beside the map |
| Send a second frontend to the same backends | Drag its node onto the load balancer or the backend |
| Cut a connection | Click the line, then **Disconnect**. The frontend stays, and its visitors get a 404 page |
| Move a block | Drag it. **Tidy up** puts all of them back |
| Take a change back | **Undo**, or Ctrl+Z. Do it again for the change before |

The dots on the lines are real requests. On a busy app they are a sample.

- `*.example.com` covers every direct subdomain. A frontend with the exact name wins.
- WebSockets work without a setting.
- The backend gets the visitor's address in `X-Forwarded-For` and `X-Real-IP`, and the protocol in `X-Forwarded-Proto`. Values that the visitor sent are removed.
- Backends belong to one app. If two apps use the same machine, add it to both.

## HTTPS

Click a web address on the map. Under **Certificate** it has its own choice: none, a new one from Let's Encrypt, or one that is already there. Without a certificate it is plain HTTP, which is fine inside your network.

For a certificate from Let's Encrypt, you prove that the domain is yours in one of three ways:

| Way | Needs | Use it for |
|---|---|---|
| HTTP check | The domain points to this machine, and port 80 is reachable from the internet | Most public sites |
| HTTPS check | The domain points to this machine, and port 443 is reachable from the internet | Public sites where port 80 is closed, for example by the internet provider |
| DNS check | Cloudflare runs the DNS of the domain | Wildcards, and servers that the internet cannot reach |

The HTTPS check does not work for a domain with Cloudflare's proxy turned on (the orange cloud), because Cloudflare then answers on port 443 itself. Use the DNS check there.

For the DNS check, first add a Cloudflare account under **Certificates**. It needs an [API token](https://dash.cloudflare.com/profile/api-tokens) with the permissions **Zone / Zone / Read** and **Zone / DNS / Edit**, for only the domains that HAPM should manage. HAPM stores the token encrypted and never shows it again. Other DNS providers are not supported.

HAPM renews certificates by itself. **Certificates** shows when each one ends, and the reason if a renewal failed. It keeps trying, and the old certificate stays in use.

You can also upload a certificate. The file must have the whole chain, with your certificate first. HAPM cannot renew those: upload the new one in its place before the old one ends.

**Only HTTPS for a year (HSTS)** cannot be taken back quickly. Browsers remember it for a year, so first check that HTTPS works.

## Load balancing

With several backends, visitors are spread over them, and one that is down is skipped. Click the load balancer on the map to choose how:

| Type | Picks | Good for |
|---|---|---|
| Round robin | Each backend in turn | Most services |
| Least connections | The backend with the fewest connections | WebSockets and other long connections |
| Random | The less busy of two random backends | Many backends |
| Client address | Always the same backend for an address | Apps that keep sessions in memory |
| URL | Always the same backend for a path | Caches |

- **Keep each visitor on one backend** uses a cookie. It works better than the visitor's address when many people share one address.
- **Health check path:** HAPM normally checks only that the port is open. With a path, the backend must also answer it with a status from 200 to 399.
- **Weight,** in the settings of a backend: 2 gets twice as much as 1.
- **The backend speaks HTTPS:** for backends that only accept HTTPS. Accept a self-signed certificate only in your own network.

**To update a backend without interruption,** click it and set **Traffic** to *Drain*. New visitors go to the others. When its open connections are down to zero, set it to *Pause*, update it, and set it back to *Active*. HAPM remembers this over restarts.

**More HAProxy lines** takes extra configuration, for example:

```
http-request set-header X-Team "home lab"
timeout server 10m
compression algo gzip
```

Only lines that cannot harm the rest of the configuration are allowed. The error names the directives you can use.

## TCP ports

Not everything speaks HTTP. An app can also have these frontends, for databases, SSH, MQTT or game servers:

- **TCP port:** a port of its own, which must be free on the machine.
- **HTTPS passthrough:** a domain on port 443. HAProxy reads the domain from the start of the HTTPS connection and passes it on without decrypting it, so the backend keeps its own certificate.

The backend sees HAPM's address instead of the visitor's. If it understands the PROXY protocol, turn on **Tell the backend the visitor's address**. A backend that does not expect it will refuse every connection.

UDP is not possible, because HAProxy does not forward it.

## Redirects

Click a web address and choose **A redirect** under **Visitors get**. **Keep the path** turns `old.example.com/a?b` into `new.example.com/a?b`. Browsers remember a permanent redirect, so use a temporary one until you are sure.

## Access lists

An access list decides who can use a frontend, by address, by password, or both. HAPM goes through the addresses from top to bottom and the first match decides. **Access lists** shows in words what each one does. Choose one under **Who can use it** in the settings of a frontend.

- Passwords use the browser's own login window. Use them only with HTTPS, and do not reuse a password from elsewhere: HAProxy checks them on every request, so the stored form is weaker than usual.
- TCP ports can use lists with addresses, but not with users.
- If all visitors seem to have the same address, something in front of HAPM hides it. That is normal with Docker Desktop.

## Monitoring

The homepage of an app shows its last hour: requests, response time, data and server errors. It starts empty after a restart of the container. Shares and rates of the backends count from the last change.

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

**Undo** takes back the last change, and then the one before it. Changes to certificates and access lists cannot be undone this way.

**History** lists every change. **Go back to this** restores all apps to right after that change, and is itself a change that you can undo.

## Users

Add users under **Settings**. All of them can do everything, and the history shows who did what. **Activity** lists logins, failed logins and other actions.

If you forgot your password, another user can delete your user and add it again. Or run this on the server, which prints a new password:

```sh
docker compose exec hapm hapm reset-password        # the first user
docker compose exec hapm hapm reset-password ann    # someone else
```

## Backup and restore

**Settings** has a backup as one file, with apps, certificates and their keys, Cloudflare accounts, users and the history. It is encrypted with a password that you choose. HAPM does not keep that password, so a backup without it is worthless.

To restore on a new machine, install HAPM and choose **Restore a backup instead** on the setup page. In a running HAPM, the same is under **Settings**. HAPM checks the backup first and changes nothing if this machine cannot run it, for example because a port is taken. Afterwards, log in with a user from the backup.

For automatic backups, stop the container and copy the `data` folder. Such a copy is not encrypted and has all your private keys.

## Update

```sh
git pull
docker compose up -d --build
```

Sites are down for the moment in which Docker replaces the container. The database is brought up to date at the start. An older version refuses to run with a newer database, so download a backup first if you may want to go back.

The first version with apps sorts what you have into them: hosts and TCP services that use the same backend become one app, with the name of that backend. Traffic flows as before.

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
| 404 "Not found" | No app has this domain, or its frontend is off or not connected to a backend |
| 503 | All backends of the frontend are down. The map shows the state of each |
| 502, or "plain HTTP request was sent to HTTPS port" | The backend speaks HTTPS. Turn that on in its settings |
| A redirect loop | The backend redirects to HTTPS by itself. Make it trust `X-Forwarded-Proto`, or let HAPM connect to it with HTTPS |
| "port … is not available" when saving | Another program has the port. `ss -ltnp` on the host shows which |
| No certificate | **Certificates** has the answer of Let's Encrypt. Usually the domain does not point here yet, or the port for the check (80 or 443) is closed in the router |

### "HAProxy did not stop its old processes"

After a change, HAProxy starts a new process and tells the old one to stop. If that fails, and HAPM cannot stop it either, some visitors would still get the old configuration. Restart the container, and please report it with the log.

### AppArmor

Some systems do not let the processes in a container send signals to each other. This was seen with Docker's AppArmor profile on Ubuntu 26.04. HAPM works around it, so you do not have to change anything. Only `docker stop` can take 10 seconds.

### Logs

`docker compose logs hapm` has the log of HAPM and HAProxy. Your sites keep running if only the admin page is down.
