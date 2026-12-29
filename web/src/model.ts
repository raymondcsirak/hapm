// What the map shows, made from what the API returns, and every change to it.
import type { Balance, Backend, Certificate, Check, Host, Redirect, SavedApp, Service, Status } from "./api";
import { api } from "./api";
import { getState, save, set } from "./store";

export type Health = "up" | "down" | "unresolved" | "checking";

/** One machine that receives traffic. The UI says "backend", HAProxy says "server". */
export type Server = Required<Backend["servers"][number]> & {
  id: string;
  index: number;
  health: Health;
  /** HAProxy's result of the last health check. */
  check: string;
  draft?: Draft;
};

/** The load balancer between frontends and servers. HAProxy and the API call it a backend. */
export type Pool = { id: string; backend?: Backend; balance: Balance; servers: Server[] };

/** A host or a TCP service. */
export type Front = {
  id: string;
  kind: "web" | "tcp";
  host?: Host;
  service?: Service;
  domains: string[];
  port: number; // 0 unless it has one of its own
  on: boolean;
  pool: string | null;
  redirect?: Redirect;
  certificate?: Certificate;
  access?: string;
  draft?: Draft;
};

export type App = {
  id: number;
  name: string;
  icon: string;
  fronts: Front[];
  pools: Pool[];
  moved: Record<string, { x: number; y: number }>;
};

export type FrontKind = "web" | "port" | "pass";

/** A block that waits for its address. Only this browser knows about it. */
export type Draft = {
  id: string;
  app: number;
  text: string;
  error?: string;
  saving?: boolean;
} & ({ type: "front"; kind: FrontKind; pool: string | null } | { type: "server"; from: string; pool?: string; fresh: string });

let n = 0;
export const uid = (prefix: string) => `${prefix}${Date.now().toString(36)}${++n}`;

export const host = (x: { address: string; port: number }) => `${x.address.includes(":") ? `[${x.address}]` : x.address}:${x.port}`;

// --- From the API to the map ------------------------------------------------

// A block keeps its ID on the page when its first save gives it a real one, or
// when its address changes. That keeps it in place, and its panel open.
const shownAs = new Map<string, string>();
const shown = (key: string) => shownAs.get(key) ?? key;
/** The name of a block in the saved layout, by its ID on the page. */
const keys = new Map<string, string>();
const keyOf = (id: string) => keys.get(id) ?? id;
const HUB = "hub-";
export const hubId = (p: Pool) => HUB + p.id;
const translate = (id: string, by: (id: string) => string) => (id.startsWith(HUB) ? HUB + by(id.slice(HUB.length)) : by(id));
const serverKey = (backendId: number, x: { address: string; port: number }) => `b${backendId}-${host(x)}`;

const healths: Record<string, Health> = { up: "up", drain: "up", maintenance: "up", down: "down", unresolved: "unresolved" };

export function view(saved: SavedApp, status: Status | undefined, certificates: Certificate[], lists: { id: number; name: string }[], draft: Draft | undefined): App {
  const used = new Set<string>();
  const place = (key: string) => {
    let id = shown(key);
    while (used.has(id)) id += "'";
    used.add(id);
    keys.set(id, key);
    return id;
  };
  const access = (id: number) => lists.find((l) => l.id === id)?.name;
  const pool = (id: number) => (id ? shown(`b${id}`) : null);
  const app: App = {
    id: saved.id,
    name: saved.name,
    icon: saved.icon,
    fronts: [
      ...saved.hosts.map((h): Front => ({
        id: place(`h${h.id}`), kind: "web", host: h, domains: h.domains, port: 0, on: h.enabled, pool: pool(h.backend_id),
        redirect: h.redirect ?? undefined, certificate: certificates.find((c) => c.id === h.certificate_id), access: access(h.access_list_id),
      })),
      ...saved.services.map((t): Front => ({
        id: place(`t${t.id}`), kind: "tcp", service: t, domains: t.domains, port: t.port, on: t.enabled, pool: pool(t.backend_id), access: access(t.access_list_id),
      })),
    ],
    pools: saved.backends.map((b): Pool => {
      // TCP services check the servers by themselves, and hosts do it their way.
      const hosts = saved.hosts.some((h) => h.backend_id === b.id);
      const checks = status?.backends.filter((s) => s.backend_id === b.id) ?? [];
      const live = checks.find((s) => !!s.service_id === !hosts) ?? checks[0];
      return {
        id: place(`b${b.id}`),
        backend: b,
        balance: b.balance,
        servers: b.servers.map((x, index) => {
          const now = live?.servers.find((s) => s.address === x.address && s.port === x.port);
          return { ...x, id: place(serverKey(b.id, x)), index, health: healths[now?.status ?? ""] ?? "checking", check: now?.check ?? "" };
        }),
      };
    }),
    moved: Object.fromEntries(Object.entries(saved.layout).map(([key, p]) => [translate(key, shown), p])),
  };
  if (draft?.app !== saved.id) return app;
  if (draft.type === "front") {
    const typed = splitDomains(draft.text);
    app.fronts.push({
      id: draft.id, kind: draft.kind === "web" ? "web" : "tcp", domains: draft.kind === "port" ? [] : typed, port: draft.kind === "port" ? Number(draft.text) || 0 : 0,
      on: true, pool: draft.pool, draft,
    });
    return app;
  }
  const typed = parseServer(draft.text);
  const server: Server = { id: draft.id, index: -1, address: "", port: 0, weight: 1, tls: false, tls_skip_verify: false, state: "active", health: "checking", check: "", ...(typeof typed === "string" ? {} : typed), draft };
  const existing = app.pools.find((p) => p.id === draft.pool);
  if (existing) existing.servers.push(server);
  else {
    app.pools.push({ id: draft.fresh, balance: "roundrobin", servers: [server] });
    app.fronts = app.fronts.map((f) => (f.id === draft.from ? { ...f, pool: draft.fresh } : f));
  }
  return app;
}

// --- Words and checks -------------------------------------------------------

export const frontTitle = (f: Front) => f.domains[0] ?? (f.port ? `Port ${f.port}` : f.kind === "web" ? "New web address" : "New TCP port");
export const waiting = (x: { draft?: Draft }) => !!x.draft && !x.draft.saving;
export const usable = (x: Server) => !x.draft && x.health === "up" && x.state === "active";
export const healthWord = (x: Server) =>
  x.state === "maintenance" ? "In maintenance" : x.health === "down" ? "Down" : x.health === "unresolved" ? "Name not found" : x.health === "checking" ? "Checking…" : x.state === "drain" ? "Draining" : "Up";
export const servers = (a: App) => a.pools.flatMap((p) => p.servers).filter((x) => !x.draft);
const broken = (x: Server) => x.state !== "maintenance" && (x.health === "down" || x.health === "unresolved");

export const expiresSoon = (c: Certificate) => !!c.expires_at && Date.parse(c.expires_at) - Date.now() < 14 * 86_400_000;

/** What is wrong with an app, in words, or nothing. */
export function trouble(a: App): string | undefined {
  const all = servers(a);
  const down = all.filter(broken);
  if (down.length === 1) return down[0]!.health === "down" ? `${host(down[0]!)} is down` : `${down[0]!.address} is not found`;
  if (down.length) return `${down.length} of ${all.length} backends are down`;
  for (const f of a.fronts) {
    if (!f.on || !f.certificate) continue;
    if (f.certificate.status === "failed") return `No certificate for ${f.domains[0]}`;
    if (expiresSoon(f.certificate)) return `The certificate of ${f.domains[0]} ends soon`;
  }
}

const NAME = /^(?=.{1,253}$)([a-z0-9_]([a-z0-9_-]{0,61}[a-z0-9_])?)(\.[a-z0-9_]([a-z0-9_-]{0,61}[a-z0-9_])?)*$/;

export function parseServer(text: string): { address: string; port: number; tls: boolean } | string {
  const m = /^(?:(https?):\/\/)?(\[[0-9a-f:.]+\]|[^\s/:[\]]+)(?::(\d+))?\/?$/i.exec(text.trim());
  if (!m) return "Use an address and a port, such as 10.0.10.5:8080";
  const address = m[2]!.replace(/^\[|\]$/g, "").toLowerCase();
  const tls = m[1]?.toLowerCase() === "https";
  const port = Number(m[3] ?? (m[1] ? (tls ? 443 : 80) : 0));
  if (!port) return "Add the port, such as :8080";
  if (port > 65535) return "Ports go up to 65535";
  if (!address.includes(":") && !NAME.test(address)) return "That is not an address";
  return { address, port, tls };
}

/** Splits what someone typed or pasted into domains. */
export const splitDomains = (text: string) => [
  ...new Set(text.toLowerCase().split(/[\s,]+/).map((d) => d.replace(/^https?:\/\//, "").replace(/\/.*$/, "")).filter(Boolean)),
];

export function parseDomains(text: string, self?: Front): string[] | string {
  const list = splitDomains(text);
  if (!list.length) return "Type a domain, such as app.example.com";
  const tcp = self?.kind === "tcp";
  for (const d of list) {
    if (!NAME.test(d.replace(/^\*\./, ""))) return `${d} is not a domain`;
    for (const a of getState().apps) for (const o of tcp ? a.services : a.hosts) if (o !== self?.host && o !== self?.service && o.domains.includes(d)) return `${d} already belongs to ${a.name}`;
  }
  return list;
}

export function parsePort(text: string, self?: Service): number | string {
  const port = Number(text);
  if (!/^\d+$/.test(text.trim()) || port < 1 || port > 65535) return "Type a port from 1 to 65535";
  if (port === 80 || port === 443) return `Port ${port} is for web addresses`;
  for (const a of getState().apps) for (const t of a.services) if (t !== self && t.port === port) return `${a.name} already uses port ${port}`;
  return port;
}

export const balances: Record<Balance, { title: string; hint: string }> = {
  roundrobin: { title: "Round robin", hint: "Each backend in turn" },
  leastconn: { title: "Least connections", hint: "Fewest open connections first" },
  random: { title: "Random", hint: "The less busy of two random picks" },
  source: { title: "Client address", hint: "One visitor stays on one backend" },
  uri: { title: "URL", hint: "One page stays on one backend" },
};

// --- Changes ----------------------------------------------------------------

const editApp = (id: number, fn: (a: SavedApp) => SavedApp) => (apps: SavedApp[]) => apps.map((a) => (a.id === id ? fn(a) : a));

export const saveHost = (h: Host, part: Partial<Host>, extra: { certificate?: Check } = {}) => {
  const next = { ...h, ...part };
  return save(() => api.saveHost({ ...next, ...extra }, h.id), editApp(h.app_id, (a) => ({ ...a, hosts: a.hosts.map((o) => (o.id === h.id ? next : o)) })));
};
export const saveService = (t: Service, part: Partial<Service>) => {
  const next = { ...t, ...part };
  return save(() => api.saveService(next, t.id), editApp(t.app_id, (a) => ({ ...a, services: a.services.map((o) => (o.id === t.id ? next : o)) })));
};
export const saveFront = (f: Front, part: { enabled?: boolean; domains?: string[]; backend_id?: number; access_list_id?: number }) =>
  f.host ? saveHost(f.host, part) : f.service ? saveService(f.service, part) : Promise.resolve(undefined);

export const saveBackend = (b: Backend, part: Partial<Backend>) => {
  const next = { ...b, ...part };
  return save(() => api.saveBackend(next, b.id), editApp(b.app_id, (a) => ({ ...a, backends: a.backends.map((o) => (o.id === b.id ? next : o)) })));
};
export const saveServer = (p: Pool, x: Server, part: Partial<Backend["servers"][number]>) => {
  const b = p.backend!;
  const next = b.servers.map((o, i) => (i === x.index ? { ...o, ...part } : o));
  if (part.address !== undefined) shownAs.set(serverKey(b.id, next[x.index]!), x.id);
  return saveBackend(b, { servers: next });
};

export const removeFront = (f: Front) => {
  if (f.host) return save(() => api.deleteHost(f.host!.id), editApp(f.host.app_id, (a) => ({ ...a, hosts: a.hosts.filter((o) => o.id !== f.host!.id) })));
  if (f.service) return save(() => api.deleteService(f.service!.id), editApp(f.service.app_id, (a) => ({ ...a, services: a.services.filter((o) => o.id !== f.service!.id) })));
};
export const removeServer = (p: Pool, x: Server) => {
  const b = p.backend;
  if (!b) return;
  if (b.servers.length > 1) return saveBackend(b, { servers: b.servers.filter((_, i) => i !== x.index) });
  const cut = <T extends { backend_id: number }>(o: T): T => (o.backend_id === b.id ? { ...o, backend_id: 0 } : o);
  return save(() => api.deleteBackend(b.id), editApp(b.app_id, (a) => ({ ...a, backends: a.backends.filter((o) => o.id !== b.id), hosts: a.hosts.map(cut), services: a.services.map(cut) })));
};

export const saveLayout = async (a: App, moved: App["moved"]) => {
  const layout = Object.fromEntries(Object.entries(moved).map(([id, p]) => [translate(id, keyOf), p]));
  set({ apps: editApp(a.id, (o) => ({ ...o, layout }))(getState().apps) });
  await api.saveLayout(a.id, layout).catch(() => {}); // only the look of the map
};

// --- Drafts -----------------------------------------------------------------

export const setDraft = (draft: Draft | undefined) => set({ draft });
export const typeDraft = (text: string) => {
  const { draft } = getState();
  if (draft) setDraft({ ...draft, text, error: undefined });
};

/** Saves the draft. Its block stays, and says what is wrong if that fails. */
export async function finishDraft(app: App, draft: Draft) {
  const attempt = async (parsed: string | null, request: () => Promise<void>) => {
    if (parsed) return setDraft({ ...draft, error: parsed });
    setDraft({ ...draft, error: undefined, saving: true });
    const error = await save(request, undefined, true);
    if (error) setDraft({ ...draft, error });
  };
  if (draft.type === "server") {
    const parsed = parseServer(draft.text);
    const pool = app.pools.find((p) => p.id === draft.pool);
    const wrong = typeof parsed === "string" ? parsed : pool?.servers.some((x) => !x.draft && host(x) === host(parsed)) ? "This backend is already here" : null;
    return attempt(wrong, async () => {
      const server = { weight: 1, state: "active" as const, tls_skip_verify: false, ...(parsed as Exclude<typeof parsed, string>) };
      const known = (id: number) => shownAs.set(serverKey(id, server), draft.id);
      if (pool?.backend) {
        known((await api.saveBackend({ ...pool.backend, servers: [...pool.backend.servers, server] }, pool.backend.id)).id!);
        return;
      }
      const front = app.fronts.find((f) => f.id === draft.from);
      const backend = { balance: "roundrobin" as const, sticky: false, check_path: "", advanced: "", servers: [server] };
      const saved = front?.host ? await api.saveHost({ ...front.host, backend_id: 0, backend }, front.host.id) : await api.saveService({ ...front!.service!, backend_id: 0, backend }, front!.service!.id);
      shownAs.set(`b${saved.backend_id}`, draft.fresh);
      known(saved.backend_id);
    });
  }
  const target = { app_id: app.id, enabled: true, access_list_id: 0, backend_id: app.pools.find((p) => p.id === draft.pool)?.backend?.id ?? 0 };
  if (draft.kind === "port") {
    const port = parsePort(draft.text);
    return attempt(typeof port === "string" ? port : null, async () => {
      const saved = await api.saveService({ ...target, name: app.name, proxy_protocol: false, port: port as number });
      shownAs.set(`t${saved.id}`, draft.id);
    });
  }
  const tcp = draft.kind === "pass";
  const domains = parseDomains(draft.text, tcp ? ({ kind: "tcp" } as Front) : undefined);
  return attempt(typeof domains === "string" ? domains : null, async () => {
    const list = domains as string[];
    if (tcp) shownAs.set(`t${(await api.saveService({ ...target, name: app.name, proxy_protocol: false, domains: list })).id}`, draft.id);
    else shownAs.set(`h${(await api.saveHost({ ...target, certificate_id: 0, force_https: false, hsts: false, domains: list })).id}`, draft.id);
  });
}
