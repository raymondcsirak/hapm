# HAProxy behaviour

Facts the design depends on, tested with HAProxy 3.4.0 built from source on Linux with OpenSSL (December 2026). Turn each one into an automated test in M0 or in the milestone that first relies on it.

## Reloads

| Situation | `haproxy -c` | Master `reload` | Effect on new connections |
|---|---|---|---|
| Valid config | passes | `Success=1` | None refused |
| Syntax error | **fails** | `Success=0` | None refused |
| Port already used by another process | **passes** | `Success=0` | **Refused on all ports for about 2.1 s** |
| Map points to a backend that does not exist | **passes** | **`Success=1`** | None refused, but that domain silently gets the default 404 |
| Certificate file missing | fails | `Success=0` | Old config keeps serving |
| Empty `crt-list` | fails | not tested | not tested |

**Why a busy port hurts live traffic.** When the new worker cannot bind, it asks the old worker to pause its listeners in case that worker holds the port, then retries 200 times at 10 ms intervals. Only after that does it give up and let the old worker resume. See `MAX_START_RETRIES` in `src/haproxy.c`. The type of internal socket makes no difference; Unix, abstract and TCP all behaved the same way.

The reload result must be read from the master socket. The command returns only once the outcome is known, so allow for more than two seconds.

One caveat: a test with four busy clients saw 4 TLS connections closed early over 16 reloads, against roughly 8,500 successful requests, in the abstract socket run only. The Unix and TCP runs had none. We use a Unix socket.

A `reload` that arrives while the master starts its first worker is never answered. HAPM waits until a worker answers on its own socket.

The master answers some commands, such as `show proc`, only after the client has closed its sending side.

**Old workers need a signal to stop.** The master sends `SIGUSR1` to them. If the system blocks signals inside the container, `reload` still says `Success=1`, but the old workers keep their ports and share new connections with the new one. This happened with Docker's AppArmor profile on Ubuntu 26.04, where a new access list applied to only part of the requests. Blocking `kill` with a seccomp profile has the same effect, and `test/container.sh` uses that. `Stopping: 0` in `@!<pid> show info` shows such a worker, and these commands end it without a signal:

1. `@!<pid> shutdown frontend <name>` for each frontend stops it from taking connections. The process keeps the socket, though, so nobody else can open that port until it is gone.
2. `expert-mode on; @!<pid> debug dev exit 0` makes it exit. The master treats that like any old worker that is done.

A new worker takes over the sockets of the current one. If the current one has died, the new worker opens its own, and the kernel then sends part of the visitors to the socket of an older worker, where nobody answers. HAPM ends the older workers at once in that case, even if they have open connections. The master also waits for them before it exits after a crash, so without that, HAProxy would not restart until their last connection is done.

## Failed servers

- `retries` is 3 with a wait of one second, by default always for the same server. Until a health check notices that a server is gone, its visitors wait 3 seconds and get a 503. `option redispatch 1` tries another server at once, with every load balancing type. Plain `option redispatch` does so only on the last try.
- A health check over TLS sends no server name unless `check-sni` is set. Servers that need the name then look down.

## Runtime state

- A server put into `maint` through the socket returns to normal after a reload.
- A server rendered as `disabled` stays in maintenance after a reload, and `set server ... state ready` still brings it back.
- A server rendered with `weight 0` receives no new balanced traffic after a reload. HAProxy still reports it as `UP`. Visitors with a sticky cookie for it still get there.
- `http_fail_cnt` in a stick table leaves out errors that HAProxy answers itself, such as a 503 when no server is up.

## Host networking

- Docker lets non-root users open low ports on its own networks, but not on the host's. There, HAProxy without extra rights fails with `Permission denied` on port 80.
- With the file capability `cap_net_bind_service=+ep` on the binary, it starts as non-root and keeps the right across reloads.

- `bind :::80` stops HAProxy from starting on a machine without IPv6. Without `v6only`, it also takes the IPv4 port.

## Upstream names

- By default, one upstream name that does not resolve stops HAProxy from starting. `init-addr libc,none` starts it with that server disabled.
- At start and in `haproxy -c`, `libc` lookups run one after another. With DNS that does not answer, each unknown name took about 4 seconds, both times. HAPM therefore looks names up first, all at once for at most 2 seconds, and writes `init-addr none` for those that fail. HAProxy keeps trying them through its `resolvers` section.
- A `resolvers` section asks DNS only. A name that exists only in `/etc/hosts`, such as `host.docker.internal`, resolves at start and is then taken down when `hold nx` expires. Long `hold` times for failed lookups prevent that.
- The cost: after a container is removed, HAProxy keeps its old address. If Docker gives that address to another container, traffic can reach the wrong one until the name resolves again.

## Certificates

A certificate for a new domain can be served without a reload:

```
new ssl cert /data/certs/7.pem
set ssl cert /data/certs/7.pem <<
<PEM contents, no blank lines>

commit ssl cert /data/certs/7.pem
add ssl crt-list certs.list /data/certs/7.pem
```

The `crt-list` name is the path as written in the config, not the absolute path. Clients asking for an unknown name get the first certificate in the list, unless the `bind` line has `strict-sni`. HAPM does not use this (decision 12).

## Injection through free text

A pasted snippet can close the current section and open its own, for example a `frontend` that exposes an admin stats page. `haproxy -c` accepts it because it is valid config. Writing the keyword in quotes (`"frontend" evil`) works too, so a filter that looks for lines starting with `frontend` is not enough.

## Headers

`option forwardfor` adds a header and leaves an incoming `X-Forwarded-For` in place, so an upstream that reads the first value sees whatever the client sent. The same goes for `X-Real-IP` and `Forwarded`. The reference config deletes it for untrusted clients.

## Built-in ACME

HAProxy has its own ACME client: HTTP-01 since 3.2 and DNS-01 since 3.3. It is still marked experimental, and [saving renewed certificates to disk automatically](https://www.haproxy.com/documentation/haproxy-configuration-tutorials/security/ssl-tls/acme/) needs the separate Data Plane API. This comes from the documentation and was not tested.
