import { Plus, TriangleAlert } from "lucide-react";
import { type CSSProperties, type PointerEvent, useMemo, useState } from "react";
import { api } from "./api";
import { Spark } from "./Chart";
import { layout, narrow } from "./layout";
import { appRate, rate, series } from "./live";
import { type App, frontTitle, servers, trouble } from "./model";
import { save, useStore } from "./store";
import { AppIcon, appIcons, Dialog, Field } from "./ui";

/** The front page. */
export function Home({ apps, onAdd }: { apps: App[]; onAdd: () => void }) {
  const all = apps.flatMap(servers);
  const bad = all.filter((x) => x.state !== "maintenance" && (x.health === "down" || x.health === "unresolved")).length;
  const total = apps.reduce((sum, a) => sum + appRate(a), 0);
  if (!apps.length) {
    return (
      <div className="welcome">
        <h1>What do you want to put online?</h1>
        <p className="quiet">An app is one thing you run, such as Jellyfin or a website. It gets its own map of the addresses that people use and the machines that answer.</p>
        <button className="primary" onClick={onAdd}>
          <Plus size={18} /> New app
        </button>
      </div>
    );
  }
  return (
    <>
      <header className="top">
        <div>
          <h1>Apps</h1>
          <p className="quiet">
            {rate(total)} requests a second to {all.length} {all.length === 1 ? "backend" : "backends"}
            {bad ? `, ${bad} down` : ""}
          </p>
        </div>
        <button className="primary" onClick={onAdd}>
          <Plus size={18} /> New app
        </button>
      </header>
      <ul className="apps">
        {apps.map((a, i) => (
          <li key={a.id} style={{ "--i": Math.min(i, 12) } as CSSProperties}>
            <AppCard app={a} />
          </li>
        ))}
      </ul>
    </>
  );
}

function AppCard({ app }: { app: App }) {
  const { traffic } = useStore();
  const requests = useMemo(() => series(traffic, app).requests, [traffic, app]);
  const now = appRate(app);
  const wrong = trouble(app);
  const [first, ...more] = app.fronts;
  // The light follows the pointer.
  const glow = (e: PointerEvent<HTMLElement>) => {
    const r = e.currentTarget.getBoundingClientRect();
    e.currentTarget.style.setProperty("--mx", `${e.clientX - r.left}px`);
    e.currentTarget.style.setProperty("--my", `${e.clientY - r.top}px`);
  };
  return (
    <a className={`card glass${wrong ? " trouble" : ""}`} href={`#app/${app.id}`} onPointerMove={glow}>
      <div className="head">
        <span className="tile" style={{ viewTransitionName: `icon-${app.id}` }}>
          <AppIcon name={app.icon} size={22} />
        </span>
        <div>
          <h2 style={{ viewTransitionName: `name-${app.id}` }}>{app.name}</h2>
          <p className="quiet">{first ? frontTitle(first) + (more.length ? ` and ${more.length} more` : "") : "Nothing connected yet"}</p>
        </div>
      </div>
      <MiniMap app={app} />
      <div className="foot">
        {wrong ? (
          <span className="bad">
            <TriangleAlert size={16} /> {wrong}
          </span>
        ) : (
          <span className="quiet">{summary(app)}</span>
        )}
        {requests.some(Boolean) && <Spark values={requests} />}
        {now > 0 && (
          <strong>
            {rate(now)}
            <small>/s</small>
          </strong>
        )}
      </div>
    </a>
  );
}

/** How an app is doing, if nothing is wrong. */
export function summary(app: App) {
  const all = servers(app);
  if (!all.length) return app.fronts.some((f) => f.redirect) ? "Redirects visitors" : "Not connected yet";
  if (all.some((x) => x.health === "checking")) return "Checking its backends…";
  return all.length === 1 ? "Its backend is up" : all.length === 2 ? "Both backends are up" : `All ${all.length} backends are up`;
}

/** The app's real map, small. */
function MiniMap({ app }: { app: App }) {
  const { items, wires } = useMemo(() => layout({ ...app, moved: {} }, { ...narrow, w: 64, h: 26, gap: 190, stub: 42, row: 40, hub: 72 }), [app]);
  if (!items.length) return <div className="mini-map" />;
  const by = new Map(items.map((i) => [i.id, i.type === "hub" ? { ...i, x: i.x + 22, y: i.y + 22, w: 28, h: 28 } : i]));
  const blocks = [...by.values()];
  const top = Math.min(...blocks.map((i) => i.y)), height = Math.max(...blocks.map((i) => i.y + i.h)) - top;
  // A flat line has no height, and then no gradient or glow either.
  const path = (x1: number, y1: number, x2: number, y2: number) => `M${x1} ${y1}C${(x1 + x2) / 2} ${y1} ${(x1 + x2) / 2} ${y2} ${x2} ${y2 + 0.01}`;
  return (
    <svg className="mini-map" viewBox={`-46 ${top - 6 - Math.max(0, 92 - height) / 2} 368 ${Math.max(height, 92) + 12}`} aria-hidden>
      {wires.map((w) => {
        const b = by.get(w.to)!, a = w.from ? by.get(w.from)! : undefined;
        const d = path(a ? a.x + a.w : b.x - 42, a ? a.y + a.h / 2 : b.y + b.h / 2, b.x, b.y + b.h / 2);
        return (
          <g key={w.id} className={`${w.tone}${w.off ? " off" : ""}${a ? "" : " entry"}`}>
            <path d={d} />
            {!w.off && <path className="flow" d={d} pathLength={100} />}
          </g>
        );
      })}
      {blocks.map((i) =>
        i.type === "hub" ? (
          <circle key={i.id} className="hub" cx={i.x + 14} cy={i.y + 14} r="11" />
        ) : (
          <rect key={i.id} className={i.type === "front" ? i.front.kind : i.server.health} x={i.x} y={i.y} width={i.w} height={i.h} rx="8" />
        ),
      )}
    </svg>
  );
}

/** Makes an app and opens it, or renames one. */
export function AppDialog({ app, onClose }: { app?: App; onClose: () => void }) {
  const [name, setName] = useState(app?.name ?? "");
  const [icon, setIcon] = useState(app?.icon || "cloud");
  return (
    <Dialog
      title={app ? "Edit app" : "New app"}
      submit={app ? "Save" : "Create app"}
      onClose={onClose}
      onSubmit={async () => {
        let id = 0;
        const wrong = await save(async () => (id = (await api.saveApp(name.trim(), icon, app?.id)).id), undefined, true);
        if (wrong) throw new Error(wrong);
        if (!app) location.hash = `app/${id}`;
      }}
    >
      <Field label="Name">{(p) => <input {...p} value={name} onChange={(e) => setName(e.target.value)} required maxLength={100} placeholder="Jellyfin" autoFocus autoComplete="off" />}</Field>
      <fieldset className="field">
        <legend>Icon</legend>
        <div className="icons">
          {Object.entries(appIcons).map(([key, { title }]) => (
            <label key={key} title={title}>
              <input type="radio" name="icon" checked={key === icon} onChange={() => setIcon(key)} aria-label={title} />
              <AppIcon name={key} size={22} />
            </label>
          ))}
        </div>
      </fieldset>
    </Dialog>
  );
}
