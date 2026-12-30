import { useEffect, useState } from "react";
import { api, type Certificate, type DNSAccount } from "./api";
import { expiresSoon, splitDomains } from "./model";
import { reload, useStore } from "./store";
import { Dialog, ErrorText, Field, useAction } from "./ui";

const date = new Intl.DateTimeFormat(undefined, { dateStyle: "medium" });

/** Whether a certificate is valid for a domain. A wildcard matches one level. */
export const covers = (c: Certificate, domain: string) =>
  c.domains.includes(domain) || (!domain.startsWith("*") && c.domains.includes(domain.replace(/^[^.]*/, "*")));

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

export function Certificates() {
  const { apps, certificates, dnsAccounts } = useStore();
  const hosts = apps.flatMap((a) => a.hosts);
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
      <div className="title top">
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
        <p className="glass block empty">
          You have no certificates. The easiest way to get one is to open an app, click a web address on its map and choose a new
          certificate. An address that only you use at home can do without.
        </p>
      )}
      <ul className="glass block rows">
        {certificates.map((c) => {
          const users = hosts.filter((h) => h.certificate_id === c.id);
          const account = dnsAccounts.find((a) => a.id === c.dns_credential_id);
          return (
            <li key={c.id}>
              <div className="from">
                <strong>{c.domains.join(", ")}</strong>
                <CertificateState certificate={c} />
                <span className="quiet">
                  {c.source === "custom" ? "Uploaded" : `Automatic, ${account ? `DNS check with ${account.name}` : c.challenge === "tls-alpn-01" ? "HTTPS check" : "HTTP check"}`}.{" "}
                  {users.length > 0
                    ? `Used by ${users.map((h) => h.domains[0]).join(", ")}.`
                    : c.source === "custom"
                      ? "Not used by any app."
                      : "Not used by any app, so it will not be renewed."}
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
                  title={users.length ? "Apps still use this certificate" : undefined}
                >
                  Delete
                </button>
              </div>
            </li>
          );
        })}
      </ul>

      <div className="title section">
        <h2>Cloudflare accounts</h2>
        <button onClick={() => setOpen("account")}>Add Cloudflare account</button>
      </div>
      {dnsAccounts.length === 0 && (
        <p className="glass block empty">
          If Cloudflare runs the DNS of your domain, HAPM can use it to get certificates for wildcards such as *.example.com, and for addresses
          that cannot be reached from the internet.
        </p>
      )}
      <ul className="glass block rows">
        {dnsAccounts.map((a) => (
          <li key={a.id}>
            <div className="from">
              <strong>{a.name}</strong>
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

      {open === "request" && <RequestDialog accounts={dnsAccounts} onClose={close} />}
      {(open === "upload" || replacing) && <UploadDialog replacing={replacing} onClose={close} />}
      {(open === "account" || editingAccount) && <AccountDialog account={editingAccount} onClose={close} />}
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
          <p>HAPM forgets its token. Nothing changes at Cloudflare.</p>
        </Dialog>
      )}
    </>
  );
}

/** A challenge that needs no account, or the ID of a Cloudflare account. */
export type Check = "http-01" | "tls-alpn-01" | number;
export const checkInput = (check: Check) =>
  typeof check === "number" ? { challenge: "dns-01" as const, dns_credential_id: check } : { challenge: check };

export function CheckField({ domains, accounts, value, onChange }: { domains: string[]; accounts: DNSAccount[]; value: Check; onChange: (c: Check) => void }) {
  const wildcard = domains.some((d) => d.startsWith("*"));
  const first = accounts[0]?.id;
  const dns = typeof value === "number";
  useEffect(() => {
    if (wildcard && !dns && first) onChange(first);
  }, [wildcard, dns, first, onChange]);
  return (
    <Field
      label="How to prove that the domain is yours"
      hint={
        wildcard && !first
          ? "A wildcard needs a DNS check. Add a Cloudflare account on the Certificates page first."
          : dns
            ? "HAPM adds a DNS record at Cloudflare for a moment. The address does not have to be reachable from the internet."
            : value === "http-01"
              ? "The domain must point to this machine, and port 80 must be reachable from the internet."
              : "The domain must point to this machine, and port 443 must be reachable from the internet. It does not work through Cloudflare's proxy."
      }
    >
      {(p) => (
        <select
          {...p}
          value={value}
          onChange={(e) => onChange(e.target.value === "http-01" || e.target.value === "tls-alpn-01" ? e.target.value : Number(e.target.value))}
        >
          <option value="http-01" disabled={wildcard}>
            HTTP check
          </option>
          <option value="tls-alpn-01" disabled={wildcard}>
            HTTPS check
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

function RequestDialog({ accounts, onClose }: { accounts: DNSAccount[]; onClose: () => void }) {
  const [domains, setDomains] = useState("");
  const [check, setCheck] = useState<Check>("http-01");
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

function UploadDialog({ replacing, onClose }: { replacing?: Certificate; onClose: () => void }) {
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

function AccountDialog({ account, onClose }: { account?: DNSAccount; onClose: () => void }) {
  const [name, setName] = useState(account?.name ?? "");
  const [token, setToken] = useState("");
  return (
    <Dialog
      title={account ? `Edit ${account.name}` : "Add Cloudflare account"}
      submit={account ? "Save" : "Add"}
      onClose={onClose}
      onSubmit={async () => {
        await api.saveDNSAccount({ name: name.trim() || "Cloudflare", token }, account?.id);
        await reload();
      }}
    >
      <p>
        Create a token on Cloudflare's{" "}
        <a href="https://dash.cloudflare.com/profile/api-tokens" target="_blank" rel="noreferrer">
          API tokens page
        </a>
        . It needs the permissions Zone / Zone / Read and Zone / DNS / Edit, for only the domains that HAPM should manage.
      </p>
      <Field label="API token" hint={account ? "The saved token is not shown. Fill in a token to change this account." : "HAPM stores it encrypted and does not show it again."}>
        {(p) => (
          <input
            {...p}
            type="password"
            value={token}
            onChange={(e) => setToken(e.target.value)}
            required
            autoFocus
            autoComplete="new-password"
            autoCapitalize="none"
            spellCheck={false}
          />
        )}
      </Field>
      <Field label="Name">
        {(p) => <input {...p} value={name} onChange={(e) => setName(e.target.value)} placeholder="Cloudflare" maxLength={100} autoComplete="off" />}
      </Field>
    </Dialog>
  );
}
