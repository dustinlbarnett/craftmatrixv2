import { useId, useLayoutEffect, useRef, useState, type KeyboardEvent, type PointerEvent } from "react";
import { nearest, runs, ticks, type Point } from "@/lib/chart";
import { when } from "@/lib/format";
import { Button } from "./Button";
import css from "./TimeChart.module.css";

type Props = {
  title: string;
  points: Point[];
  /** The time shown, also where there is no data. */
  from: number;
  to: number;
  stepSeconds: number;
  /** The most it can reach. Null when there is no limit. */
  limit: number | null;
  format: (value: number) => string;
  /** Axis steps line up with this, such as 1024 for gigabytes. */
  unit?: number;
  note?: string;
  /** For a measure where less is worse: the limit is what it should reach, and `peak` is the lowest value. */
  low?: boolean;
};

const height = 190;
const edge = { top: 10, right: 12, bottom: 24, left: 58 };

/** One measure over time: the average as a line, and a band from there to the peak. */
export function TimeChart({ title, points, from, to, stepSeconds, limit, format, unit = 1, note, low }: Props) {
  const box = useRef<HTMLDivElement>(null);
  const [width, setWidth] = useState(600);
  const [at, setAt] = useState<Point | null>(null);
  const [table, setTable] = useState(false);
  const id = useId();
  // Measured before the first paint, or the chart would be too wide for a phone for a moment.
  useLayoutEffect(() => {
    if (!box.current) return;
    setWidth(box.current.getBoundingClientRect().width);
    const watch = new ResizeObserver(([entry]) => entry && setWidth(entry.contentRect.width));
    watch.observe(box.current);
    return () => watch.disconnect();
  }, [table]);

  const peaks = points.some((p) => p.peak !== undefined);
  const highest = points.reduce((n, p) => Math.max(n, p.value, p.peak ?? 0), 0);
  // A limit far above the data would press the line flat, so it is only named then.
  const showLimit = limit !== null && (low || highest > limit * 0.25);
  const yTicks = ticks(Math.max(highest, showLimit ? limit : 0) / unit).map((t) => t * unit);
  const top = yTicks.at(-1)!;
  const inner = Math.max(1, width - edge.left - edge.right);
  const x = (time: number) => edge.left + ((time - from) / (to - from)) * inner;
  const y = (value: number) => edge.top + (1 - value / top) * (height - edge.top - edge.bottom);
  const line = (run: Point[], pick: (p: Point) => number) => run.map((p, i) => `${i ? "L" : "M"}${x(p.time).toFixed(1)} ${y(pick(p)).toFixed(1)}`).join("");

  function point(e: PointerEvent<SVGSVGElement>) {
    const left = e.clientX - e.currentTarget.getBoundingClientRect().left;
    setAt(nearest(points, from + ((left - edge.left) / inner) * (to - from)) ?? null);
  }
  function key(e: KeyboardEvent) {
    const step = { ArrowLeft: -1, ArrowRight: 1 }[e.key];
    if (!step || points.length === 0) return;
    e.preventDefault();
    const now = at ? points.indexOf(at) : points.length;
    setAt(points[Math.min(points.length - 1, Math.max(0, now + step))] ?? null);
  }

  const last = points.at(-1);
  const peakName = low ? "Lowest" : "Peak";
  return (
    <figure className={css.chart} aria-labelledby={id}>
      <figcaption className={css.head}>
        <div>
          <h2 id={id} className={css.title}>{title}</h2>
          <span className={css.note}>{last ? `${to - last.time > stepSeconds * 3000 ? "Last" : "Now"} ${format(last.value)}` : "No data in this time"}{limit !== null && `, ${low ? "full speed" : "limit"} ${format(limit)}`}</span>
        </div>
        <div className={css.tools}>
          {peaks && !table && <span className={css.key}><i className={css.keyLine} />Average<i className={css.keyBand} />{peakName}</span>}
          <Button small kind="quiet" onClick={() => setTable(!table)} label={`Show ${title} as a ${table ? "chart" : "table"}`}>{table ? "Chart" : "Table"}</Button>
        </div>
      </figcaption>
      {table ? (
        <div className={css.tableBox} tabIndex={0} role="region" aria-label={`${title} table`}>
          <table className={css.table}>
            <thead><tr><th scope="col">Time</th><th scope="col">Average</th>{peaks && <th scope="col">{peakName}</th>}</tr></thead>
            <tbody>{[...points].reverse().map((p) => <tr key={p.time}><td>{when(new Date(p.time).toISOString())}</td><td>{format(p.value)}</td>{peaks && <td>{format(p.peak ?? p.value)}</td>}</tr>)}</tbody>
          </table>
        </div>
      ) : (
        <div ref={box} className={css.plot}>
          <svg width={width} height={height} role="img" aria-label={`${title} over time. Use the arrow keys to read values.`} tabIndex={0} onPointerMove={point} onPointerLeave={() => setAt(null)} onKeyDown={key} onBlur={() => setAt(null)}>
            {yTicks.map((t) => <g key={t}><line className={css.grid} x1={edge.left} x2={width - edge.right} y1={y(t)} y2={y(t)} /><text className={css.label} x={edge.left - 8} y={y(t)} dy="0.32em" textAnchor="end">{format(t)}</text></g>)}
            {timeTicks(from, to, Math.max(2, Math.floor(inner / 110))).map((t) => <text key={t.time} className={css.label} x={x(t.time)} y={height - 6} textAnchor="middle">{t.label}</text>)}
            {showLimit && <line className={css.limit} x1={edge.left} x2={width - edge.right} y1={y(limit)} y2={y(limit)} />}
            {runs(points, stepSeconds).map((run) => (
              <g key={run[0]!.time}>
                {peaks && <path className={css.band} d={`${line(run, (p) => p.peak ?? p.value)}${line([...run].reverse(), (p) => p.value).replace("M", "L")}Z`} />}
                <path className={css.line} d={run.length > 1 ? line(run, (p) => p.value) : `${line(run, (p) => p.value)}h0.1`} />
              </g>
            ))}
            {at && <g><line className={css.cross} x1={x(at.time)} x2={x(at.time)} y1={edge.top} y2={height - edge.bottom} /><circle className={css.dot} cx={x(at.time)} cy={y(at.value)} r={4.5} /></g>}
          </svg>
          {at && (
            <div className={css.tip} role="status" style={x(at.time) > width / 2 ? { right: width - x(at.time) + 12 } : { left: x(at.time) + 12 }}>
              <strong>{format(at.value)}</strong>{at.peak !== undefined && <span>{peakName} {format(at.peak)}</span>}<span>{when(new Date(at.time).toISOString())}</span>
            </div>
          )}
        </div>
      )}
      {note && <p className={css.note}>{note}</p>}
    </figure>
  );
}

const hour = 3_600_000;
const steps = [5 * 60_000, 10 * 60_000, 15 * 60_000, 30 * 60_000, hour, 2 * hour, 3 * hour, 6 * hour, 12 * hour, 24 * hour, 48 * hour, 7 * 24 * hour];

/** Labels at round local times. */
function timeTicks(from: number, to: number, most: number) {
  const step = steps.find((s) => (to - from) / s <= most) ?? steps.at(-1)!;
  const offset = new Date(from).getTimezoneOffset() * 60_000;
  const label = new Intl.DateTimeFormat(undefined, step < 24 * hour ? { hour: "numeric", minute: "2-digit" } : { month: "short", day: "numeric" });
  const out = [];
  for (let t = Math.ceil((from - offset) / step) * step + offset; t <= to; t += step) out.push({ time: t, label: label.format(t) });
  return out;
}
