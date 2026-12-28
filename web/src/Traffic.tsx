import { type PointerEvent, useEffect, useState } from "react";
import type { Data } from "./App";
import { api, type Series, type TrafficData } from "./api";
import { ErrorText, message } from "./ui";

const number = new Intl.NumberFormat(undefined, { maximumSignificantDigits: 3 });
const count = new Intl.NumberFormat(undefined, { maximumFractionDigits: 0 });
const time = new Intl.DateTimeFormat(undefined, { timeStyle: "short" });

const perSecond = (value: number) => `${number.format(value)}/s`;

export function bytes(value: number) {
  const units = ["B", "kB", "MB", "GB", "TB"];
  let i = 0;
  while (value >= 1000 && i < units.length - 1) {
    value /= 1000;
    i++;
  }
  return `${number.format(value)} ${units[i]}`;
}

const sum = (values: number[]) => values.reduce((a, b) => a + b, 0);
/** The average of the last minute, which jumps around less than one value. */
const now = (values: number[]) => {
  const last = values.slice(-6);
  return last.length ? sum(last) / last.length : 0;
};

export function Traffic({ hosts, services }: Data) {
  const [traffic, setTraffic] = useState<TrafficData>();
  const [error, setError] = useState("");
  useEffect(() => {
    const load = async () => {
      try {
        setTraffic(await api.traffic());
        setError("");
      } catch (e) {
        setError(message(e));
      }
    };
    void load();
    const timer = setInterval(() => document.hidden || void load(), 10_000);
    return () => clearInterval(timer);
  }, []);
  if (!traffic) return <ErrorText>{error}</ErrorText>;
  const { interval, total } = traffic;
  const minutes = Math.round((total.requests.length * interval) / 60);
  const chart = { interval };
  return (
    <>
      <div className="title">
        <h1>Traffic</h1>
        <span className="quiet">{minutes < 1 ? "Collecting the first minute" : minutes < 60 ? `The last ${minutes} min` : "The last hour"}</span>
      </div>
      <ErrorText>{error}</ErrorText>
      <div className="charts">
        <Chart {...chart} title="Requests" values={total.requests} format={perSecond} />
        <Chart {...chart} title="Server errors (5xx)" values={total.errors} format={perSecond} bad />
        <Chart {...chart} title="Data" values={total.bytes} format={(v) => `${bytes(v)}/s`} />
      </div>
      <Table title="Hosts" unit="Requests" interval={interval} rows={hosts.map((h) => ({ id: h.id, name: h.domains.join(", ") }))} series={traffic.hosts} />
      {services.length > 0 && (
        <Table title="TCP services" unit="Connections" interval={interval} rows={services} series={traffic.services} />
      )}
      <p className="hint">Counted since HAPM started, at most an hour. Long downloads and open connections count once they end.</p>
    </>
  );
}

/** One measure over time. Points show their value in the heading. */
function Chart({ title, values, interval, format, bad }: { title: string; values: number[]; interval: number; format: (v: number) => string; bad?: boolean }) {
  const [at, setAt] = useState<number>();
  const peak = Math.max(...values, 0);
  const index = at === undefined ? undefined : Math.min(at, values.length - 1);
  const when = (i: number) => time.format(Date.now() - (values.length - 1 - i) * interval * 1000);
  const move = (e: PointerEvent<SVGSVGElement>) => {
    const box = e.currentTarget.getBoundingClientRect();
    setAt(Math.max(0, Math.round(((e.clientX - box.left) / box.width) * (values.length - 1))));
  };
  const shown = index === undefined || index < 0 ? undefined : values[index];
  return (
    <figure className={bad ? "chart errors" : "chart"}>
      <figcaption>
        <span>{title}</span>
        <strong>{format(shown ?? now(values))}</strong>
        <span className="quiet">{shown === undefined ? "now" : `at ${when(index!)}`}</span>
      </figcaption>
      <svg
        viewBox="0 0 100 100"
        preserveAspectRatio="none"
        role="img"
        aria-label={`${title}: ${format(now(values))} now, ${format(peak)} at most`}
        onPointerMove={move}
        onPointerDown={move}
        onPointerLeave={() => setAt(undefined)}
      >
        <Line values={values} peak={peak} area />
        {shown !== undefined && values.length > 1 && (
          <line className="cursor" x1={(index! / (values.length - 1)) * 100} x2={(index! / (values.length - 1)) * 100} y1="0" y2="100" />
        )}
      </svg>
      <div className="axis">
        <span>{values.length > 1 && when(0)}</span>
        <span>Peak {format(peak)}</span>
      </div>
    </figure>
  );
}

function Line({ values, peak, area }: { values: number[]; peak: number; area?: boolean }) {
  if (values.length < 2) return null;
  const points = values.map((v, i) => `${((i / (values.length - 1)) * 100).toFixed(2)},${(97 - (peak ? v / peak : 0) * 92).toFixed(2)}`);
  return (
    <>
      {area && <polygon points={`0,100 ${points.join(" ")} 100,100`} />}
      <polyline points={points.join(" ")} />
    </>
  );
}

function Table({
  title,
  unit,
  interval,
  rows,
  series,
}: {
  title: string;
  unit: string;
  interval: number;
  rows: { id: number; name: string }[];
  series: (Series & { id: number })[];
}) {
  const totals = rows
    .map((row) => ({ ...row, series: series.find((s) => s.id === row.id) }))
    .flatMap(({ series, ...row }) => (series ? [{ ...row, series, bytes: sum(series.bytes) * interval }] : []))
    .sort((a, b) => b.bytes - a.bytes);
  if (totals.length === 0) return null;
  return (
    <div className="table">
      <table>
        <thead>
          <tr>
            <th scope="col">{title}</th>
            <th scope="col" className="wide">
              {unit} over time
            </th>
            <th scope="col">Now</th>
            <th scope="col">{unit}</th>
            <th scope="col">Errors</th>
            <th scope="col">Data</th>
          </tr>
        </thead>
        <tbody>
          {totals.map(({ id, name, series, bytes: data }) => {
            const errors = Math.round(sum(series.errors) * interval);
            return (
              <tr key={id}>
                <th scope="row">{name}</th>
                <td className="wide">
                  <svg className="spark" viewBox="0 0 100 100" preserveAspectRatio="none" aria-hidden>
                    <Line values={series.requests} peak={Math.max(...series.requests, 0)} />
                  </svg>
                </td>
                <td>{perSecond(now(series.requests))}</td>
                <td>{count.format(sum(series.requests) * interval)}</td>
                <td className={errors ? "bad" : undefined}>{count.format(errors)}</td>
                <td>{bytes(data)}</td>
              </tr>
            );
          })}
        </tbody>
      </table>
    </div>
  );
}
