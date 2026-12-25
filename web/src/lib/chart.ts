export type Point = { time: number; value: number; peak?: number };

/** Round axis steps that cover 0 to `max`. */
export function ticks(max: number, wanted = 4): number[] {
  if (max <= 0) return [0, 1];
  const raw = max / wanted;
  const size = 10 ** Math.floor(Math.log10(raw));
  const step = [1, 2, 2.5, 5, 10].map((n) => n * size).find((s) => s >= raw) ?? raw;
  const out: number[] = [];
  for (let i = 0; out.length === 0 || out[out.length - 1]! < max; i++) out.push(Number((i * step).toPrecision(10)));
  return out;
}

/** Splits points where a step is missing, so a gap is drawn as a gap. */
export function runs(points: Point[], stepSeconds: number): Point[][] {
  const out: Point[][] = [];
  for (const p of points) {
    const run = out.at(-1);
    const before = run?.at(-1);
    if (run && before && p.time - before.time <= stepSeconds * 1500) run.push(p);
    else out.push([p]);
  }
  return out;
}

/** The point closest to a moment. Points are in order. */
export function nearest(points: Point[], time: number): Point | undefined {
  let low = 0;
  let high = points.length - 1;
  while (low < high) {
    const middle = (low + high) >> 1;
    if (points[middle]!.time < time) low = middle + 1;
    else high = middle;
  }
  const after = points[low];
  const before = points[low - 1];
  return before && after && time - before.time < after.time - time ? before : after;
}
