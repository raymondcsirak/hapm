import { useState } from "react";
import type { Data } from "./App";
import { api, type Host } from "./api";
import { BackendFields, balances, emptyDraft, fromDraft, Servers } from "./Backends";
import { CertificateState, CheckField, checkInput, covers, expiresSoon, splitDomains } from "./Certificates";
import { Check, Dialog, Field, message } from "./ui";

export function Hosts(data: Data) {
  const { hosts, backends, certificates, status, reload } = data;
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
          const certificate = certificates.find((c) => c.id === host.certificate_id);
          const secure = certificate?.status === "active";
          return (
            <li key={host.id} className={host.enabled ? undefined : "off"}>
              <div className="from">
                {host.domains.map((d) =>
                  d.startsWith("*") || !host.enabled ? (
                    <strong key={d}>{d}</strong>
                  ) : (
                    <a key={d} href={`${secure ? "https" : "http"}://${d}`} target="_blank" rel="noreferrer">
                      {d}
                    </a>
                  ),
                )}
                {certificate && (!secure || expiresSoon(certificate)) ? (
                  <CertificateState certificate={certificate} />
                ) : (
                  <span className={secure ? "state good" : "quiet"}>{secure ? "HTTPS" : "Plain HTTP"}</span>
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
        <HostDialog {...data} host={editing === "new" ? undefined : editing} onClose={() => setEditing(undefined)} />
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
            await api.saveHost({ ...host, enabled: !host.enabled }, host.id);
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

/** The certificate of a host: none, a new automatic one, or the ID of an existing one. */
type Choice = "none" | "new" | number;

function HostDialog({ host, backends, certificates, dnsAccounts, onClose, reload }: Data & { host?: Host; onClose: () => void }) {
  const [domains, setDomains] = useState(host?.domains.join("\n") ?? "");
  // 0 stands for a new backend.
  const [backendId, setBackendId] = useState(host?.backend_id ?? 0);
  const [draft, setDraft] = useState(emptyDraft);
  const [choice, setChoice] = useState<Choice>(host?.certificate_id || "none");
  const [check, setCheck] = useState(0);
  const [forceHTTPS, setForceHTTPS] = useState(host?.certificate_id ? host.force_https : true);
  const [hsts, setHSTS] = useState(host?.hsts ?? false);
  const names = splitDomains(domains);
  const current = certificates.find((c) => c.id === choice);
  const uncovered = current && names.filter((n) => !covers(current, n));
  return (
    <Dialog
      title={host ? `Edit ${host.domains[0]}` : "Add host"}
      submit={host ? "Save" : "Add"}
      onClose={onClose}
      onSubmit={async () => {
        const target = backendId
          ? { backend_id: backendId }
          : { backend: fromDraft({ ...draft, name: draft.name.trim() || (names[0] ?? "") }) };
        const secure = choice !== "none";
        const https = {
          certificate_id: typeof choice === "number" ? choice : 0,
          ...(choice === "new" ? { certificate: checkInput(check) } : {}),
          force_https: secure && forceHTTPS,
          hsts: secure && forceHTTPS && hsts,
        };
        await api.saveHost({ domains: names, enabled: host?.enabled ?? true, ...target, ...https }, host?.id);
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
      {backendId === 0 && <BackendFields draft={draft} onChange={setDraft} namePlaceholder={names[0] ?? "Same as the domain"} />}
      <Field
        label="HTTPS"
        hint={
          uncovered?.length
            ? `This certificate is not valid for ${uncovered.join(", ")}. Choose a new one from Let's Encrypt.`
            : choice === "none" && "Fine for services that only you reach on your own network. Visitors get plain HTTP."
        }
      >
        {(p) => (
          <select
            {...p}
            value={choice}
            onChange={(e) => setChoice(e.target.value === "none" || e.target.value === "new" ? e.target.value : Number(e.target.value))}
          >
            <option value="none">No certificate</option>
            <option value="new">New certificate from Let's Encrypt</option>
            {certificates.map((c) => (
              <option key={c.id} value={c.id} disabled={c.id !== choice && !names.every((n) => covers(c, n))}>
                {c.domains.join(", ")}
              </option>
            ))}
          </select>
        )}
      </Field>
      {choice === "new" && (
        <>
          <CheckField domains={names} accounts={dnsAccounts} value={check} onChange={setCheck} />
          <p className="hint">
            The host serves plain HTTP until the certificate arrives, usually within a minute. By requesting it, you agree to the{" "}
            <a href="https://letsencrypt.org/repository/" target="_blank" rel="noreferrer">
              terms of Let's Encrypt
            </a>
            .
          </p>
        </>
      )}
      {choice !== "none" && (
        <div className="checks">
          <Check label="Send HTTP visitors to HTTPS" checked={forceHTTPS} onChange={setForceHTTPS} />
          {forceHTTPS && (
            <Check
              label="Tell browsers to use only HTTPS for a year (HSTS)"
              hint="Browsers refuse the site if the certificate goes away. Turn this on once HTTPS works."
              checked={hsts}
              onChange={setHSTS}
            />
          )}
        </div>
      )}
    </Dialog>
  );
}
