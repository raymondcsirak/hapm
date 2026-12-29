import { Ban, Check, CornerUpRight, FileLock2, Globe, Lock, LockOpen, Maximize2, Minimize2, Minus, Network, Plug, Plus, Scan, Unlink, X } from "lucide-react";
import { type CSSProperties, type FormEvent, type PointerEvent, useEffect, useId, useLayoutEffect, useMemo, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { Engine, still } from "./engine";
import { type Item, layout, narrow, wide } from "./layout";
import { frontRate, ms, rate, serverLive } from "./live";
import {
  type App, balances, type Draft, finishDraft, type Front, type FrontKind, frontTitle, healthWord, host, hubId, type Pool, removeFront, removeServer, saveFront, saveLayout, type Server, setDraft, typeDraft, uid,
} from "./model";
import { Panel } from "./Panel";
import { getState, useStore } from "./store";
import { balanceIcons, Light, morph } from "./ui";

type Menu = { x: number; y: number; pool?: string; from?: string };

export function NetworkMap({ app, full, onFull }: { app: App; full: boolean; onFull: (on: boolean) => void }) {
  const box = useRef<HTMLDivElement>(null);
  const canvas = useRef<HTMLCanvasElement>(null);
  const engine = useRef<Engine>(null);
  const [width, setWidth] = useState(0);
  const [selected, setSelected] = useState<string>();
  const [menu, setMenu] = useState<Menu>();
  const [leaving, setLeaving] = useState<string[]>([]);
  const [linking, setLinking] = useState<string>();
  const [over, setOver] = useState<string>();
  const [steered, setSteered] = useState(false);
  const compact = width < 720;
  const size = compact ? narrow : wide;
  const graph = useMemo(() => layout(app, size), [app, size]);

  useLayoutEffect(() => {
    const e = (engine.current = new Engine(box.current!, canvas.current!));
    e.onSteer = setSteered;
    const watch = new ResizeObserver(([entry]) => setWidth(entry!.contentRect.width));
    watch.observe(box.current!);
    setWidth(box.current!.clientWidth);
    const wheel = (ev: WheelEvent) => {
      const zoom = ev.ctrlKey || ev.metaKey;
      if (!zoom && !e.full) return; // the page scrolls
      if ((ev.target as Element).closest(".panel")) return;
      ev.preventDefault();
      if (zoom) e.zoomBy(Math.exp(-ev.deltaY * 0.01), ev.clientX, ev.clientY);
      else e.panBy(-ev.deltaX, -ev.deltaY);
    };
    const el = box.current!;
    el.addEventListener("wheel", wheel, { passive: false });
    e.start();
    return () => {
      e.stop();
      watch.disconnect();
      el.removeEventListener("wheel", wheel);
    };
  }, []);

  const wire = selected?.startsWith("w-") ? graph.wires.find((w) => w.id === selected) : undefined;
  const item = graph.items.find((i) => i.id === selected);
  const open = !!item && !(item.type === "front" && item.front.draft) && !(item.type === "server" && item.server.draft);
  useLayoutEffect(() => {
    const e = engine.current!;
    Object.assign(e, { app, graph, size, full, inset: open && !compact ? 340 : 0, linkMid: wire?.id });
  }, [app, graph, size, full, open, compact, wire?.id]);
  useEffect(() => {
    engine.current!.steer(false);
  }, [full]);

  // --- Changes to the map ---

  const e = () => engine.current!;
  const comeFrom = (id: string, side: "in" | "out") => (e().origin = e().portOf(id, side));

  const attach = (from: string) => {
    comeFrom(from, "out");
    e().steer(false);
    setMenu(undefined);
    const front = app.fronts.find((f) => f.id === from);
    const pool = app.pools.find((p) => hubId(p) === from || p.id === front?.pool);
    const id = uid("x");
    setSelected(id);
    setDraft({ type: "server", id, app: app.id, text: "", from, pool: pool?.id, fresh: uid("p") });
  };
  const addFront = (kind: FrontKind) => {
    const { pool, from } = menu ?? {};
    e().origin = from ? e().portOf(from, "in") : undefined;
    e().steer(false);
    setMenu(undefined);
    const id = uid("f");
    setSelected(id);
    setDraft({ type: "front", id, app: app.id, text: "", kind, pool: pool ?? null });
  };
  const finish = (draft: Draft) => {
    setSelected(undefined);
    void finishDraft(app, draft);
  };
  useEffect(() => () => {
    if (!getState().draft?.saving) setDraft(undefined);
  }, []);

  /** Lets blocks shrink away before they leave the map. */
  const leave = (ids: string[], commit: () => void) => {
    setLeaving(ids);
    setSelected(undefined);
    setTimeout(() => (commit(), setLeaving([])), 210);
  };
  const dropServer = (pool: Pool, x: Server) => leave([x.id], () => (x.draft ? setDraft(undefined) : void removeServer(pool, x)));
  const dropFront = (f: Front) => leave([f.id], () => (f.draft ? setDraft(undefined) : void removeFront(f)));
  const link = (frontId: string, target: Item) => {
    const front = app.fronts.find((f) => f.id === frontId);
    if (!front || target.type === "front" || !target.pool.backend || front.pool === target.pool.id) return;
    void saveFront(front, { backend_id: target.pool.backend.id });
  };

  // --- Pointer ---

  const drag = useRef<{ mode: "pan" | "node" | "link"; id: string; x: number; y: number; moved: boolean; grab: { x: number; y: number } }>(null);
  const suppress = useRef(false);
  const down = (ev: PointerEvent) => {
    const t = ev.target as HTMLElement;
    suppress.current = false;
    if (ev.button || t.closest(".panel, .tools, .menu, input, .cut, .firstrun")) return;
    const node = t.closest<HTMLElement>("[data-node]")?.dataset.node;
    const port = t.closest<HTMLElement>("[data-port]")?.dataset.port;
    if (node && t.closest(".node button.mini")) return;
    if (!node && ev.pointerType === "touch" && !full) return;
    const body = node ? e().bodies.get(node) : undefined;
    const at = e().toWorld(ev.clientX, ev.clientY);
    const linkable = port === "out" && app.fronts.some((f) => f.id === node && !f.draft && !f.redirect);
    if (port && !linkable) return;
    drag.current = { mode: linkable ? "link" : node ? "node" : "pan", id: node ?? "", x: ev.clientX, y: ev.clientY, moved: false, grab: { x: at.x - (body?.x ?? 0), y: at.y - (body?.y ?? 0) } };
  };
  const targetAt = (ev: PointerEvent) => {
    const id = document.elementsFromPoint(ev.clientX, ev.clientY).map((el) => el.closest<HTMLElement>("[data-node]")?.dataset.node).find(Boolean);
    const found = graph.items.find((i) => i.id === id);
    return found && found.type !== "front" && !(found.type === "server" && found.server.draft) ? found : undefined;
  };
  const move = (ev: PointerEvent) => {
    const d = drag.current;
    if (!d) return;
    if (!d.moved) {
      if (Math.hypot(ev.clientX - d.x, ev.clientY - d.y) < 5) return;
      d.moved = true;
      box.current!.setPointerCapture(ev.pointerId);
      if (d.mode === "link") setLinking(d.id);
      if (d.mode === "node") e().dragging = d.id;
    }
    const at = e().toWorld(ev.clientX, ev.clientY);
    if (d.mode === "pan") {
      e().panBy(ev.clientX - d.x, ev.clientY - d.y);
      Object.assign(d, { x: ev.clientX, y: ev.clientY });
    } else if (d.mode === "node") {
      const b = e().bodies.get(d.id);
      if (b) Object.assign(b, { x: at.x - d.grab.x, y: at.y - d.grab.y });
    } else {
      e().rubber = { from: d.id, to: at };
      setOver(targetAt(ev)?.id);
    }
  };
  const up = (ev: PointerEvent) => {
    const d = drag.current;
    drag.current = null;
    if (!d) return;
    suppress.current = d.moved;
    if (d.mode === "pan" && !d.moved) return setSelected(undefined), setMenu(undefined);
    if (!d.moved) return;
    if (d.mode === "node") {
      const target = graph.items.find((i) => i.id === d.id), b = e().bodies.get(d.id);
      e().dragging = undefined;
      if (target && b) {
        const old = app.moved[d.id] ?? { x: 0, y: 0 };
        void saveLayout(app, { ...app.moved, [d.id]: { x: Math.round(old.x + b.x - target.x), y: Math.round(old.y + b.y - target.y) } });
      }
    }
    if (d.mode === "link") {
      const target = targetAt(ev);
      e().rubber = undefined;
      setLinking(undefined);
      setOver(undefined);
      if (target) link(d.id, target);
      else attach(d.id);
    }
  };

  useEffect(() => {
    const key = (ev: KeyboardEvent) => {
      const t = ev.target as Element;
      if (t.closest?.("dialog") || (t.closest?.("input,textarea,select") && !t.closest(".panel"))) return;
      if (ev.key === "Escape") {
        if (selected || menu) setSelected(undefined), setMenu(undefined);
        else if (full) onFull(false);
      }
    };
    addEventListener("keydown", key);
    return () => removeEventListener("keydown", key);
  });

  const select = (id: string) => {
    if (suppress.current) return;
    setMenu(undefined);
    setSelected(id === selected ? undefined : id);
  };
  const openMenu = (id: string, pool: string) => {
    const p = e().portOf(id, "in")!, r = box.current!.getBoundingClientRect(), zero = e().toWorld(r.left, r.top), one = e().toWorld(r.left + 100, r.top);
    const z = 100 / (one.x - zero.x);
    setMenu({ x: Math.max(12, Math.min(r.width - 232, (p.x - zero.x) * z - 232)), y: Math.max(12, Math.min(r.height - 200, (p.y - zero.y) * z - 50)), pool, from: id });
  };

  // Beside the map if there is room, otherwise a sheet below it.
  const panel = (i: Item) => <Panel key={i.id} sheet={compact} app={app} item={i} onClose={() => setSelected(undefined)} onRemoveServer={dropServer} onRemoveFront={dropFront} />;
  useEffect(() => {
    if (open && compact && !full) box.current!.scrollIntoView({ block: "start", behavior: still() ? "auto" : "smooth" });
  }, [open]);

  const { draft } = useStore();
  return (
    <div
      ref={box}
      className={`map glass${full ? " full" : ""}${compact ? " compact" : ""}${linking ? " linking" : ""}`}
      style={{ "--nw": `${size.w}px`, "--nh": `${size.h}px`, "--hub": `${size.hub}px` } as CSSProperties}
      onPointerDown={down}
      onPointerMove={move}
      onPointerUp={up}
      onPointerCancel={up}
    >
      <svg className="wires" aria-hidden>
        <defs>
          <linearGradient id="fade-web"><stop offset="0" stopColor="#5aa9ff" stopOpacity="0" /><stop offset="1" stopColor="#5aa9ff" /></linearGradient>
          <linearGradient id="fade-tcp"><stop offset="0" stopColor="#4fe3da" stopOpacity="0" /><stop offset="1" stopColor="#4fe3da" /></linearGradient>
        </defs>
        <g className="world">
          {graph.wires.map((w) => (
            <g
              key={w.id}
              data-wire={w.id}
              className={`wire ${w.tone}${w.from ? "" : " entry"}${w.off ? " off" : ""}${w.draft ? " draft" : ""}${selected === w.id ? " selected" : ""}${leaving.some((l) => w.to === l || w.from === l) ? " leaving" : ""}`}
              onClick={w.front && !w.draft ? () => select(w.id) : undefined}
            >
              <path className="halo" />
              <path className="core" pathLength={1} />
              {w.front && <path className="hit" />}
            </g>
          ))}
          {linking && (
            <g data-wire="rubber" className={`wire ${app.fronts.find((f) => f.id === linking)?.kind} draft`}>
              <path className="halo" />
              <path className="core" pathLength={1} />
            </g>
          )}
        </g>
      </svg>
      <canvas ref={canvas} aria-hidden />
      <div className="world">
        {graph.items.map((i) => (
          <Node
            key={i.id}
            item={i}
            className={`${selected === i.id ? " selected" : ""}${leaving.includes(i.id) ? " leaving" : ""}${over === i.id ? " target" : ""}`}
            onSelect={() => select(i.id)}
            onOut={() => suppress.current || attach(i.id)}
            onIn={() => i.type !== "front" && openMenu(i.id, i.pool.id)}
            onFinish={finish}
            onCancel={() => (i.type === "front" ? dropFront(i.front) : i.type === "server" && dropServer(i.pool, i.server))}
          />
        ))}
        {wire && (
          <button
            className="cut"
            onClick={() => {
              const front = app.fronts.find((f) => f.id === wire.front)!;
              setSelected(undefined);
              void saveFront(front, { backend_id: 0 });
            }}
          >
            <Unlink size={16} /> Disconnect
          </button>
        )}
      </div>

      <div className="tools left">
        {app.fronts.length > 0 && (
          <button className="primary" disabled={!!draft} onClick={() => setMenu(menu && !menu.from ? undefined : { x: 16, y: 68 })}>
            <Plus size={18} /> Add frontend
          </button>
        )}
      </div>
      <div className="tools right" style={{ "--shift": open && !compact ? "-340px" : "0px" } as CSSProperties}>
        {Object.keys(app.moved).length > 0 && (
          <button onClick={() => (e().steer(false), void saveLayout(app, {}))} title="Put every block back in its place">
            <Network size={17} /> Tidy up
          </button>
        )}
        {steered && <button className="icon" aria-label="Fit the map" title="Fit the map" onClick={() => e().steer(false)}><Scan size={18} /></button>}
        <button className="icon" aria-label="Zoom out" title="Zoom out" onClick={() => e().zoomBy(1 / 1.25)}><Minus size={18} /></button>
        <button className="icon" aria-label="Zoom in" title="Zoom in" onClick={() => e().zoomBy(1.25)}><Plus size={18} /></button>
        <button className="icon" aria-label={full ? "Back to the app" : "Full screen"} title={full ? "Back to the app" : "Full screen"} onClick={() => morph(() => onFull(!full))}>
          {full ? <Minimize2 size={18} /> : <Maximize2 size={18} />}
        </button>
      </div>

      {menu && (
        <div className="menu glass" style={{ left: menu.x, top: menu.y }} role="menu" aria-label="New frontend">
          <button role="menuitem" autoFocus onClick={() => addFront("web")}><Globe size={18} /><span>Web address<small>A domain, on ports 80 and 443</small></span></button>
          <button role="menuitem" onClick={() => addFront("port")}><Plug size={18} /><span>TCP port<small>SSH, databases, game servers</small></span></button>
          <button role="menuitem" onClick={() => addFront("pass")}><FileLock2 size={18} /><span>HTTPS passthrough<small>A domain, without decrypting it</small></span></button>
        </div>
      )}

      {!app.fronts.length && !app.pools.length && (
        <div className="firstrun">
          <h2>How do people reach {app.name}?</h2>
          <div>
            <button className="glass" onClick={() => addFront("web")}><Globe size={26} strokeWidth={1.6} /><b>Web address</b><span>A domain such as app.example.com</span></button>
            <button className="glass" onClick={() => addFront("port")}><Plug size={26} strokeWidth={1.6} /><b>TCP port</b><span>Pass one port straight through</span></button>
            <button className="glass" onClick={() => addFront("pass")}><FileLock2 size={26} strokeWidth={1.6} /><b>HTTPS passthrough</b><span>A domain, without decrypting it</span></button>
          </div>
        </div>
      )}

      {open && item && (compact ? createPortal(panel(item), document.body) : panel(item))}
    </div>
  );
}

// --- Blocks -----------------------------------------------------------------

type NodeProps = { item: Item; className: string; onSelect: () => void; onOut: () => void; onIn: () => void; onFinish: (draft: Draft) => void; onCancel: () => void };

function Node({ item, className, ...on }: NodeProps) {
  const port = (side: "in" | "out", label: string, click: () => void) => (
    <button className={`port ${side}`} data-port={side} aria-label={label} title={label} onClick={click}><Plus size={14} strokeWidth={2.6} /></button>
  );
  if (item.type === "hub") {
    const Icon = balanceIcons[item.pool.balance];
    const title = balances[item.pool.balance].title;
    return (
      <div className={`hub${className}`} data-node={item.id}>
        <button className="face" onClick={on.onSelect} aria-label={`Load balancing: ${title}. Change it`} title="Change the load balancing">
          <Icon key={item.pool.balance} strokeWidth={1.7} />
        </button>
        <span className="caption">{title}</span>
        {port("in", "Link another frontend", on.onIn)}
        {port("out", "Attach a backend", on.onOut)}
      </div>
    );
  }
  const isFront = item.type === "front";
  const draft = isFront ? item.front.draft : item.server.draft;
  const dim = isFront ? !item.front.on : item.server.state !== "active";
  const lonely = isFront && !draft && !item.pool && !item.front.redirect;
  const single = item.type === "server" && item.pool.servers.length === 1;
  return (
    <div
      className={`node ${item.type} ${isFront ? item.front.kind : item.server.health}${draft ? " draft" : ""}${dim ? " dim" : ""}${lonely ? " lonely" : ""}${className}`}
      data-node={item.id}
    >
      {draft ? <DraftForm draft={draft} onFinish={on.onFinish} onCancel={on.onCancel} /> : <button className="face" onClick={on.onSelect}>{isFront ? <FrontFace front={item.front} /> : <ServerFace server={item.server} pool={item.pool} />}</button>}
      {isFront && !draft && !item.front.redirect && port("out", `Attach a backend to ${frontTitle(item.front)}`, on.onOut)}
      {isFront && <i className="socket" />}
      {!isFront && (single && !draft ? port("in", "Link another frontend", on.onIn) : <i className="socket" />)}
    </div>
  );
}

function FrontFace({ front: f }: { front: Front }) {
  useStore(); // for the rate
  const secure = f.certificate?.status === "active";
  const Icon = f.redirect ? CornerUpRight : f.kind === "tcp" ? (f.port ? Plug : FileLock2) : secure ? Lock : f.certificate ? LockOpen : Globe;
  const kind = f.kind === "tcp" ? (f.port ? f.service!.name : "HTTPS passthrough") : !f.certificate ? "Plain HTTP" : secure ? "HTTPS" : f.certificate.status === "failed" ? "No certificate yet" : "Getting a certificate…";
  const words = [f.redirect && `To ${f.redirect.url.replace(/^https?:\/\//, "")}`, kind, f.domains.length > 1 && `+${f.domains.length - 1} more`, f.access].filter(Boolean);
  const live = f.on && (f.pool || f.redirect);
  return (
    <>
      <span className="glyph"><Icon size={20} strokeWidth={1.8} /></span>
      <span className="words"><b>{frontTitle(f)}</b><small className="split"><span>{!f.on ? "Switched off" : live ? words.join(", ") : "Click the node to attach a backend"}</span>{live && <em>{rate(frontRate(f))}/s</em>}</small></span>
    </>
  );
}

function ServerFace({ server: x, pool }: { server: Server; pool: Pool }) {
  const live = serverLive(useStore().status, pool, x);
  const up = x.health === "up" && x.state === "active";
  return (
    <>
      <Light state={x.state === "maintenance" ? "off" : x.state === "drain" ? "idle" : x.health} />
      <span className="words"><b className="mono">{host(x)}</b><small>{healthWord(x)}{up && live.response > 0 && `, ${ms(live.response)}`}{x.weight > 1 && `, weight ${x.weight}`}</small></span>
      {pool.servers.length > 1 && live.share !== undefined && <span className="value">{Math.round(live.share * 100)}<small>%</small></span>}
      {pool.servers.length === 1 && up && <span className="value">{rate(live.rate)}<small>/s</small></span>}
      <i className="share" style={{ scale: `${live.share ?? 0} 1` }} />
    </>
  );
}

const drafts = { server: ["Backend", "10.0.10.5:8080"], web: ["Domain", "app.example.com"], port: ["Port to open", "2222"], pass: ["Domain", "vpn.example.com"] };

function DraftForm({ draft, onFinish, onCancel }: { draft: Draft; onFinish: NodeProps["onFinish"]; onCancel: () => void }) {
  const input = useRef<HTMLInputElement>(null);
  const id = useId();
  useEffect(() => {
    // After the block has begun to move, so that focus does not scroll the page.
    const timer = setTimeout(() => input.current?.focus({ preventScroll: true }), 60);
    return () => clearTimeout(timer);
  }, []);
  const [label, placeholder] = drafts[draft.type === "server" ? "server" : draft.kind];
  const send = (e: FormEvent) => (e.preventDefault(), draft.saving || onFinish(draft));
  return (
    <form className="face" onSubmit={send} onKeyDown={(e) => e.key === "Escape" && (e.stopPropagation(), draft.saving || onCancel())}>
      <span className="row">
        <label htmlFor={id}>{label}</label>
        {draft.saving ? (
          <i className="spinner" />
        ) : (
          <>
            <button className="mini go" aria-label="Add" title="Add"><Check size={15} strokeWidth={2.6} /></button>
            <button className="mini" type="button" aria-label="Cancel" title="Cancel" onClick={onCancel}><X size={15} /></button>
          </>
        )}
      </span>
      <input id={id} ref={input} className="mono" value={draft.text} placeholder={placeholder} onChange={(e) => typeDraft(e.target.value)} readOnly={draft.saving} autoComplete="off" autoCapitalize="none" spellCheck={false} inputMode={draft.type === "front" && draft.kind === "port" ? "numeric" : undefined} aria-invalid={!!draft.error} />
      {draft.error && <p className="wrong" role="alert"><Ban size={14} /> {draft.error}</p>}
    </form>
  );
}
