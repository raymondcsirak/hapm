// Where every block goes, and what is wired to what.
import { type App, type Front, hubId, type Pool, type Server, waiting } from "./model";

export type Size = { w: number; h: number; gap: number; stub: number; row: number; hub: number };
export const wide: Size = { w: 236, h: 80, gap: 300, stub: 90, row: 108, hub: 72 };
export const narrow: Size = { w: 170, h: 80, gap: 132, stub: 24, row: 102, hub: 54 };

export type Item = { id: string; x: number; y: number; w: number; h: number } & (
  | { type: "front"; front: Front; pool?: Pool }
  | { type: "hub"; pool: Pool; tcp: boolean }
  | { type: "server"; server: Server; pool: Pool }
);
export type Wire = { id: string; from?: string; to: string; tone: "web" | "tcp"; off: boolean; draft: boolean; front?: string };
export type Graph = { items: Item[]; wires: Wire[] };

export function layout(app: App, size: Size): Graph {
  const items: Item[] = [];
  const wires: Wire[] = [];
  const right = size.w + size.gap;
  let top = 0;
  const place = (id: string, x: number, y: number) => {
    const m = app.moved[id];
    return { id, x: x + (m?.x ?? 0), y: y + (m?.y ?? 0) };
  };
  const groups: { fronts: Front[]; pool?: Pool }[] = [
    ...app.pools.map((pool) => ({ pool, fronts: app.fronts.filter((f) => f.pool === pool.id) })),
    ...app.fronts.filter((f) => !app.pools.some((p) => p.id === f.pool)).map((f) => ({ fronts: [f] })),
  ];
  // Keep the order in which the frontends were made.
  const order = (g: { fronts: Front[] }) => (g.fronts[0] ? app.fronts.indexOf(g.fronts[0]) : 1e3);
  groups.sort((a, b) => order(a) - order(b));
  for (const { fronts, pool } of groups) {
    const servers = pool?.servers ?? [];
    const rows = Math.max(fronts.length, servers.length, 1);
    const middle = top + ((rows - 1) * size.row) / 2;
    const at = (i: number, count: number) => middle + (i - (count - 1) / 2) * size.row;
    const hub = pool && servers.length > 1 ? hubId(pool) : undefined;
    const tcp = fronts.some((f) => f.kind === "tcp");
    const alive = servers.some((x) => !x.draft && x.health !== "down" && x.health !== "unresolved" && x.state !== "maintenance");
    fronts.forEach((front, i) => {
      items.push({ ...place(front.id, 0, at(i, fronts.length)), w: size.w, h: size.h, type: "front", front, pool });
      const tone = front.kind;
      wires.push({ id: `in-${front.id}`, to: front.id, tone, off: !front.on, draft: waiting(front) });
      const target = hub ?? servers[0]?.id;
      if (target) wires.push({ id: `w-${front.id}`, from: front.id, to: target, tone, off: !front.on || !alive, draft: waiting(front) || (!hub && !!servers[0] && waiting(servers[0])), front: front.id });
    });
    if (pool && hub) items.push({ ...place(hub, size.w + size.gap * 0.5 - size.hub / 2, middle + (size.h - size.hub) / 2), w: size.hub, h: size.hub, type: "hub", pool, tcp });
    servers.forEach((server, i) => {
      items.push({ ...place(server.id, right, at(i, servers.length)), w: size.w, h: size.h, type: "server", server, pool: pool! });
      if (hub) wires.push({ id: `s-${server.id}`, from: hub, to: server.id, tone: tcp && fronts.every((f) => f.kind === "tcp") ? "tcp" : "web", off: server.health === "down" || server.health === "unresolved" || server.state === "maintenance" || !fronts.some((f) => f.on), draft: waiting(server) });
    });
    top += rows * size.row + 26;
  }
  return { items, wires };
}
