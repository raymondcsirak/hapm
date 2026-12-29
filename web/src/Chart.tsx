import { type PointerEvent, useEffect, useRef, useState } from "react";

const SHORTEST = 30; // points, which is five minutes

const clock = new Intl.DateTimeFormat(undefined, { hour: "2-digit", minute: "2-digit" });

/** One measure over the last hour. Pointing at it moves its value to the heading. */
export function Chart({ title, now, values, interval, format, tone = "" }: { title: string; now: number; values: number[]; interval: number; format: (v: number) => string; tone?: string }) {
  const [at, setAt] = useState<number>();
  const [width, setWidth] = useState(300);
  const box = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const watch = new ResizeObserver(([e]) => setWidth(Math.max(80, e!.contentRect.width)));
    watch.observe(box.current!);
    return () => watch.disconnect();
  }, []);
  const H = 92;
  const peak = Math.max(...values, 0);
  const top = peak || 1;
  // Right after a start there is less than an hour to show.
  const points = Math.max(values.length, SHORTEST);
  const minutes = Math.round((points * interval) / 60);
  const from = points - values.length;
  const x = (i: number) => ((from + i) / (points - 1)) * width;
  const y = (v: number) => H - 2 - (v / (top * 1.12)) * (H - 10);
  const line = values.map((v, i) => `${x(i).toFixed(1)},${y(v).toFixed(1)}`).join(" ");
  const point = (e: PointerEvent) => {
    const r = box.current!.getBoundingClientRect();
    const i = Math.round(((e.clientX - r.left) / r.width) * (points - 1)) - from;
    setAt(values.length > 3 && i >= 0 && i < values.length ? i : undefined);
  };
  const shown = at === undefined ? undefined : values[at];
  return (
    <figure className={`chart glass ${tone}`}>
      <figcaption>
        <span>{title}</span>
        <strong>{format(shown ?? now)}</strong>
        <span className="quiet">{at === undefined ? "now" : clock.format(Date.now() - (values.length - 1 - at) * interval * 1000)}</span>
      </figcaption>
      <div className="plot" ref={box} onPointerMove={point} onPointerDown={point} onPointerLeave={() => setAt(undefined)}>
        {values.length < 4 && <p className="quiet">The line starts after the first minute.</p>}
        <svg width={width} height={H} role="img" aria-label={`${title} over the last hour, at most ${format(peak)}`}>
          {values.length > 3 && (
            <>
              <polygon points={`${x(0)},${H} ${line} ${x(values.length - 1)},${H}`} />
              <polyline points={line} />
            </>
          )}
          {at !== undefined && shown !== undefined && (
            <>
              <line x1={x(at)} x2={x(at)} y1="0" y2={H} />
              <circle cx={x(at)} cy={y(shown)} r="4.5" />
            </>
          )}
        </svg>
      </div>
      <div className="axis"><span>{minutes < 60 ? `${minutes} minutes ago` : "1 hour ago"}</span>{values.length > 3 && <span>peak {format(peak)}</span>}</div>
    </figure>
  );
}

export function Spark({ values }: { values: number[] }) {
  const peak = Math.max(...values, 0) || 1;
  const points = values.filter((_, i) => i % 6 === 0);
  return (
    <svg className="spark" viewBox="0 0 100 30" preserveAspectRatio="none" aria-hidden>
      <polyline points={points.map((v, i) => `${((i / (points.length - 1 || 1)) * 100).toFixed(1)},${(29 - (v / peak) * 26).toFixed(1)}`).join(" ")} />
    </svg>
  );
}
