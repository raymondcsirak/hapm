# Working on HAPM

HAPM is a single-container web UI that generates and runs an HAProxy config. Read `docs/architecture.md` before changing anything, and `docs/haproxy-behaviour.md` before touching the renderer or the apply pipeline.

## Commands

```sh
gofmt -l . && go vet ./...
go test -p 1 ./...                         # pipeline and API tests skip without haproxy
go test ./internal/config -update          # rewrite golden files, then review the diff
docker build --target test .               # pipeline and API tests on the shipped HAProxy
docker build -t hapm . && test/container.sh hapm
npm ci --prefix web && npm run check --prefix web
npm run dev --prefix web                   # UI with live reload, on the API at 127.0.0.1:81
test/ui.sh hapm                            # UI tests in Chrome, on a built image
```

## Layout

- `cmd/hapm`: the binary (`init`, `serve`)
- `internal/config`: state, validation, renderer and its template
- `internal/apply`: the apply pipeline and live server state
- `internal/store`: SQLite: proxy state, history, users, sessions
- `internal/api`: the JSON API; keep `openapi.yaml` in step with it
- `web`: the React UI; its API types come from `openapi.yaml`
- `rootfs`: s6-overlay services

## Invariants

1. **The database is the source of truth.** Never parse `haproxy.cfg` to learn state, and never edit a generated file.
2. **There is one path to a config change:** the apply pipeline. No handler writes HAProxy files or reloads by itself.
3. **A failed apply changes nothing.** Traffic, files and database stay as they were.
4. **`haproxy -c` is necessary, not sufficient.** Run the preflight checks too, and read the result of the reload.
5. **User input never reaches the config unescaped.** Validate it by type (hostname, port, CIDR) and have the renderer quote it.
6. **HAProxy keeps serving when the app is down.** It must start and run without the HAPM process.
7. **Secrets never appear** in logs, API responses, audit entries or config exports.

## Conventions

- Conventional Commits (`feat:`, `fix:`, `docs:`, ...).
- English everywhere: code, comments, docs, commits.
- Make the smallest change that solves the problem. No speculative abstractions.
- A renderer change needs a golden-file test, and the output must pass `haproxy -c`.
- An apply pipeline change needs a test against a real HAProxy process, not a mock.
- When a decision changes, update `docs/decisions.md` in the same commit.
