import { useEffect, useState } from "react";
import type { Data } from "./App";
import { api, type Certificate, type DNSAccount, type DNSProvider } from "./api";
import { Dialog, ErrorText, Field, useAction } from "./ui";

const date = new Intl.DateTimeFormat(undefined, { dateStyle: "medium" });

/** Splits what someone typed or pasted into domains. */
export const splitDomains = (text: string) => text.toLowerCase().split(/[\s,]+/).filter(Boolean);

/** Whether a certificate is valid for a domain. A wildcard matches one level. */
export const covers = (c: Certificate, domain: string) =>
  c.domains.includes(domain) || (!domain.startsWith("*") && c.domains.includes(domain.replace(/^[^.]*/, "*")));

export const expiresSoon = (c: Certificate) => !!c.expires_at && Date.parse(c.expires_at) - Date.now() < 14 * 86_400_000;

export function CertificateState({ certificate: c }: { certificate: Certificate }) {
  if (c.status === "pending") return <span className="state wait">Requesting the certificate…</span>;
  if (c.status === "failed") return <span className="state bad">No certificate yet</span>;
  if (!c.expires_at) return null;
  const expired = Date.parse(c.expires_at) < Date.now();
  return (
    <span className={`state ${expired ? "bad" : expiresSoon(c) ? "wait" : "good"}`}>
      {expired ? "Expired on" : "Valid until"} {date.format(new Date(c.expires_at))}
    </span>
  );
}

export function Certificates(data: Data) {
  const { hosts, certificates, dnsAccounts, reload } = data;
  const [open, setOpen] = useState<"request" | "upload" | "account">();
  const [replacing, setReplacing] = useState<Certificate>();
  const [deleting, setDeleting] = useState<Certificate>();
  const [editingAccount, setEditingAccount] = useState<DNSAccount>();
  const [deletingAccount, setDeletingAccount] = useState<DNSAccount>();
  const retry = useAction();
  const close = () => {
    setOpen(undefined);
    setReplacing(undefined);
    setEditingAccount(undefined);
  };
  return (
    <>
      <div className="title">
        <h1>Certificates</h1>
        <div className="row-actions">
          <button onClick={() => setOpen("upload")}>Upload certificate</button>
          <button className="primary" onClick={() => setOpen("request")}>
            Request certificate
          </button>
        </div>
      </div>
      <ErrorText>{retry.error}</ErrorText>
      {certificates.length === 0 && (
        <p className="empty">
          You have no certificates. The easiest way to get one is to choose HTTPS when you add or edit a host. A host that only you use
          at home can do without.
        </p>
      )}
      <ul className="routes two">
        {certificates.map((c) => {
          const users = hosts.filter((h) => h.certificate_id === c.id);
          const account = dnsAccounts.find((a) => a.id === c.dns_credential_id);
          return (
            <li key={c.id}>
              <div className="from">
                <strong>{c.domains.join(", ")}</strong>
                <CertificateState certificate={c} />
                <span className="quiet">
                  {c.source === "custom" ? "Uploaded" : `Automatic, ${account ? `DNS check with ${account.name}` : "HTTP check"}`}.{" "}
                  {users.length > 0
                    ? `Used by ${users.map((h) => h.domains[0]).join(", ")}.`
                    : c.source === "custom"
                      ? "Not used by any host."
                      : "Not used by any host, so it will not be renewed."}
                </span>
                {c.error && (
                  <details open={c.status === "failed"}>
                    <summary className="error">{c.status === "failed" ? "The last attempt failed" : "The renewal failed"}</summary>
                    <pre>{c.error}</pre>
                    <p className="hint">HAPM tries again by itself, at growing intervals.</p>
                  </details>
                )}
              </div>
              <div className="row-actions">
                {c.source === "acme" && c.error && (
                  <button
                    disabled={retry.busy}
                    onClick={() =>
                      void retry.run(async () => {
                        await api.retryCertificate(c.id);
                        await reload();
                      })
                    }
                  >
                    Try again now
                  </button>
                )}
                {c.source === "custom" && (
                  <button onClick={() => setReplacing(c)} aria-label={`Replace ${c.domains[0]}`}>
                    Replace
                  </button>
                )}
                <button
                  onClick={() => setDeleting(c)}
                  aria-label={`Delete ${c.domains[0]}`}
                  disabled={users.length > 0}
                  title={users.length ? "Hosts still use this certificate" : undefined}
                >
                  Delete
                </button>
              </div>
            </li>
          );
        })}
      </ul>

      <div className="title section">
        <h2>DNS accounts</h2>
        <button onClick={() => setOpen("account")}>Add DNS account</button>
      </div>
      {dnsAccounts.length === 0 && (
        <p className="empty">
          With an account at your DNS provider, HAPM can get certificates for wildcards such as *.example.com, and for hosts that are not
          reachable from the internet.
        </p>
      )}
      <ul className="routes two">
        {dnsAccounts.map((a) => (
          <li key={a.id}>
            <div className="from">
              <strong>{a.name}</strong>
              <span className="quiet">{a.fields.join(", ")}</span>
            </div>
            <div className="row-actions">
              <button onClick={() => setEditingAccount(a)} aria-label={`Edit ${a.name}`}>
                Edit
              </button>
              <button
                onClick={() => setDeletingAccount(a)}
                aria-label={`Delete ${a.name}`}
                disabled={certificates.some((c) => c.dns_credential_id === a.id)}
              >
                Delete
              </button>
            </div>
          </li>
        ))}
      </ul>

      {open === "request" && <RequestDialog accounts={dnsAccounts} onClose={close} reload={reload} />}
      {(open === "upload" || replacing) && <UploadDialog replacing={replacing} onClose={close} reload={reload} />}
      {(open === "account" || editingAccount) && <AccountDialog account={editingAccount} onClose={close} reload={reload} />}
      {deleting && (
        <Dialog
          title={`Delete the certificate for ${deleting.domains[0]}?`}
          submit="Delete"
          danger
          onClose={() => setDeleting(undefined)}
          onSubmit={async () => {
            await api.deleteCertificate(deleting.id);
            await reload();
          }}
        >
          <p>This also deletes its private key. The history cannot bring it back.</p>
        </Dialog>
      )}
      {deletingAccount && (
        <Dialog
          title={`Delete ${deletingAccount.name}?`}
          submit="Delete"
          danger
          onClose={() => setDeletingAccount(undefined)}
          onSubmit={async () => {
            await api.deleteDNSAccount(deletingAccount.id);
            await reload();
          }}
        >
          <p>HAPM forgets its settings. Nothing changes at the DNS provider.</p>
        </Dialog>
      )}
    </>
  );
}

/** 0 is the HTTP check. Otherwise it is the ID of a DNS account. */
export type Check = number;
export const checkInput = (check: Check) =>
  check ? { challenge: "dns-01" as const, dns_credential_id: check } : { challenge: "http-01" as const };

export function CheckField({ domains, accounts, value, onChange }: { domains: string[]; accounts: DNSAccount[]; value: Check; onChange: (c: Check) => void }) {
  const wildcard = domains.some((d) => d.startsWith("*"));
  const first = accounts[0]?.id;
  useEffect(() => {
    if (wildcard && value === 0 && first) onChange(first);
  }, [wildcard, value, first, onChange]);
  return (
    <Field
      label="How to prove that the domain is yours"
      hint={
        wildcard && !first
          ? "A wildcard needs a DNS check. Add a DNS account on the Certificates page first."
          : value
            ? "HAPM adds a DNS record for a moment. The host does not have to be reachable from the internet."
            : "The domain must point to this machine, and port 80 must be reachable from the internet."
      }
    >
      {(p) => (
        <select {...p} value={value} onChange={(e) => onChange(Number(e.target.value))}>
          <option value={0} disabled={wildcard}>
            HTTP check
          </option>
          {accounts.map((a) => (
            <option key={a.id} value={a.id}>
              DNS check with {a.name}
            </option>
          ))}
        </select>
      )}
    </Field>
  );
}

type DialogProps = { onClose: () => void; reload: Data["reload"] };

function RequestDialog({ accounts, onClose, reload }: DialogProps & { accounts: DNSAccount[] }) {
  const [domains, setDomains] = useState("");
  const [check, setCheck] = useState<Check>(0);
  return (
    <Dialog
      title="Request certificate"
      submit="Request"
      onClose={onClose}
      onSubmit={async () => {
        await api.requestCertificate({ domains: splitDomains(domains), ...checkInput(check) });
        await reload();
      }}
    >
      <p>
        From Let's Encrypt, free of charge. By requesting it, you agree to{" "}
        <a href="https://letsencrypt.org/repository/" target="_blank" rel="noreferrer">
          their terms
        </a>
        .
      </p>
      <Field label="Domains" hint="One per line. All of them share this certificate.">
        {(p) => (
          <textarea {...p} rows={2} value={domains} onChange={(e) => setDomains(e.target.value)} required autoFocus autoCapitalize="none" spellCheck={false} />
        )}
      </Field>
      <CheckField domains={splitDomains(domains)} accounts={accounts} value={check} onChange={setCheck} />
    </Dialog>
  );
}

function UploadDialog({ replacing, onClose, reload }: DialogProps & { replacing?: Certificate }) {
  const [certificate, setCertificate] = useState("");
  const [key, setKey] = useState("");
  return (
    <Dialog
      title={replacing ? `Replace the certificate for ${replacing.domains[0]}` : "Upload certificate"}
      submit={replacing ? "Replace" : "Upload"}
      onClose={onClose}
      onSubmit={async () => {
        await api.uploadCertificate({ certificate, private_key: key }, replacing?.id);
        await reload();
      }}
    >
      <PEMField label="Certificate" hint="The full chain, with your certificate first." value={certificate} onChange={setCertificate} />
      <PEMField label="Private key" hint="Without a password. HAPM stores it encrypted." value={key} onChange={setKey} />
    </Dialog>
  );
}

function PEMField({ label, hint, value, onChange }: { label: string; hint: string; value: string; onChange: (v: string) => void }) {
  return (
    <Field label={label} hint={hint}>
      {(p) => (
        <>
          <textarea
            {...p}
            className="pem"
            rows={4}
            value={value}
            onChange={(e) => onChange(e.target.value)}
            required
            placeholder={`-----BEGIN ${label.toUpperCase()}-----`}
            autoComplete="off"
            spellCheck={false}
          />
          <input
            type="file"
            aria-label={`${label} file`}
            onChange={async (e) => {
              const file = e.target.files?.[0];
              if (file) onChange(await file.text());
            }}
          />
        </>
      )}
    </Field>
  );
}

function AccountDialog({ account, onClose, reload }: DialogProps & { account?: DNSAccount }) {
  const [providers, setProviders] = useState<DNSProvider[]>([]);
  const [name, setName] = useState(account?.name ?? "");
  const [code, setCode] = useState(account?.provider ?? "");
  const [values, setValues] = useState<Record<string, string>>({});
  const loading = useAction();
  useEffect(() => void loading.run(async () => setProviders(await api.dnsProviders())), []);
  const provider = providers.find((p) => p.code === code);
  const fields = (optional: boolean) =>
    provider?.fields
      .filter((f) => f.optional === optional)
      .map((f) => (
        <Field key={f.name} label={f.description || f.name} hint={f.name}>
          {(p) => (
            <input
              {...p}
              type={/KEY|TOKEN|SECRET|PASS/.test(f.name) ? "password" : "text"}
              value={values[f.name] ?? ""}
              onChange={(e) => setValues({ ...values, [f.name]: e.target.value })}
              autoComplete="new-password"
              autoCapitalize="none"
              spellCheck={false}
            />
          )}
        </Field>
      ));
  return (
    <Dialog
      title={account ? `Edit ${account.name}` : "Add DNS account"}
      submit={account ? "Save" : "Add"}
      onClose={onClose}
      onSubmit={async () => {
        const config = Object.fromEntries(Object.entries(values).filter(([, v]) => v));
        await api.saveDNSAccount({ name: name.trim() || (provider?.name ?? ""), provider: code, config }, account?.id);
        await reload();
      }}
    >
      <ErrorText>{loading.error}</ErrorText>
      <Field label="Provider">
        {(p) => (
          <select
            {...p}
            value={code}
            required
            onChange={(e) => {
              setCode(e.target.value);
              setValues({});
            }}
          >
            <option value="">Choose one</option>
            {providers.map((p) => (
              <option key={p.code} value={p.code}>
                {p.name}
              </option>
            ))}
          </select>
        )}
      </Field>
      <Field label="Name">
        {(p) => <input {...p} value={name} onChange={(e) => setName(e.target.value)} placeholder={provider?.name} maxLength={100} autoComplete="off" />}
      </Field>
      {provider && (
        <>
          <p className="hint">
            {account && "Saved settings are not shown. Fill them in again to change this account. "}
            Many providers offer several ways to log in, so not every field is needed. See the{" "}
            <a href={provider.url} target="_blank" rel="noreferrer">
              notes for {provider.name}
            </a>
            .
          </p>
          {fields(false)}
          {provider.fields.some((f) => f.optional) && (
            <details>
              <summary>More settings</summary>
              <div className="stack">{fields(true)}</div>
            </details>
          )}
        </>
      )}
    </Dialog>
  );
}
