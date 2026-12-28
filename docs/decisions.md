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

### 2. The database owns the config

HAPM generates the whole config and never reads one back. This removes the need for a parser and makes rollback simple. The cost is that hand edits are overwritten and existing configs cannot be imported.

### 3. No Data Plane API

HAProxy's Data Plane API edits an existing config through REST. HAPM already generates the full file, so it would add a third process and a second owner of the same state. Revisit this if HAPM ever manages remote nodes.

### 4. Go backend, React and TypeScript UI

Go gives one static binary with the UI embedded, a small image, and lego as a library. A TypeScript backend would mean one language throughout, but it adds a Node runtime and needs lego as an external program. Rust was considered too: traffic never passes through the app, so its speed does not help, and its ACME libraries cover far fewer DNS providers than lego.

### 5. lego for certificates

lego supports many DNS providers, which homelab users need for wildcards. HAProxy's own ACME client is still experimental. Certificates sit behind a small interface so this can change later.

### 6. HAProxy 3.4 LTS

3.4 is the current long-term branch, supported until about Q2 2031. The image pins the exact patch version, and Renovate proposes updates.

### 7. s6-overlay as the supervisor

The proxy must survive an app crash or restart. If the app started HAProxy itself, the two would share a fate.

### 8. MIT licence

The same licence as Nginx Proxy Manager, which is the model for this project. HAProxy itself is GPL and ships in the image as a separate program, so the image must include its licence and point to its source.

## Open questions

| Question | Recommendation | Needed by |
|---|---|---|
| Binding :80/:443 under host networking? | Both processes run as non-root. Docker allows low ports for them on its own networks, but host networking may need a capability. | M3 |
| Host networking or published ports? | Support both. New TCP ports need a container change with published ports, and the UI must say so. | M3 |
| Is the name free? | "hapm" is short, but check for clashes on Docker Hub and GitHub. | Before the first release |
