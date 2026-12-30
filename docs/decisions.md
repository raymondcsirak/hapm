# Decisions

**Agreed** means settled. **Proposed** means it is the working assumption until someone objects.

| # | Decision | Status |
|---|---|---|
| 1 | One container, for people who do not want config files | Agreed |
| 2 | The database owns the config | Proposed |
| 3 | No Data Plane API | Proposed |
| 4 | Go backend, React and TypeScript UI | Agreed |
| 5 | lego for certificates | Proposed |
| 6 | HAProxy 3.4 LTS | Proposed |
| 7 | s6-overlay as the supervisor | Proposed |
| 8 | MIT licence | Agreed |
| 9 | Host networking first | Agreed |
| 10 | Backends are separate from hosts | Proposed |
| 11 | SQLite through a pure Go driver | Proposed |
| 12 | Certificates are installed with a reload | Proposed |
| 13 | IPv6 when the machine has it | Proposed |
| 14 | Traffic history stays in memory | Proposed |
| 15 | The advanced field is an allowlist, per backend | Proposed |
| 16 | Cheap hashes for access list passwords | Proposed |
| 17 | Backups are always encrypted | Proposed |
| 18 | All users are equal | Proposed |
| 19 | Releases are built from tags, on both architectures | Proposed |
| 20 | Everything belongs to an app | Agreed |
| 21 | Changes go live at once, with undo | Agreed |
| 22 | A map without a graph library | Proposed |
| 23 | Cloudflare is the only DNS provider | Agreed |

### 2. The database owns the config

HAPM generates the whole config and never reads one back. This removes the need for a parser and makes rollback simple. The cost is that hand edits are overwritten and existing configs cannot be imported.

### 3. No Data Plane API

HAProxy's Data Plane API edits an existing config through REST. HAPM already generates the full file, so it would add a third process and a second owner of the same state. Revisit this if HAPM ever manages remote nodes.

### 4. Go backend, React and TypeScript UI

Go gives one static binary with the UI embedded, a small image, and lego as a library. A TypeScript backend would mean one language throughout, but it adds a Node runtime and needs lego as an external program. Rust was considered too: traffic never passes through the app, so its speed does not help.

### 5. lego for certificates

lego handles all three challenges and Cloudflare's API. HAProxy's own ACME client is still experimental. Only lego's Cloudflare provider is built in (decision 23), because all of them together made the binary about 67 MB.

### 6. HAProxy 3.4 LTS

3.4 is the current long-term branch, supported until about Q2 2031. The image pins the exact patch version, and Renovate proposes updates.

### 7. s6-overlay as the supervisor

The proxy must survive an app crash or restart. If the app started HAProxy itself, the two would share a fate.

### 8. MIT licence

The same licence as Nginx Proxy Manager, which this project first took as its model. HAProxy itself is GPL and ships in the image as a separate program, so the image must include its licence and point to its source.

### 9. Host networking first

It fits a proxy best: any port can be opened without touching the container, and client addresses are real. The cost is that container names do not resolve, and that every port HAPM uses is a port on the host. Published ports stay supported and tested.

### 10. Backends are separate from hosts

Hosts link to a backend instead of each having its own servers. One set of servers can then serve several domains and TCP services, and is changed in one place.

### 11. SQLite through a pure Go driver

`modernc.org/sqlite` needs no C compiler, so the binary stays static and builds for arm64 without extra tools. It is slower than the C version, which does not matter for a few writes a day.

### 12. Certificates are installed with a reload

HAProxy can take a new certificate through its socket, but then there would be two ways to change the config, and the socket's result is lost on the next reload. A reload drops no connections and happens a few times a month per certificate, so certificates go through the normal pipeline. Each generation has its own copies, which keeps a failed change easy to undo.

### 13. IPv6 when the machine has it

HAProxy listens on IPv4 and IPv6 with separate sockets. It fails to start if IPv6 is off, so HAPM checks for it at each start and leaves the IPv6 lines out if needed.

### 14. Traffic history stays in memory

The UI shows the last hour, enough to see what happens now. A longer history is a job for Prometheus, which HAPM feeds.

### 15. The advanced field is an allowlist, per backend

HAPM splits each line into words by HAProxy's own quoting rules, checks them, and writes them back with its own quotes, so both programs read the same words. Only directives that cannot open a port, read a file, run code or start a section are allowed. The lines belong to a backend, not to a host, because all hosts share HAProxy's frontends.

### 16. Cheap hashes for access list passwords

HAProxy hashes the password again for every request, and a page can need a hundred. A bcrypt cost of 5 takes about 2 ms, where the usual 10 or more would block a small machine. The price is that a stolen database is easier to attack, so these should not be passwords that are used elsewhere. The passwords of HAPM's own users are not affected.

### 17. Backups are always encrypted

A backup without the private keys would not bring HTTPS back, and one with them must not lie around readable. So every backup is encrypted with AES-256-GCM and a password that the user chooses, stretched by scrypt. HAPM does not store that password, which means that a backup without it is lost. Scheduled backups would need a stored password, so they are not in v1; copying `/data` while the container is stopped works too.

### 18. All users are equal

Someone who can add a host can already redirect any traffic, so a role below administrator would protect little. Users exist so that the history says who did what, and so that one can be removed. The API refuses to delete your own user, which keeps at least one.

### 19. Releases are built from tags, on both architectures

A `v*` tag runs the tests and pushes the image to GitHub's registry. Each architecture is built and tested on its own machine, because emulation is slow and hides real differences.

### 20. Everything belongs to an app

An app, such as "Nextcloud", owns its hosts, TCP services and backends. Lists by type, like those of Nginx Proxy Manager, scatter what belongs together. Nothing is shared between apps, so a change to one cannot surprise another. The cost is that two apps on the same servers need the same backend twice. Certificates and access lists stay outside, because sharing them is their purpose.

A host or TCP service does not need a backend. The user puts a frontend on the map first and connects it later, and must be able to cut the connection. HAProxy does not get to know it until then, so its visitors see the same 404 as for an unknown domain, and its port stays closed.

### 21. Changes go live at once, with undo

There is no "apply" button, because a state that is saved but not live is one more thing to understand and to forget. Instead, the last change can be taken back, and then the one before it. Undo restores the snapshot from before a change, through the same pipeline as every change. Certificates and access lists are not in snapshots, so undo passes over changes to them.

### 22. A map without a graph library

The map is React for the blocks and one animation loop of our own for springs, wires and requests. Graph editors such as React Flow bring their own look, state and drag rules, and would leave most of what makes this map ours still to write. The layout is computed from the state, so a new block always has a place, and only the user's own moves are saved.

What the UI calls a backend is one machine, which HAProxy and the API call a server. The API's backend is the load balancer on the map. Users think of the machine that answers, and the group only matters once there are several.

The dots on the wires come from HAProxy's counters, which the UI reads every two seconds. They are requests that happened, not decoration.

## Open questions

| Question | Recommendation | Needed by |
|---|---|---|
| Is the name free? | "hapm" is short, but check for clashes on Docker Hub and GitHub. | Before the first release |

### 23. Cloudflare is the only DNS provider

HAPM first offered every DNS provider in lego, about 250, and nobody could test them. It now has the challenges that can be tested: HTTP-01, TLS-ALPN-01 and DNS-01 with Cloudflare. Accounts at other providers stay in the database without a usable token, and their certificates show an error until the account gets a Cloudflare token or the certificate is replaced. Another provider can come back when someone can test it.
