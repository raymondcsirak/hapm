// Moves the blocks, the wires and the requests on them, 60 times a second,
// without going through React.
import { type Graph, type Size, wide } from "./layout";
import { arrivals } from "./live";
import type { App } from "./model";
import { STATUS_EVERY } from "./store";

type Body = { x: number; y: number; s: number; vx: number; vy: number; vs: number };
type Point = { x: number; y: number };
type Curve = [Point, Point, Point, Point];
type Packet = { wait: number; legs: string[]; leg: number; t: number; color: string; lost: boolean };
type Ring = Point & { at: number; color: string };

export const still = () => matchMedia("(prefers-reduced-motion: reduce)").matches;

const ICE = "#e6f1ff", AZURE = "#6db4ff", AQUA = "#5ff0e6", CORAL = "#ff7d6e";

const bezier = ([a, b, c, d]: Curve, t: number): Point => {
  const u = 1 - t, p = u * u * u, q = 3 * u * u * t, r = 3 * u * t * t, s = t * t * t;
  return { x: p * a.x + q * b.x + r * c.x + s * d.x, y: p * a.y + q * b.y + r * c.y + s * d.y };
};

const sprites = new Map<string, HTMLCanvasElement>();
function sprite(color: string) {
  let c = sprites.get(color);
  if (!c) {
    c = document.createElement("canvas");
    c.width = c.height = 48;
    const g = c.getContext("2d")!;
    const glow = g.createRadialGradient(24, 24, 0, 24, 24, 24);
    glow.addColorStop(0, "#fff");
    glow.addColorStop(0.16, color);
    glow.addColorStop(0.34, `${color}66`);
    glow.addColorStop(1, `${color}00`);
    g.fillStyle = glow;
    g.fillRect(0, 0, 48, 48);
    sprites.set(color, c);
  }
  return c;
}

export class Engine {
  app!: App;
  graph: Graph = { items: [], wires: [] };
  size: Size = wide;
  /** Space on the right that a panel covers. */
  inset = 0;
  full = false;
  bodies = new Map<string, Body>();
  /** Where the next new block comes out of. */
  origin?: Point;
  dragging?: string;
  rubber?: { from: string; to: Point };
  linkMid?: string;
  /** Set while the user steers. */
  steered = false;
  onSteer?: (on: boolean) => void;

  private cam = { x: 0, y: 0, z: 1 };
  private goal = { x: 0, y: 0, z: 1 };
  private started = false;
  private curves = new Map<string, Curve>();
  private packets: Packet[] = [];
  private rings: Ring[] = [];
  private written = new WeakMap<Element, string>();
  private frame = 0;
  private last = 0;
  private w = 0;
  private h = 0;

  constructor(private box: HTMLElement, private canvas: HTMLCanvasElement) {}

  start() {
    const loop = (now: number) => {
      this.frame = requestAnimationFrame(loop);
      const dt = Math.min(0.05, (now - (this.last || now)) / 1000);
      this.last = now;
      if (this.app && !document.hidden) this.step(dt);
    };
    this.frame = requestAnimationFrame(loop);
  }
  stop() {
    cancelAnimationFrame(this.frame);
  }

  // --- Coordinates ---

  toWorld(clientX: number, clientY: number): Point {
    const r = this.box.getBoundingClientRect();
    return { x: (clientX - r.left - this.cam.x) / this.cam.z, y: (clientY - r.top - this.cam.y) / this.cam.z };
  }
  item(id: string) {
    return this.graph.items.find((i) => i.id === id);
  }
  portOf(id: string, side: "in" | "out"): Point | undefined {
    const item = this.item(id), b = this.bodies.get(id);
    if (!item || !b) return;
    return { x: b.x + (side === "out" ? item.w : 0), y: b.y + item.h / 2 };
  }

  zoomBy(factor: number, clientX?: number, clientY?: number) {
    const r = this.box.getBoundingClientRect();
    const cx = clientX === undefined ? (r.width - this.inset) / 2 : clientX - r.left;
    const cy = clientY === undefined ? r.height / 2 : clientY - r.top;
    const z = Math.min(1.8, Math.max(0.35, this.goal.z * factor));
    const k = z / this.goal.z;
    this.goal = { z, x: cx - (cx - this.goal.x) * k, y: cy - (cy - this.goal.y) * k };
    this.steer(true);
  }
  panBy(dx: number, dy: number) {
    this.goal.x += dx;
    this.goal.y += dy;
    this.cam.x += dx;
    this.cam.y += dy;
    this.steer(true);
  }
  steer(on: boolean) {
    if (this.steered !== on) this.onSteer?.(on);
    this.steered = on;
  }
  private fit() {
    const { items } = this.graph;
    const free = this.w - this.inset;
    if (!items.length || !free) return;
    const left = Math.min(...items.map((i) => (i.type === "front" ? i.x - this.size.stub : i.x)));
    const right = Math.max(...items.map((i) => i.x + i.w), this.size.w * 2 + this.size.gap);
    const top = Math.min(...items.map((i) => i.y)), bottom = Math.max(...items.map((i) => i.y + i.h));
    const side = this.size === wide ? 34 : 12;
    const z = Math.min(this.full ? 1.4 : 1.2, (free - side * 2) / (right - left), (this.h - (this.size === wide ? 130 : 150)) / (bottom - top));
    const zoom = Math.max(0.42, z);
    this.goal = { z: zoom, x: (free - (right + left) * zoom) / 2, y: (this.h - (bottom + top) * zoom) / 2 };
  }

  // --- One frame ---

  private step(dt: number) {
    const calm = still();
    const r = this.box.getBoundingClientRect();
    if (r.width !== this.w || r.height !== this.h) {
      this.w = r.width;
      this.h = r.height;
      const ratio = Math.min(2, devicePixelRatio || 1);
      this.canvas.width = r.width * ratio;
      this.canvas.height = r.height * ratio;
    }
    if (!this.steered) this.fit();
    if (!this.started || calm) {
      this.cam = { ...this.goal };
      if (this.graph.items.length) this.started = true;
    } else {
      const k = 1 - Math.exp(-dt * 7.5);
      for (const p of ["x", "y", "z"] as const) this.cam[p] += (this.goal[p] - this.cam[p]) * k;
    }

    // Blocks: springs that can be interrupted at any time.
    const seen = new Set<string>();
    for (const item of this.graph.items) {
      seen.add(item.id);
      let b = this.bodies.get(item.id);
      if (!b) {
        // A load balancer grows on the wire, everything else out of the clicked node.
        const from = item.type === "hub" && this.started ? { x: item.x + item.w / 2, y: item.y + item.h / 2 } : this.origin;
        b = from && !calm
          ? { x: from.x - item.w / 2, y: from.y - item.h / 2, s: 0.12, vx: 0, vy: 0, vs: 0 }
          : { x: item.x, y: item.y, s: calm ? 1 : 0.9, vx: 0, vy: 0, vs: 0 };
        this.bodies.set(item.id, b);
      }
      if (this.dragging === item.id) {
        b.vx = b.vy = 0;
      } else if (calm) {
        Object.assign(b, { x: item.x, y: item.y, s: 1 });
      } else {
        for (let n = 0; n < 3; n++) {
          const h = dt / 3;
          b.vx += ((item.x - b.x) * 190 - b.vx * 21) * h;
          b.vy += ((item.y - b.y) * 190 - b.vy * 21) * h;
          b.vs += ((1 - b.s) * 230 - b.vs * 20) * h;
          b.x += b.vx * h;
          b.y += b.vy * h;
          b.s += b.vs * h;
        }
      }
      const el = this.box.querySelector<HTMLElement>(`[data-node="${item.id}"]`);
      if (el) this.write(el, `translate(${b.x.toFixed(2)}px,${b.y.toFixed(2)}px) scale(${b.s.toFixed(3)})`);
    }
    for (const id of this.bodies.keys()) if (!seen.has(id)) this.bodies.delete(id);

    // Wires follow the blocks.
    this.curves.clear();
    for (const wire of this.graph.wires) {
      const end = this.portOf(wire.to, "in");
      const start = wire.from ? this.portOf(wire.from, "out") : end && { x: end.x - this.size.stub, y: end.y };
      if (!start || !end) continue;
      const curve = this.curve(start, end);
      this.curves.set(wire.id, curve);
      this.draw(wire.id, curve);
    }
    if (this.rubber) {
      const start = this.portOf(this.rubber.from, "out");
      if (start) this.draw("rubber", this.curve(start, this.rubber.to));
    }
    const mid = this.linkMid && this.curves.get(this.linkMid);
    const cut = mid && this.box.querySelector<HTMLElement>(".cut");
    if (mid && cut) {
      const p = bezier(mid, 0.5);
      this.write(cut, `translate(${p.x.toFixed(1)}px,${p.y.toFixed(1)}px) translate(-50%,-50%)`);
    }

    const view = `translate(${this.cam.x.toFixed(2)}px,${this.cam.y.toFixed(2)}px) scale(${this.cam.z.toFixed(4)})`;
    for (const el of this.box.querySelectorAll<HTMLElement>(".world")) this.write(el, view);
    const grid = `${this.cam.x.toFixed(1)}px ${this.cam.y.toFixed(1)}px/${(28 * this.cam.z).toFixed(2)}px`;
    if (this.written.get(this.box) !== grid) {
      this.written.set(this.box, grid);
      this.box.style.setProperty("--gx", `${this.cam.x}px`);
      this.box.style.setProperty("--gy", `${this.cam.y}px`);
      this.box.style.setProperty("--gz", `${28 * this.cam.z}px`);
    }
    this.traffic(calm ? 0 : dt, calm);
  }

  private write(el: HTMLElement, value: string) {
    if (this.written.get(el) === value) return;
    this.written.set(el, value);
    el.style.transform = value;
  }
  private curve(a: Point, d: Point): Curve {
    const reach = Math.max(26, Math.abs(d.x - a.x) * 0.48, d.x < a.x ? 120 : 0);
    return [a, { x: a.x + reach, y: a.y }, { x: d.x - reach, y: d.y }, d];
  }
  private draw(id: string, [a, b, c, d]: Curve) {
    const g = this.box.querySelector(`[data-wire="${id}"]`);
    // A perfectly flat line has no height, and a gradient on it would vanish.
    const path = `M${a.x.toFixed(1)} ${a.y.toFixed(1)}C${b.x.toFixed(1)} ${b.y.toFixed(1)} ${c.x.toFixed(1)} ${c.y.toFixed(1)} ${d.x.toFixed(1)} ${(d.y + 0.01).toFixed(2)}`;
    if (!g || this.written.get(g) === path) return;
    this.written.set(g, path);
    for (const p of g.children) p.setAttribute("d", path);
  }

  // --- Requests ---

  private traffic(dt: number, calm: boolean) {
    const g = this.canvas.getContext("2d")!;
    const ratio = this.canvas.width / (this.w || 1);
    g.setTransform(1, 0, 0, 1, 0, 0);
    g.clearRect(0, 0, this.canvas.width, this.canvas.height);
    if (calm) return;
    const { x, y, z } = this.cam;
    g.setTransform(ratio * z, 0, 0, ratio * z, ratio * x, ratio * y);
    g.globalCompositeOperation = "lighter";

    // Each reading of the counters becomes requests that are spread over the time
    // until the next one.
    for (const { front, server, lost } of arrivals(this.app)) {
      const f = this.app.fronts.find((o) => o.id === front);
      const pool = this.app.pools.find((p) => p.id === f?.pool);
      if (!f || this.packets.length > 160) continue;
      const legs = [`in-${f.id}`];
      if (pool && (server || lost)) legs.push(`w-${f.id}`);
      if (pool && server && pool.servers.length > 1) legs.push(`s-${server}`);
      this.packets.push({ wait: (Math.random() * STATUS_EVERY) / 1000, legs, leg: 0, t: 0, color: f.kind === "tcp" ? AQUA : Math.random() < 0.3 ? ICE : AZURE, lost });
    }

    this.packets = this.packets.filter((p) => {
      if ((p.wait -= dt) > 0) return true;
      const curve = this.curves.get(p.legs[p.leg]!);
      if (!curve) return false;
      const length = Math.hypot(curve[3].x - curve[0].x, curve[3].y - curve[0].y) || 1;
      p.t += (dt * 250) / length;
      const lost = p.lost && p.leg === p.legs.length - 1 && p.t > 0.6;
      const img = sprite(lost ? CORAL : p.color);
      const fade = p.leg === 0 ? Math.min(1, p.t * 1.6) : 1;
      for (let i = 0; i < 6; i++) {
        const back = p.t - (i * 5) / length;
        if (back < 0 || back > 1) continue;
        const at = bezier(curve, back), size = 19 - i * 2.4;
        g.globalAlpha = fade * (1 - i / 6) ** 1.6;
        g.drawImage(img, at.x - size / 2, at.y - size / 2, size, size);
      }
      if (p.t >= 1) {
        p.leg++;
        p.t = 0;
        if (p.leg === p.legs.length) {
          this.rings.push({ ...curve[3], at: 0, color: p.lost ? CORAL : p.color });
          return false;
        }
      }
      return true;
    });

    this.rings = this.rings.filter((ring) => {
      ring.at += dt * 2.2;
      if (ring.at >= 1) return false;
      g.globalAlpha = (1 - ring.at) * 0.7;
      g.strokeStyle = ring.color;
      g.lineWidth = 1.5;
      g.beginPath();
      g.arc(ring.x, ring.y, 7 + ring.at * 13, 0, Math.PI * 2);
      g.stroke();
      return true;
    });
    g.globalAlpha = 1;
  }
}
