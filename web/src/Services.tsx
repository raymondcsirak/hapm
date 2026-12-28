import { useState } from "react";
import { AccessField } from "./Access";
import type { Data } from "./App";
import { api, type Service } from "./api";
import { BackendChoice, backendInput, emptyDraft, Servers } from "./Backends";
import { splitDomains } from "./Certificates";
import { Check, Dialog, Field, Toggle } from "./ui";

export function Services(data: Data) {
  const { services, backends, accessLists, status, reload } = data;
  const [editing, setEditing] = useState<Service | "new">();
  const [deleting, setDeleting] = useState<Service>();
  return (
    <>
      <div className="title">
        <h1>TCP services</h1>
        <button className="primary" onClick={() => setEditing("new")}>
          Add service
        </button>
      </div>
      {services.length === 0 && (
        <p className="empty">
          A TCP service passes connections on without looking inside. Use it for databases, SSH, MQTT or game servers, or to let a server
          handle its own HTTPS.
        </p>
      )}
      <ul className="routes">
        {services.map((service) => {
          const backend = backends.find((b) => b.id === service.backend_id);
          const access = accessLists.find((l) => l.id === service.access_list_id);
          return (
            <li key={service.id} className={service.enabled ? undefined : "off"}>
              <div className="from">
                <strong>{service.name}</strong>
                <span className="quiet">{service.port ? `Port ${service.port}` : `HTTPS for ${service.domains.join(", ")}, not decrypted`}</span>
                {access && <span className="quiet">Limited by {access.name}</span>}
                {backend && backend.name !== service.name && <span className="quiet">{backend.name}</span>}
              </div>
              {backend && <Servers backend={backend} service={service.id} status={status} />}
              <div className="row-actions">
                <Toggle
                  label={`${service.name} is on`}
                  checked={service.enabled}
                  onChange={async (enabled) => {
                    await api.saveService({ ...input(service), enabled }, service.id);
                    await reload();
                  }}
                />
                <button onClick={() => setEditing(service)} aria-label={`Edit ${service.name}`}>
                  Edit
                </button>
                <button onClick={() => setDeleting(service)} aria-label={`Delete ${service.name}`}>
                  Delete
                </button>
              </div>
            </li>
          );
        })}
      </ul>
      {editing && <ServiceDialog {...data} service={editing === "new" ? undefined : editing} onClose={() => setEditing(undefined)} />}
      {deleting && (
        <Dialog
          title={`Delete ${deleting.name}?`}
          submit="Delete"
          danger
          onClose={() => setDeleting(undefined)}
          onSubmit={async () => {
            await api.deleteService(deleting.id);
            await reload();
          }}
        >
          <p>New connections are refused from then on. The backend stays, and you can bring the service back from the history.</p>
        </Dialog>
      )}
    </>
  );
}

const input = ({ id: _, port, ...rest }: Service) => (port ? { ...rest, port } : rest);

function ServiceDialog({ service, backends, accessLists, onClose, reload }: Data & { service?: Service; onClose: () => void }) {
  const [name, setName] = useState(service?.name ?? "");
  const [byDomain, setByDomain] = useState(!!service?.domains.length);
  const [port, setPort] = useState(service?.port ? String(service.port) : "");
  const [domains, setDomains] = useState(service?.domains.join("\n") ?? "");
  const [proxyProtocol, setProxyProtocol] = useState(service?.proxy_protocol ?? false);
  const [backendId, setBackendId] = useState(service?.backend_id ?? 0);
  const [accessList, setAccessList] = useState(service?.access_list_id ?? 0);
  const [draft, setDraft] = useState(emptyDraft);
  return (
    <Dialog
      title={service ? `Edit ${service.name}` : "Add TCP service"}
      submit={service ? "Save" : "Add"}
      onClose={onClose}
      onSubmit={async () => {
        await api.saveService(
          {
            name,
            enabled: service?.enabled ?? true,
            proxy_protocol: proxyProtocol,
            access_list_id: accessList,
            ...(byDomain ? { domains: splitDomains(domains) } : { port: Number(port) }),
            ...backendInput(backendId, draft, name),
          },
          service?.id,
        );
        await reload();
      }}
    >
      <Field label="Name">
        {(p) => (
          <input {...p} value={name} onChange={(e) => setName(e.target.value)} required maxLength={100} placeholder="Database" autoComplete="off" autoFocus />
        )}
      </Field>
      <Field label="Takes">
        {(p) => (
          <select {...p} value={byDomain ? "domains" : "port"} onChange={(e) => setByDomain(e.target.value === "domains")}>
            <option value="port">All connections to a port</option>
            <option value="domains">HTTPS connections for a domain, without decrypting them</option>
          </select>
        )}
      </Field>
      {byDomain ? (
        <Field
          label="Domains"
          hint="One per line. The server needs its own certificate for them. Plain HTTP for these domains still goes to a host, if there is one."
        >
          {(p) => (
            <textarea {...p} rows={2} value={domains} onChange={(e) => setDomains(e.target.value)} required autoCapitalize="none" spellCheck={false} />
          )}
        </Field>
      ) : (
        <Field
          label="Port"
          hint="With host networking, the port opens at once. Otherwise you also have to publish it on the container. The firewall must allow it."
        >
          {(p) => <input {...p} type="number" min={1} max={65535} value={port} onChange={(e) => setPort(e.target.value)} required placeholder="5432" />}
        </Field>
      )}
      <BackendChoice
        backends={backends.filter((b) => b.balance !== "uri")}
        value={backendId}
        onChange={setBackendId}
        draft={draft}
        onDraft={setDraft}
        namePlaceholder={name || "Same as the service"}
        tcp
      />
      <AccessField lists={accessLists} value={accessList} onChange={setAccessList} tcp />
      <div className="checks">
        <Check
          label="Send the visitor's address with PROXY protocol"
          hint="Only for servers that are set up for it. All others see broken connections."
          checked={proxyProtocol}
          onChange={setProxyProtocol}
        />
      </div>
    </Dialog>
  );
}
