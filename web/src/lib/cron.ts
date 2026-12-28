/** The schedules the console can edit without knowing cron. */
export type Rhythm =
  | { kind: "daily"; time: string }
  | { kind: "weekly"; time: string; days: number[] }
  | { kind: "custom"; cron: string };

export const dayNames = ["Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"];
const pad = (n: number) => String(n).padStart(2, "0");

export function fromCron(cron: string): Rhythm {
  const m = /^(\d{1,2}) (\d{1,2}) \* \* (\*|[0-7](?:,[0-7])*)$/.exec(cron);
  if (!m || Number(m[1]) > 59 || Number(m[2]) > 23) return { kind: "custom", cron };
  const time = `${pad(Number(m[2]))}:${pad(Number(m[1]))}`;
  if (m[3] === "*") return { kind: "daily", time };
  return { kind: "weekly", time, days: [...new Set(m[3]!.split(",").map((d) => Number(d) % 7))].sort() };
}

export function toCron(r: Rhythm): string {
  if (r.kind === "custom") return r.cron.trim().replace(/\s+/g, " ");
  const [hour, minute] = r.time.split(":").map(Number);
  return `${minute} ${hour} * * ${r.kind === "daily" ? "*" : [...r.days].sort().join(",")}`;
}

/** "04:00" as this browser writes times, such as "4:00 AM". */
const sayTime = (time: string, locale?: string) => new Intl.DateTimeFormat(locale, { timeStyle: "short", timeZone: "UTC" }).format(new Date(`2000-01-01T${time}:00Z`));

/** A schedule in words. `locale` is that of the browser if left out. */
export function sayRhythm(cron: string, locale?: string): string {
  const r = fromCron(cron);
  if (r.kind === "custom") return `Cron ${cron}`;
  if (r.kind === "daily" || r.days.length === 7) return `Every day at ${sayTime(r.time, locale)}`;
  return `${new Intl.ListFormat("en-GB").format(r.days.map((d) => dayNames[d]!))} at ${sayTime(r.time, locale)}`;
}
