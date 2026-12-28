import { useState } from "react";
import type { Data } from "./App";
import { api, type Backend, type BackendInput, type Server, type ServerStatus } from "./api";
import { Check, Dialog, Field } from "./ui";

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
  maintenance: "Maintenance",
  unknown: "Checking",
};

/** Every server of a backend with its live state. */
export function Servers({ backend, status }: { backend: Backend; status: Data["status"] }) {
  const live = status.find((s) => s.backend_id === backend.id)?.servers;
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
          </li>
        );
      })}
    </ul>
  );
}

export function Backends({ hosts, backends, status, reload }: Data) {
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
      {backends.length === 0 && <p className="empty">A backend is a group of servers that hosts send traffic to. You have none yet.</p>}
      <ul className="routes">
        {backends.map((backend) => {
          const domains = hosts.filter((h) => h.backend_id === backend.id).flatMap((h) => h.domains);
          return (
            <li key={backend.id}>
              <div className="from">
                <strong>{backend.name}</strong>
                <span className="quiet">{balances[backend.balance].title}</span>
                <span className="quiet">{domains.length ? `Used by ${domains.join(", ")}` : "Not used by any host"}</span>
              </div>
              <Servers backend={backend} status={status} />
              <div className="row-actions">
                <button onClick={() => setEditing(backend)} aria-label={`Edit ${backend.name}`}>
                  Edit
                </button>
                <button
                  onClick={() => setDeleting(backend)}
                  aria-label={`Delete ${backend.name}`}
                  disabled={domains.length > 0}
                  title={domains.length ? "Hosts still use this backend" : undefined}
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
  servers: { key: number; address: string; port: string; weight: string; tls: boolean; verify: boolean }[];
};

let lastKey = 0;
const emptyServer = () => ({ key: ++lastKey, address: "", port: "", weight: "1", tls: false, verify: true });
export const emptyDraft = (): Draft => ({ name: "", balance: "roundrobin", servers: [emptyServer()] });

const toDraft = (b: Backend): Draft => ({
  name: b.name,
  balance: b.balance,
  servers: b.servers.map((s) => ({ key: ++lastKey, address: s.address, port: String(s.port), weight: String(s.weight), tls: !!s.tls, verify: !s.tls_skip_verify })),
});

export const fromDraft = (d: Draft): BackendInput => ({
  name: d.name,
  balance: d.balance,
  servers: d.servers.map(
    (s): Server => ({ address: s.address, port: Number(s.port), weight: Number(s.weight), tls: s.tls, tls_skip_verify: s.tls && !s.verify }),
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

export function BackendFields({ draft, onChange, namePlaceholder }: { draft: Draft; onChange: (d: Draft) => void; namePlaceholder?: string }) {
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
            <div className="checks">
              <Check label="The server speaks HTTPS" checked={server.tls} onChange={(tls) => change(server.key, { tls })} />
              {server.tls && (
                <Check label="Accept a self-signed certificate" checked={!server.verify} onChange={(accept) => change(server.key, { verify: !accept })} />
              )}
            </div>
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
            {Object.entries(balances).map(([value, { title }]) => (
              <option key={value} value={value}>
                {title}
              </option>
            ))}
          </select>
        )}
      </Field>
    </>
  );
}
