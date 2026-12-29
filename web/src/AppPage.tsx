import { ArrowUpRight, ChevronLeft, Pencil, Trash2, TriangleAlert, Undo2 } from "lucide-react";
import { useMemo, useState } from "react";
import { api } from "./api";
import { AppDialog, summary } from "./Apps";
import { Chart } from "./Chart";
import { appRate, bytes, ms, num, rate, recent, series, serverLive } from "./live";
import { NetworkMap } from "./Map";
import { type App, healthWord, host, trouble } from "./model";
import { save, undo, useStore } from "./store";
import { AppIcon, Dialog, Light } from "./ui";

const today = new Intl.DateTimeFormat(undefined, { hour: "2-digit", minute: "2-digit" });
const earlier = new Intl.DateTimeFormat(undefined, { day: "numeric", month: "short" });
const when = (time: string) => (new Date(time).toDateString() === new Date().toDateString() ? today : earlier).format(new Date(time));

/** The homepage of one app: its map, its traffic and its changes. */
export function AppPage({ app, full, setFull }: { app: App; full: boolean; setFull: (on: boolean) => void }) {
  const [dialog, setDialog] = useState<"edit" | "delete">();
  const { applies, status, traffic } = useStore();
  const past = useMemo(() => series(traffic, app), [traffic, app]);
  const interval = traffic?.interval ?? 10;
  const wrong = trouble(app);
  const all = app.pools.flatMap((p) => p.servers.filter((x) => !x.draft).map((x) => ({ x, p })));
  const web = app.fronts.find((f) => f.host && f.on && (f.pool || f.redirect) && f.domains.some((d) => !d.startsWith("*")));
  const site = web && `${web.certificate?.status === "active" ? "https" : "http"}://${web.domains.find((d) => !d.startsWith("*"))}`;
  const http = app.fronts.some((f) => f.host);
  const changes = applies.filter((a) => a.app_id === app.id && !a.error).slice(0, 6);
  const chart = { interval };
  return (
    <>
      <header className="top app">
        <a className="button icon back" href="#apps" aria-label="All apps" title="All apps">
          <ChevronLeft size={22} />
        </a>
        <span className="tile" style={{ viewTransitionName: `icon-${app.id}` }}>
          <AppIcon name={app.icon} size={24} />
        </span>
        <div>
          <h1 style={{ viewTransitionName: `name-${app.id}` }}>{app.name}</h1>
          <p className={wrong ? "bad" : "quiet"}>
            {wrong ? (
              <>
                <TriangleAlert size={16} /> {wrong}
              </>
            ) : (
              summary(app)
            )}
          </p>
        </div>
        <div className="actions">
          {site && (
            <a className="button open" href={site} target="_blank" rel="noreferrer" title={site}>
              Open <ArrowUpRight size={17} />
            </a>
          )}
          <button className="icon" aria-label="Edit app" title="Edit app" onClick={() => setDialog("edit")}>
            <Pencil size={17} />
          </button>
          <button className="icon" aria-label="Delete app" title="Delete app" onClick={() => setDialog("delete")}>
            <Trash2 size={17} />
          </button>
        </div>
      </header>

      <NetworkMap app={app} full={full} onFull={setFull} />

      {app.fronts.some((f) => !f.draft) && (
        <section className="charts" aria-label="Traffic">
          <Chart {...chart} title={http ? "Requests" : "Connections"} now={appRate(app)} values={past.requests} format={(v) => `${num(v)}/s`} />
          {http && <Chart {...chart} title="Response time" now={recent(past.response)} values={past.response} format={(v) => (v ? ms(v) : "–")} />}
          <Chart {...chart} title="Data" now={recent(past.bytes)} values={past.bytes} format={(v) => `${bytes(v)}/s`} />
          {http && <Chart {...chart} title="Server errors" now={recent(past.errors)} values={past.errors} format={(v) => `${num(v)}/s`} tone="errors" />}
        </section>
      )}
      {(all.length > 0 || changes.length > 0) && (
        <section className="lower">
          {all.length > 0 && (
            <div className="glass block">
              <h2>Backends</h2>
              <table>
                <thead>
                  <tr>
                    <th>Address</th>
                    <th className="wide start">Share of requests</th>
                    <th>Requests</th>
                    {http && <th>Response</th>}
                    <th className="wide">Open</th>
                  </tr>
                </thead>
                <tbody>
                  {all.map(({ x, p }) => {
                    const live = serverLive(status, p, x);
                    const word = healthWord(x);
                    return (
                      <tr key={x.id}>
                        <th scope="row">
                          <Light state={x.state === "active" ? x.health : "idle"} />
                          <span className="mono">{host(x)}</span>
                          {word !== "Up" && <small className={x.health === "up" || x.health === "checking" ? "quiet" : "bad"}>{word}</small>}
                        </th>
                        <td className="wide">
                          <span className="bar" role="img" aria-label={`${Math.round((live.share ?? 0) * 100)}%`}>
                            <i style={{ width: `${(live.share ?? 0) * 100}%` }} />
                          </span>
                        </td>
                        <td>{rate(live.rate)}/s</td>
                        {http && <td>{live.response ? ms(live.response) : "–"}</td>}
                        <td className="wide">{live.open}</td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
          )}
          <div className="glass block">
            <h2>Changes</h2>
            {changes.length ? (
              <ol className="log">
                {changes.map((c) => (
                  <li key={c.id}>
                    <span>
                      {c.action}
                      <time dateTime={c.time}>{when(c.time)}</time>
                    </span>
                    {c.undo && (
                      <button className="link" onClick={undo}>
                        <Undo2 size={15} /> Undo
                      </button>
                    )}
                  </li>
                ))}
              </ol>
            ) : (
              <p className="quiet">What you change on the map is listed here, and you can take it back.</p>
            )}
          </div>
        </section>
      )}
      {dialog === "edit" && <AppDialog app={app} onClose={() => setDialog(undefined)} />}
      {dialog === "delete" && (
        <Dialog
          title={`Delete ${app.name}?`}
          submit="Delete app"
          danger
          onClose={() => setDialog(undefined)}
          onSubmit={async () => {
            const wrong = await save(() => api.deleteApp(app.id), undefined, true);
            if (wrong) throw new Error(wrong);
            location.hash = "apps";
          }}
        >
          <p>{app.fronts.length ? `Its ${app.fronts.length === 1 ? "address stops" : "addresses stop"} working at once. ` : ""}You can undo this.</p>
        </Dialog>
      )}
    </>
  );
}
