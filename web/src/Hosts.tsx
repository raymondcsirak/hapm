import { useState } from "react";
import type { Data } from "./App";
import { api, type Backend, type Host } from "./api";
import { BackendFields, balances, emptyDraft, fromDraft, Servers } from "./Backends";
import { Dialog, Field, message } from "./ui";

export function Hosts(data: Data) {
  const { hosts, backends, status, reload } = data;
  const [editing, setEditing] = useState<Host | "new">();
  const [deleting, setDeleting] = useState<Host>();
  return (
    <>
      <div className="title">
        <h1>Hosts</h1>
        <button className="primary" onClick={() => setEditing("new")}>
          Add host
        </button>
      </div>
      {hosts.length === 0 && (
        <p className="empty">A host sends the visitors of a domain to your servers. Add one, and it is live at once.</p>
      )}
      <ul className="routes">
        {hosts.map((host) => {
          const backend = backends.find((b) => b.id === host.backend_id);
          return (
            <li key={host.id} className={host.enabled ? undefined : "off"}>
              <div className="from">
                {host.domains.map((d) =>
                  d.startsWith("*") || !host.enabled ? (
                    <strong key={d}>{d}</strong>
                  ) : (
                    <a key={d} href={`http://${d}`} target="_blank" rel="noreferrer">
                      {d}
                    </a>
                  ),
                )}
                {backend && (
                  <span className="quiet">
                    {backend.name}
                    {backend.servers.length > 1 && `, ${balances[backend.balance].title.toLowerCase()}`}
                  </span>
                )}
              </div>
              {backend && <Servers backend={backend} status={status} />}
              <div className="row-actions">
                <Toggle host={host} reload={reload} />
                <button onClick={() => setEditing(host)} aria-label={`Edit ${host.domains[0]}`}>
                  Edit
                </button>
                <button onClick={() => setDeleting(host)} aria-label={`Delete ${host.domains[0]}`}>
                  Delete
                </button>
              </div>
            </li>
          );
        })}
      </ul>
      {editing && (
        <HostDialog host={editing === "new" ? undefined : editing} backends={backends} onClose={() => setEditing(undefined)} reload={reload} />
      )}
      {deleting && (
        <Dialog
          title={`Delete ${deleting.domains[0]}?`}
          submit="Delete"
          danger
          onClose={() => setDeleting(undefined)}
          onSubmit={async () => {
            await api.deleteHost(deleting.id);
            await reload();
          }}
        >
          <p>Visitors get a 404 page from then on. The backend stays, and you can bring the host back from the history.</p>
        </Dialog>
      )}
    </>
  );
}

function Toggle({ host, reload }: { host: Host; reload: Data["reload"] }) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  return (
    <label className="toggle" title={error || undefined}>
      <input
        type="checkbox"
        role="switch"
        aria-label={`${host.domains[0]} is on`}
        checked={host.enabled}
        disabled={busy}
        onChange={async () => {
          setBusy(true);
          setError("");
          try {
            await api.saveHost({ domains: host.domains, backend_id: host.backend_id, enabled: !host.enabled }, host.id);
            await reload();
          } catch (e) {
            setError(message(e));
          } finally {
            setBusy(false);
          }
        }}
      />
      {error ? <span role="alert">Failed: {error}</span> : host.enabled ? "On" : "Off"}
    </label>
  );
}

function HostDialog({ host, backends, onClose, reload }: { host?: Host; backends: Backend[]; onClose: () => void; reload: Data["reload"] }) {
  const [domains, setDomains] = useState(host?.domains.join("\n") ?? "");
  // 0 stands for a new backend.
  const [backendId, setBackendId] = useState(host?.backend_id ?? 0);
  const [draft, setDraft] = useState(emptyDraft);
  const names = domains.split(/[\s,]+/).filter(Boolean);
  return (
    <Dialog
      title={host ? `Edit ${host.domains[0]}` : "Add host"}
      submit={host ? "Save" : "Add"}
      onClose={onClose}
      onSubmit={async () => {
        const target = backendId
          ? { backend_id: backendId }
          : { backend: fromDraft({ ...draft, name: draft.name.trim() || (names[0] ?? "").toLowerCase() }) };
        await api.saveHost({ domains: names, enabled: host?.enabled ?? true, ...target }, host?.id);
        await reload();
      }}
    >
      <Field label="Domains" hint="One per line. *.example.com matches one level, such as app.example.com.">
        {(p) => (
          <textarea
            {...p}
            rows={Math.max(2, domains.split("\n").length)}
            value={domains}
            onChange={(e) => setDomains(e.target.value)}
            required
            placeholder="app.example.com"
            autoFocus
            autoCapitalize="none"
            spellCheck={false}
          />
        )}
      </Field>
      <Field label="Send traffic to">
        {(p) => (
          <select {...p} value={backendId} onChange={(e) => setBackendId(Number(e.target.value))}>
            <option value={0}>A new backend</option>
            {backends.map((b) => (
              <option key={b.id} value={b.id}>
                {b.name}
              </option>
            ))}
          </select>
        )}
      </Field>
      {backendId === 0 && <BackendFields draft={draft} onChange={setDraft} namePlaceholder={names[0]?.toLowerCase() ?? "Same as the domain"} />}
    </Dialog>
  );
}
