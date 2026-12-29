// Live numbers, from HAProxy's counters. The status has their current values, so
// what happened is the difference between two of them.
import type { Status, TrafficData } from "./api";
import type { App, Front, Pool } from "./model";

type Counters = { requests: number; errors: number };
type Sample = { at: number; worker: string; counters: Map<string, Counters> };
/** What arrived between the last two readings. */
export type Arrival = { front: string; server?: string; lost: boolean };

const WINDOW = 10_000; // rates are averages of this time
let samples: Sample[] = [];
const zero: Counters = { requests: 0, errors: 0 };

const serverKey = (backendId: number, x: { address: string; port: number }) => `s${backendId}/${x.address}/${x.port}`;
const frontKey = (f: Front) => (f.host ? `h${f.host.id}` : `t${f.service?.id}`);

export function sample(status: Status) {
  const counters = new Map<string, Counters>();
  for (const h of status.hosts) counters.set(`h${h.id}`, h);
  for (const t of status.services) counters.set(`t${t.id}`, t);
  for (const b of status.backends) if (!b.service_id) for (const x of b.servers) counters.set(serverKey(b.backend_id, x), x);
  const at = performance.now();
  // A new worker starts to count at zero.
  if (samples.length && samples.at(-1)!.worker !== status.worker) samples = [{ at: samples.at(-1)!.at, worker: status.worker, counters: new Map() }];
  samples.push({ at, worker: status.worker, counters });
  // One reading before the window, unless that is from long ago, such as when the
  // page was hidden.
  while (samples.length > 2 && samples[1]!.at < at - WINDOW) samples.shift();
}

function delta(key: string, from: Sample | undefined, to: Sample | undefined): Counters {
  if (!from || !to || from === to) return zero;
  const a = from.counters.get(key) ?? zero, b = to.counters.get(key) ?? zero;
  return { requests: Math.max(0, b.requests - a.requests), errors: Math.max(0, b.errors - a.errors) };
}
const perSecond = (key: string) => {
  const from = samples[0], to = samples.at(-1);
  return from && to && to.at > from.at ? (delta(key, from, to).requests * 1000) / (to.at - from.at) : 0;
};

export const frontRate = (f: Front) => (f.draft ? 0 : perSecond(frontKey(f)));
export const appRate = (a: App) => a.fronts.reduce((sum, f) => sum + frontRate(f), 0);

export type ServerLive = { rate: number; share?: number; open: number; response: number };
/** The share counts since the last change of the configuration. */
export function serverLive(status: Status | undefined, p: Pool, x: { address: string; port: number }): ServerLive {
  const list = status?.backends.find((b) => !b.service_id && b.backend_id === p.backend?.id)?.servers ?? [];
  const now = list.find((s) => s.address === x.address && s.port === x.port);
  const total = list.reduce((sum, s) => sum + s.requests, 0);
  return { rate: p.backend ? perSecond(serverKey(p.backend.id, x)) : 0, share: total && now ? now.requests / total : undefined, open: now?.sessions ?? 0, response: now?.response ?? 0 };
}

let taken: Sample | undefined;
/** What the map has to animate, once for each reading. Few requests are shown one by one, many as a sample. */
export function arrivals(app: App): Arrival[] {
  const to = samples.at(-1), from = samples.at(-2);
  if (!to || to === taken) return [];
  taken = to;
  const list: Arrival[] = [];
  const amount = (d: number) => (d <= 6 ? d : Math.min(26, Math.round(3 + Math.sqrt(d) * 1.3)));
  for (const f of app.fronts) {
    const d = f.draft ? zero : delta(frontKey(f), from, to);
    if (!d.requests) continue;
    const pool = app.pools.find((p) => p.id === f.pool);
    const reached = pool?.backend ? pool.servers.flatMap((x) => (x.draft ? [] : [{ id: x.id, d: delta(serverKey(pool.backend!.id, x), from, to).requests }])) : [];
    const answered = reached.reduce((sum, s) => sum + s.d, 0);
    const asked = app.fronts.filter((o) => o.pool && o.pool === f.pool && !o.draft).reduce((sum, o) => sum + delta(frontKey(o), from, to).requests, 0);
    for (let i = 0; i < amount(d.requests); i++) {
      // Some requests end at the frontend: redirects, and visitors it refuses.
      let left = Math.random() * Math.max(asked, answered);
      const server = reached.find((s) => (left -= s.d) < 0)?.id;
      list.push({ front: f.id, server, lost: !server && d.errors > 0 });
    }
  }
  return list;
}

// --- The last hour ----------------------------------------------------------

export type Series = Record<"requests" | "errors" | "bytes" | "response", number[]>;

export function series(t: TrafficData | undefined, a: App): Series {
  const length = t?.total.requests.length ?? 0;
  const result: Series = { requests: Array(length).fill(0), errors: Array(length).fill(0), bytes: Array(length).fill(0), response: Array(length).fill(0) };
  if (!t) return result;
  for (const f of a.fronts) {
    const s = f.host ? t.hosts.find((o) => o.id === f.host!.id) : t.services.find((o) => o.id === f.service?.id);
    if (s) for (const k of ["requests", "errors", "bytes"] as const) s[k].forEach((v, i) => (result[k][i]! += v));
  }
  // The average of the backends, weighted by their requests.
  const list = a.pools.flatMap((p) => t.backends.filter((o) => o.id === p.backend?.id));
  for (let i = 0; i < length; i++) {
    const total = list.reduce((sum, s) => sum + s.requests[i]!, 0);
    const busy = list.filter((s) => s.response[i]);
    result.response[i] = total ? list.reduce((sum, s) => sum + s.response[i]! * s.requests[i]!, 0) / total : busy.reduce((sum, s) => sum + s.response[i]!, 0) / (busy.length || 1);
  }
  return result;
}

/** The average of the last minute, which jumps around less than one value. */
export const recent = (values: number[]) => {
  const last = values.slice(-6);
  return last.length ? last.reduce((a, b) => a + b, 0) / last.length : 0;
};

const three = new Intl.NumberFormat("en", { maximumSignificantDigits: 3 });
export const num = (v: number) => (v >= 100 ? Math.round(v).toLocaleString("en") : v < 0.005 ? "0" : v < 0.1 ? v.toFixed(2) : three.format(v));
export const rate = (v: number) => (v >= 10 ? Math.round(v).toLocaleString("en") : (Math.round(v * 10) / 10).toFixed(1));
export function bytes(v: number) {
  const units = ["B", "kB", "MB", "GB"];
  let i = 0;
  while (v >= 1000 && i < 3) (v /= 1000), i++;
  return `${i ? three.format(v) : Math.round(v)} ${units[i]}`;
}
export const ms = (v: number) => (v >= 10_000 ? `${Math.round(v / 1000)} s` : v < 1 ? "under 1 ms" : `${Math.round(v)} ms`);
