import { useState } from "react";
import { AccessField } from "./Access";
import type { Data } from "./App";
import { api, type Host, type Redirect } from "./api";
import { BackendChoice, backendInput, balances, emptyDraft, Servers } from "./Backends";
import { CertificateState, CheckField, checkInput, covers, expiresSoon, splitDomains } from "./Certificates";
import { Check, Dialog, Field, Toggle } from "./ui";

export function Hosts(data: Data) {
  const { hosts, backends, certificates, accessLists, status, reload } = data;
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
          const access = accessLists.find((l) => l.id === host.access_list_id);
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
                {access && <span className="quiet">Limited by {access.name}</span>}
                {backend && (
                  <span className="quiet">
                    {backend.name}
                    {backend.servers.length > 1 && `, ${balances[backend.balance].title.toLowerCase()}`}
                  </span>
                )}
              </div>
              {backend && <Servers backend={backend} status={status} />}
              {host.redirect && (
                <div className="redirect">
                  Redirects to <span className="address">{host.redirect.url}</span>
                </div>
              )}
              <div className="row-actions">
                <Toggle
                  label={`${host.domains[0]} is on`}
                  checked={host.enabled}
                  onChange={async (enabled) => {
                    await api.saveHost({ ...host, enabled }, host.id);
                    await reload();
                  }}
                />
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

/** The certificate of a host: none, a new automatic one, or the ID of an existing one. */
type Choice = "none" | "new" | number;

function HostDialog({ host, backends, certificates, dnsAccounts, accessLists, onClose, reload }: Data & { host?: Host; onClose: () => void }) {
  const [domains, setDomains] = useState(host?.domains.join("\n") ?? "");
  const [backendId, setBackendId] = useState(host?.backend_id ?? 0);
  const [redirect, setRedirect] = useState<Redirect | undefined>(host?.redirect ?? undefined);
  const [accessList, setAccessList] = useState(host?.access_list_id ?? 0);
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
        const secure = choice !== "none";
        const https = {
          certificate_id: typeof choice === "number" ? choice : 0,
          ...(choice === "new" ? { certificate: checkInput(check) } : {}),
          force_https: secure && forceHTTPS,
          hsts: secure && forceHTTPS && hsts,
        };
        const target = redirect ? { redirect } : backendInput(backendId, draft, names[0] ?? "");
        await api.saveHost({ domains: names, enabled: host?.enabled ?? true, ...target, access_list_id: accessList, ...https }, host?.id);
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
      <Field label="Visitors get">
        {(p) => (
          <select
            {...p}
            value={redirect ? "redirect" : "backend"}
            onChange={(e) => setRedirect(e.target.value === "redirect" ? { url: "", code: 302, keep_path: false } : undefined)}
          >
            <option value="backend">The answer of your servers</option>
            <option value="redirect">A redirect to another address</option>
          </select>
        )}
      </Field>
      {redirect ? (
        <RedirectFields value={redirect} onChange={setRedirect} />
      ) : (
        <BackendChoice
          backends={backends}
          value={backendId}
          onChange={setBackendId}
          draft={draft}
          onDraft={setDraft}
          namePlaceholder={names[0] ?? "Same as the domain"}
        />
      )}
      <AccessField lists={accessLists} value={accessList} onChange={setAccessList} />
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

function RedirectFields({ value, onChange }: { value: Redirect; onChange: (r: Redirect) => void }) {
  return (
    <>
      <Field label="Address">
        {(p) => (
          <input
            {...p}
            type="url"
            value={value.url}
            onChange={(e) => onChange({ ...value, url: e.target.value })}
            required
            placeholder="https://www.example.com"
            autoComplete="off"
          />
        )}
      </Field>
      <Check
        label="Keep the path"
        hint="A visitor of /photos?page=2 then lands on /photos?page=2 there."
        checked={value.keep_path}
        onChange={(keep_path) => onChange({ ...value, keep_path })}
      />
      <Field label="Kind" hint={value.code === 301 || value.code === 308 ? "Browsers remember this, even after you change it here." : false}>
        {(p) => (
          <select {...p} value={value.code} onChange={(e) => onChange({ ...value, code: Number(e.target.value) as Redirect["code"] })}>
            <option value={302}>Temporary (302)</option>
            <option value={301}>Permanent (301)</option>
            <option value={307}>Temporary, also for forms and APIs (307)</option>
            <option value={308}>Permanent, also for forms and APIs (308)</option>
          </select>
        )}
      </Field>
    </>
  );
}
