import { type ReactNode, useState } from "react";
import type { Data } from "./App";
import { api, type Backend, type BackendInput, type Server, type ServerStatus } from "./api";
import { Check, Dialog, ErrorText, Field, useAction } from "./ui";

export const balances: Record<BackendInput["balance"], { title: string; hint: string }> = {
  roundrobin: { title: "Round robin", hint: "Each server in turn. Right for most services." },
  leastconn: {
    title: "Least connections",
    hint: "The server with the fewest open connections. Good for long connections, such as WebSockets.",
  },
  random: { title: "Random", hint: "The less busy of two random servers. Good for many servers." },
  source: { title: "Client address", hint: "The same client gets the same server. For apps that keep sessions in memory." },
  uri: { title: "URL", hint: "The same URL gets the same server. Good for caches." },
};

const statusTitles: Record<ServerStatus["status"], string> = {
  up: "Up",
  down: "Down",
  unresolved: "Name not found",
  drain: "Draining",
  maintenance: "Maintenance",
  unknown: "Checking",
};

const states: Record<NonNullable<Server["state"]>, string> = { active: "Active", drain: "Drain", maintenance: "Maintenance" };

/** Every server of a backend with its live state. */
export function Servers({ backend, service, status, action }: { backend: Backend; service?: number; status: Data["status"]; action?: (index: number) => ReactNode }) {
  const entries = status.filter((s) => s.backend_id === backend.id);
  // A disabled service has no entry of its own.
  const live = (entries.find((s) => s.service_id === service) ?? entries[0])?.servers;
  return (
    <ul className="servers">
      {backend.servers.map((server, i) => {
        const state = live?.[i]?.status ?? "unknown";
        return (
          <li key={i} className={state}>
            <span className="address">
              {server.address.includes(":") ? `[${server.address}]` : server.address}:{server.port}
            </span>
            {server.tls && <span className="weight">HTTPS</span>}
            {backend.servers.length > 1 && server.weight !== 1 && <span className="weight">×{server.weight}</span>}
            <span className="state">{statusTitles[state]}</span>
            {!!live?.[i]?.sessions && <span className="weight">{live[i].sessions} open</span>}
            {action?.(i)}
          </li>
        );
      })}
    </ul>
  );
}

export function Backends({ hosts, services, backends, status, reload }: Data) {
  const setState = useAction();
  const [editing, setEditing] = useState<Backend | "new">();
  const [deleting, setDeleting] = useState<Backend>();
  return (
    <>
      <div className="title">
        <h1>Backends</h1>
        <button className="primary" onClick={() => setEditing("new")}>
          Add backend
        </button>
      </div>
      <ErrorText>{setState.error}</ErrorText>
      {backends.length === 0 && <p className="empty">A backend is a group of servers that hosts and TCP services send traffic to. You have none yet.</p>}
      <ul className="routes">
        {backends.map((backend) => {
          const linked = <T extends { backend_id: number }>(list: T[]) => list.filter((x) => x.backend_id === backend.id);
          const users = [...linked(hosts).flatMap((h) => h.domains), ...linked(services).map((s) => s.name)];
          return (
            <li key={backend.id}>
              <div className="from">
                <strong>{backend.name}</strong>
                <span className="quiet">{balances[backend.balance].title}</span>
                <span className="quiet">{users.length ? `Used by ${users.join(", ")}` : "Not used yet"}</span>
              </div>
              <Servers
                backend={backend}
                status={status}
                action={(index) => (
                  <select
                    className="small"
                    aria-label={`State of ${backend.servers[index]?.address}`}
                    title="Drain: only visitors with a cookie for this server still get there. Maintenance: nobody does."
                    value={backend.servers[index]?.state}
                    disabled={setState.busy}
                    onChange={(e) =>
                      void setState.run(async () => {
                        const state = e.target.value as Server["state"];
                        await api.saveBackend({ ...backend, servers: backend.servers.map((s, i) => (i === index ? { ...s, state } : s)) }, backend.id);
                        await reload();
                      })
                    }
                  >
                    {Object.entries(states).map(([value, title]) => (
                      <option key={value} value={value}>
                        {title}
                      </option>
                    ))}
                  </select>
                )}
              />
              <div className="row-actions">
                <button onClick={() => setEditing(backend)} aria-label={`Edit ${backend.name}`}>
                  Edit
                </button>
                <button
                  onClick={() => setDeleting(backend)}
                  aria-label={`Delete ${backend.name}`}
                  disabled={users.length > 0}
                  title={users.length ? "Something still uses this backend" : undefined}
                >
                  Delete
                </button>
              </div>
            </li>
          );
        })}
      </ul>
      {editing && (
        <BackendDialog backend={editing === "new" ? undefined : editing} onClose={() => setEditing(undefined)} reload={reload} />
      )}
      {deleting && (
        <Dialog
          title={`Delete ${deleting.name}?`}
          submit="Delete"
          danger
          onClose={() => setDeleting(undefined)}
          onSubmit={async () => {
            await api.deleteBackend(deleting.id);
            await reload();
          }}
        >
          <p>You can bring it back from the history.</p>
        </Dialog>
      )}
    </>
  );
}

function BackendDialog({ backend, onClose, reload }: { backend?: Backend; onClose: () => void; reload: Data["reload"] }) {
  const [draft, setDraft] = useState(() => (backend ? toDraft(backend) : emptyDraft()));
  return (
    <Dialog
      title={backend ? `Edit ${backend.name}` : "Add backend"}
      submit={backend ? "Save" : "Add"}
      onClose={onClose}
      onSubmit={async () => {
        await api.saveBackend(fromDraft(draft), backend?.id);
        await reload();
      }}
    >
      <BackendFields draft={draft} onChange={setDraft} />
    </Dialog>
  );
}

// --- Form -------------------------------------------------------------------

/** What the form holds. Numbers are text, so a field can be empty while typing. */
export type Draft = {
  name: string;
  balance: BackendInput["balance"];
  sticky: boolean;
  checkPath: string;
  advanced: string;
  servers: { key: number; address: string; port: string; weight: string; tls: boolean; verify: boolean; state: Server["state"] }[];
};

let lastKey = 0;
const emptyServer = () => ({ key: ++lastKey, address: "", port: "", weight: "1", tls: false, verify: true, state: "active" as const });
export const emptyDraft = (): Draft => ({ name: "", balance: "roundrobin", sticky: false, checkPath: "", advanced: "", servers: [emptyServer()] });

const toDraft = (b: Backend): Draft => ({
  name: b.name,
  balance: b.balance,
  sticky: b.sticky,
  checkPath: b.check_path,
  advanced: b.advanced,
  servers: b.servers.map((s) => ({ key: ++lastKey, address: s.address, port: String(s.port), weight: String(s.weight), tls: !!s.tls, verify: !s.tls_skip_verify, state: s.state })),
});

export const fromDraft = (d: Draft): BackendInput => ({
  name: d.name,
  balance: d.balance,
  sticky: d.sticky,
  check_path: d.checkPath.trim(),
  advanced: d.advanced,
  servers: d.servers.map(
    (s): Server => ({
      address: s.address,
      port: Number(s.port),
      weight: Number(s.weight),
      tls: s.tls,
      tls_skip_verify: s.tls && !s.verify,
      state: s.state,
    }),
  ),
});

/** Splits a pasted "http://10.0.0.5:8080/" or "app:8080" into its parts. */
export function splitAddress(text: string): { address: string; port?: string; tls?: boolean } {
  const match = /^(?:(https?):\/\/)?(\[[0-9a-f:.]+\]|[^\s/:[\]]+)(?::(\d+))?\/?$/i.exec(text.trim());
  if (!match) return { address: text.trim() };
  const [, scheme, address = "", port] = match;
  const tls = scheme && scheme.toLowerCase() === "https";
  return {
    address: address.replace(/^\[|\]$/g, ""),
    ...(port || scheme ? { port: port ?? (tls ? "443" : "80") } : {}),
    ...(scheme ? { tls: !!tls } : {}),
  };
}

/** What to send for a chosen backend. 0 stands for a new one. */
export const backendInput = (id: number, draft: Draft, fallbackName: string) =>
  id ? { backend_id: id } : { backend: fromDraft({ ...draft, name: draft.name.trim() || fallbackName }) };

export function BackendChoice({
  backends,
  value,
  onChange,
  draft,
  onDraft,
  ...rest
}: {
  backends: Backend[];
  value: number;
  onChange: (id: number) => void;
  draft: Draft;
  onDraft: (d: Draft) => void;
  namePlaceholder: string;
  tcp?: boolean;
}) {
  return (
    <>
      <Field label="Send traffic to">
        {(p) => (
          <select {...p} value={value} onChange={(e) => onChange(Number(e.target.value))}>
            <option value={0}>A new backend</option>
            {backends.map((b) => (
              <option key={b.id} value={b.id}>
                {b.name}
              </option>
            ))}
          </select>
        )}
      </Field>
      {value === 0 && <BackendFields draft={draft} onChange={onDraft} {...rest} />}
    </>
  );
}

/** With tcp, it leaves out what only works for HTTP. */
function BackendFields({
  draft,
  onChange,
  namePlaceholder,
  tcp,
}: {
  draft: Draft;
  onChange: (d: Draft) => void;
  namePlaceholder?: string;
  tcp?: boolean;
}) {
  const change = (key: number, part: Partial<Draft["servers"][number]>) =>
    onChange({ ...draft, servers: draft.servers.map((s) => (s.key === key ? { ...s, ...part } : s)) });
  const several = draft.servers.length > 1;
  return (
    <>
      <Field label="Backend name">
        {(p) => (
          <input
            {...p}
            value={draft.name}
            onChange={(e) => onChange({ ...draft, name: e.target.value })}
            required={!namePlaceholder}
            placeholder={namePlaceholder}
            maxLength={100}
            autoComplete="off"
          />
        )}
      </Field>
      <fieldset>
        <legend>Servers</legend>
        <p className="hint">
          With host networking, container names do not work. Publish the container's port and use an address such as{" "}
          <code>127.0.0.1:8080</code>.
        </p>
        {draft.servers.map((server, i) => (
          <div className={several ? "server several" : "server"} key={server.key}>
            <label>
              <span>Address</span>
              <input
                value={server.address}
                onChange={(e) => change(server.key, { address: e.target.value })}
                onBlur={() => {
                  change(server.key, splitAddress(server.address));
                }}
                required
                placeholder="192.168.1.20"
                autoComplete="off"
                autoCapitalize="none"
                spellCheck={false}
              />
            </label>
            <label>
              <span>Port</span>
              <input
                type="number"
                min={1}
                max={65535}
                value={server.port}
                onChange={(e) => change(server.key, { port: e.target.value })}
                required
                placeholder="8080"
              />
            </label>
            {several && (
              <>
                <label>
                  <span>Weight</span>
                  <input
                    type="number"
                    min={1}
                    max={256}
                    value={server.weight}
                    onChange={(e) => change(server.key, { weight: e.target.value })}
                    required
                  />
                </label>
                <button
                  type="button"
                  aria-label={`Remove server ${i + 1}`}
                  onClick={() => onChange({ ...draft, servers: draft.servers.filter((s) => s.key !== server.key) })}
                >
                  Remove
                </button>
              </>
            )}
            {!tcp && (
              <div className="checks">
                <Check label="The server speaks HTTPS" checked={server.tls} onChange={(tls) => change(server.key, { tls })} />
                {server.tls && (
                  <Check label="Accept a self-signed certificate" checked={!server.verify} onChange={(accept) => change(server.key, { verify: !accept })} />
                )}
              </div>
            )}
          </div>
        ))}
        <button type="button" onClick={() => onChange({ ...draft, servers: [...draft.servers, emptyServer()] })}>
          Add server
        </button>
        {several && <p className="hint">A server with weight 2 gets twice the traffic of one with weight 1.</p>}
      </fieldset>
      <Field label="Load balancing" hint={several ? balances[draft.balance].hint : "Matters once there is more than one server."}>
        {(p) => (
          <select {...p} value={draft.balance} onChange={(e) => onChange({ ...draft, balance: e.target.value as Draft["balance"] })}>
            {Object.entries(balances).filter(([value]) => !tcp || value !== "uri").map(([value, { title }]) => (
              <option key={value} value={value}>
                {title}
              </option>
            ))}
          </select>
        )}
      </Field>
      {!tcp && (
        <>
          <Field label="Health check path" hint="For example /health. A server is up if it answers with a status from 200 to 399. Leave it empty to only check that the port is open.">
            {(p) => (
              <input
                {...p}
                value={draft.checkPath}
                onChange={(e) => onChange({ ...draft, checkPath: e.target.value })}
                pattern="\s*/\S*\s*"
                title="A path that starts with /"
                autoComplete="off"
                autoCapitalize="none"
                spellCheck={false}
              />
            )}
          </Field>
          {several && (
            <div className="checks">
              <Check
                label="Keep each visitor on one server"
                hint="With a cookie. For apps that keep sessions in memory."
                checked={draft.sticky}
                onChange={(sticky) => onChange({ ...draft, sticky })}
              />
            </div>
          )}
          <details open={!!draft.advanced || undefined}>
            <summary>More HAProxy lines</summary>
            <div className="stack">
              <Field
                label="Lines for this backend"
                hint={
                  <>
                    For headers, paths, timeouts and compression, such as <code>timeout server 5m</code>. Lines that open ports, read files or
                    run code are refused.
                  </>
                }
              >
                {(p) => (
                  <textarea
                    {...p}
                    className="pem"
                    rows={4}
                    value={draft.advanced}
                    onChange={(e) => onChange({ ...draft, advanced: e.target.value })}
                    placeholder={"http-request set-header X-Example 'some value'"}
                    autoCapitalize="none"
                    spellCheck={false}
                  />
                )}
              </Field>
            </div>
          </details>
        </>
      )}
    </>
  );
}
