import { Trash2, X } from "lucide-react";
import { useState } from "react";
import type { Balance, Certificate, Redirect } from "./api";
import { CertificateState, type Check, CheckField, checkInput, covers } from "./Certificates";
import type { Item } from "./layout";
import { ms, rate, serverLive } from "./live";
import { type App, balances, type Front, frontTitle, healthWord, host, parseDomains, parsePort, parseServer, type Pool, saveBackend, saveFront, saveHost, saveServer, saveService, type Server } from "./model";
import { useStore } from "./store";
import { balanceIcons, Pick, Segments, Switch, Text } from "./ui";

type Props = { sheet: boolean; app: App; item: Item; onClose: () => void; onRemoveServer: (p: Pool, x: Server) => void; onRemoveFront: (f: Front) => void };

/** The settings of one block, beside the map, so that you see what they do. */
export function Panel({ sheet, app, item, onClose, onRemoveServer, onRemoveFront }: Props) {
  const title = item.type === "front" ? frontTitle(item.front) : item.type === "server" ? host(item.server) : "Load balancing";
  const fronts = item.type === "front" ? [] : app.fronts.filter((f) => f.pool === item.pool.id);
  const tcp = fronts.length > 0 && fronts.every((f) => f.kind === "tcp");
  return (
    <aside className={`panel glass${sheet ? " sheet" : ""}`} aria-label={title}>
      <header>
        <h3 className={item.type === "server" ? "mono" : undefined}>{title}</h3>
        <button className="icon" onClick={onClose} aria-label="Close"><X size={18} /></button>
      </header>
      <div className="body">
        {item.type === "hub" && <Hub pool={item.pool} mixed={item.tcp} tcp={tcp} />}
        {item.type === "front" && <FrontForm app={app} front={item.front} onRemove={() => onRemoveFront(item.front)} />}
        {item.type === "server" && <ServerForm pool={item.pool} server={item.server} tcp={tcp} onRemove={() => onRemoveServer(item.pool, item.server)} />}
      </div>
    </aside>
  );
}

/** tcp: all its frontends are TCP. mixed: at least one is. */
function Hub({ pool, mixed, tcp }: { pool: Pool; mixed: boolean; tcp: boolean }) {
  const b = pool.backend;
  if (!b) return null;
  return (
    <>
      <div className="choices" role="radiogroup" aria-label="Load balancing">
        {(Object.keys(balances) as Balance[]).map((balance) => {
          const Icon = balanceIcons[balance];
          const blocked = balance === "uri" && mixed;
          return (
            <label key={balance} className={balance === b.balance ? "on" : undefined}>
              <input type="radio" name="balance" checked={balance === b.balance} disabled={blocked} onChange={() => void saveBackend(b, { balance })} />
              <Icon size={20} strokeWidth={1.8} aria-hidden />
              <span><b>{balances[balance].title}</b><small>{blocked ? "A TCP port cannot see URLs." : balances[balance].hint}</small></span>
            </label>
          );
        })}
      </div>
      {!tcp && <Switch label="Keep each visitor on one backend" hint="With a cookie. For apps that keep sessions in memory." checked={b.sticky} onChange={(sticky) => void saveBackend(b, { sticky })} />}
      {!tcp && <HTTPFields pool={pool} />}
    </>
  );
}

/** What the backends of one load balancer share. A single backend shows it itself. */
function HTTPFields({ pool }: { pool: Pool }) {
  const b = pool.backend!;
  const [open] = useState(!!b.advanced); // at first, and then it is up to the user
  return (
    <>
      <Text label="Health check path" value={b.check_path} mono placeholder="/health" hint="Up means an answer from 200 to 399. Leave it empty to only check that the port is open."
        check={(t) => (t.trim() && !/^\/\S*$/.test(t.trim()) ? "Start it with /" : undefined)}
        onSave={(check_path) => saveBackend(b, { check_path })} />
      <details open={open}>
        <summary>More HAProxy lines</summary>
        <Text label="Lines for this backend" lines mono value={b.advanced} placeholder="timeout server 5m" hint="For headers, paths, timeouts and compression. Lines that open ports, read files or run code are refused."
          onSave={(advanced) => saveBackend(b, { advanced })} />
      </details>
    </>
  );
}

function FrontForm({ app, front: f, onRemove }: { app: App; front: Front; onRemove: () => void }) {
  const { accessLists } = useStore();
  const lists = Object.fromEntries([["0", "Everyone"], ...accessLists.map((l) => [String(l.id), l.name])]) as Record<string, string>;
  const wrongDomains = (text: string) => {
    const d = parseDomains(text, f);
    return typeof d === "string" ? d : undefined;
  };
  const domains = (hint: string) => (
    <Text label="Domains" lines mono value={f.domains.join("\n")} hint={hint} check={wrongDomains} onSave={(t) => saveFront(f, { domains: parseDomains(t, f) as string[] })} />
  );
  const { service } = f;
  const pools = app.pools.filter((p) => p.backend);
  const target = pools.length > 0 && !f.redirect && (
    <Pick label="Sends visitors to" value={String((f.host ?? service)!.backend_id)}
      options={Object.fromEntries([["0", "Nothing yet"], ...pools.map((p) => [String(p.backend!.id), p.servers.filter((x) => !x.draft).map(host).join(", ")])]) as Record<string, string>}
      onChange={(v) => void saveFront(f, { backend_id: Number(v) })} />
  );
  return (
    <>
      <Switch label={f.on ? "On" : "Off"} checked={f.on} onChange={(enabled) => void saveFront(f, { enabled })} />
      {service ? (
        <>
          <Text label="Name" value={service.name} check={(t) => (t.trim() ? undefined : "Give it a name")} onSave={(name) => saveService(service, { name })} />
          {f.port ? (
            <Text label="Port" mono value={String(f.port)} hint="With host networking it opens at once. Otherwise, publish it on the container too." check={(t) => { const p = parsePort(t, service); return typeof p === "string" ? p : undefined; }} onSave={(t) => saveService(service, { port: Number(t) })} />
          ) : (
            domains("One per line. The backend needs its own certificate for them.")
          )}
          {target}
          <Switch label="Tell the backend the visitor's address" hint="With PROXY protocol. Only for backends that are set up for it. All others see broken connections." checked={service.proxy_protocol} onChange={(proxy_protocol) => void saveService(service, { proxy_protocol })} />
        </>
      ) : (
        <>
          {domains("One per line. *.example.com matches one level.")}
          <Target front={f} />
          {target}
          <HTTPS front={f} />
        </>
      )}
      <Pick label="Who can use it" value={String((f.host ?? service)!.access_list_id)} options={lists}
        disabled={(v) => !!service && !!accessLists.find((l) => String(l.id) === v)?.users.length}
        hint={accessLists.length ? undefined : <>To limit this, <a href="#access">add an access list</a> first.</>}
        onChange={(v) => void saveFront(f, { access_list_id: Number(v) })} />
      <button className="danger" onClick={onRemove}><Trash2 size={17} /> Remove frontend</button>
    </>
  );
}

const codes: Record<string, string> = {
  302: "Temporary (302)",
  301: "Permanent (301)",
  307: "Temporary, also for forms and APIs (307)",
  308: "Permanent, also for forms and APIs (308)",
};

function Target({ front }: { front: Front }) {
  const h = front.host!;
  const [choosing, setChoosing] = useState(false); // a redirect needs an address first
  const save = (redirect: Redirect) => saveHost(h, { redirect, backend_id: 0 });
  const r = h.redirect as Redirect | null;
  return (
    <>
      <Segments label="Visitors get" value={r || choosing ? "redirect" : "backend"} options={{ backend: "The backend", redirect: "A redirect" }}
        onChange={(v) => {
          setChoosing(v === "redirect" && !r);
          if (v === "backend" && r) void saveHost(h, { redirect: null });
        }} />
      {(r || choosing) && (
        <Text label="Redirect to" mono value={r?.url ?? ""} placeholder="https://www.example.com" check={(t) => (/^https?:\/\/[^\s/]+/.test(t.trim()) ? undefined : "Type a full address, such as https://www.example.com")}
          onSave={async (url) => {
            const wrong = await save({ code: 302, keep_path: false, ...r, url });
            if (!wrong) setChoosing(false);
            return wrong;
          }} />
      )}
      {r && (
        <>
          <Switch label="Keep the path" hint="A visitor of /photos?page=2 then lands on /photos?page=2 there." checked={r.keep_path} onChange={(keep_path) => void save({ ...r, keep_path })} />
          <Pick label="Kind" value={String(r.code)} options={codes} hint={r.code === 301 || r.code === 308 ? "Browsers remember this, even after you change it here." : undefined} onChange={(code) => void save({ ...r, code: Number(code) as Redirect["code"] })} />
        </>
      )}
    </>
  );
}

function HTTPS({ front }: { front: Front }) {
  const h = front.host!;
  const { certificates, dnsAccounts } = useStore();
  const [asking, setAsking] = useState(false);
  const [check, setCheck] = useState<Check>("http-01");
  const current: Certificate | undefined = front.certificate;
  const uncovered = current ? h.domains.filter((d) => !covers(current, d)) : [];
  const covering = (id: string) => h.domains.every((d) => covers(certificates.find((c) => String(c.id) === id)!, d));
  const options = Object.fromEntries([["none", "None, plain HTTP"], ["new", "New, from Let's Encrypt"], ...certificates.map((c) => [`c${c.id}`, c.domains.join(", ")])]) as Record<string, string>;
  return (
    <>
      <Pick label="Certificate" value={asking ? "new" : current ? `c${current.id}` : "none"} options={options} disabled={(v) => v.startsWith("c") && !covering(v.slice(1))}
        hint={uncovered.length && !asking ? `This certificate is not valid for ${uncovered.join(", ")}. Choose a new one from Let's Encrypt.` : undefined}
        onChange={(v) => {
          setAsking(v === "new");
          if (v === "none" && h.certificate_id) void saveHost(h, { certificate_id: 0, force_https: false, hsts: false });
          if (v.startsWith("c")) void saveHost(h, { certificate_id: Number(v.slice(1)), force_https: h.certificate_id ? h.force_https : true });
        }} />
      {asking ? (
        <>
          <CheckField domains={h.domains} accounts={dnsAccounts} value={check} onChange={setCheck} />
          <button className="primary" onClick={() => {
            setAsking(false);
            void saveHost(h, { certificate_id: 0, force_https: true }, { certificate: checkInput(check) });
          }}>
            Get certificate
          </button>
          <p className="hint">
            Until it arrives, usually within a minute, visitors get plain HTTP. By requesting it, you agree to the <a href="https://letsencrypt.org/repository/" target="_blank" rel="noreferrer">terms of Let's Encrypt</a>.
          </p>
        </>
      ) : (
        current && (
          <>
            <CertificateState certificate={current} />
            <Switch label="Send HTTP visitors to HTTPS" checked={h.force_https} onChange={(force_https) => void saveHost(h, { force_https, hsts: force_https && h.hsts })} />
            {h.force_https && <Switch label="Only HTTPS for a year (HSTS)" hint="Browsers remember it, and refuse the site if the certificate goes away. Turn this on once HTTPS works." checked={h.hsts} onChange={(hsts) => void saveHost(h, { hsts })} />}
          </>
        )
      )}
    </>
  );
}

function ServerForm({ pool, server: x, tcp, onRemove }: { pool: Pool; server: Server; tcp: boolean; onRemove: () => void }) {
  const live = serverLive(useStore().status, pool, x);
  const save = (part: Parameters<typeof saveServer>[2]) => saveServer(pool, x, part);
  const single = pool.servers.length === 1;
  const b = pool.backend;
  return (
    <>
      <dl className="facts">
        <div><dt>{tcp ? "Connections" : "Requests"}</dt><dd>{rate(live.rate)}/s</dd></div>
        <div><dt>Open</dt><dd>{live.open}</dd></div>
        {!tcp && <div><dt>Answers in</dt><dd>{live.response ? ms(live.response) : "–"}</dd></div>}
      </dl>
      {x.health === "down" && <p className="wrong">{healthWord(x)}. Its last check says {x.check || "nothing"}.</p>}
      {x.health === "unresolved" && <p className="wrong">HAPM does not find this name. With host networking, publish the container's port and use an address such as 127.0.0.1:8080.</p>}
      <Segments label="Traffic" value={x.state} options={{ active: "Active", drain: "Drain", maintenance: "Pause" }} onChange={(state) => void save({ state })}
        hint={x.state === "drain" ? "Only visitors with a cookie for this backend still get here." : x.state === "maintenance" ? "Nobody gets here, and HAProxy does not check it." : undefined} />
      <Text label="Address" mono value={host(x)}
        check={(t) => {
          const p = parseServer(t);
          return typeof p === "string" ? p : pool.servers.some((o) => o.id !== x.id && host(o) === host(p)) ? "This backend is already here" : undefined;
        }}
        onSave={(t) => {
          const { tls, ...at } = parseServer(t) as Exclude<ReturnType<typeof parseServer>, string>;
          return save(tls ? { ...at, tls } : at);
        }} />
      {!single && (
        <Text label="Weight" mono value={String(x.weight)} hint="Weight 2 gets twice the traffic of weight 1."
          check={(t) => (/^\d+$/.test(t.trim()) && Number(t) >= 1 && Number(t) <= 256 ? undefined : "Type a number from 1 to 256")}
          onSave={(t) => save({ weight: Number(t) })} />
      )}
      {!tcp && <Switch label="The backend speaks HTTPS" checked={x.tls} onChange={(tls) => void save({ tls, tls_skip_verify: tls && x.tls_skip_verify })} />}
      {!tcp && x.tls && <Switch label="Accept a self-signed certificate" checked={x.tls_skip_verify} onChange={(tls_skip_verify) => void save({ tls_skip_verify })} />}
      {single && b && b.balance !== "roundrobin" && (
        <Pick label="Load balancing" value={b.balance} hint="Has no effect while there is one backend." options={Object.fromEntries(Object.entries(balances).map(([k, v]) => [k, v.title])) as Record<Balance, string>} onChange={(balance) => void saveBackend(b, { balance })} />
      )}
      {single && b?.sticky && !tcp && <Switch label="Keep each visitor on one backend" hint="Has no effect while there is one backend." checked onChange={(sticky) => void saveBackend(b, { sticky })} />}
      {single && !tcp && <HTTPFields pool={pool} />}
      <button className="danger" onClick={onRemove}><Trash2 size={17} /> Remove backend</button>
    </>
  );
}
