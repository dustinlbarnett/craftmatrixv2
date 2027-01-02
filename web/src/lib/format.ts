const relative = new Intl.RelativeTimeFormat("en", { numeric: "auto" });
const units: [Intl.RelativeTimeFormatUnit, number][] = [["day", 86_400], ["hour", 3_600], ["minute", 60]];

const long = new Intl.RelativeTimeFormat("en", { numeric: "always" });

/** "3 years ago", "5 minutes ago" or "in 2 hours". */
export function ago(value: string, now = Date.now()): string {
  const seconds = (new Date(value).getTime() - now) / 1000;
  const years = Math.trunc(seconds / 31_557_600);
  if (years !== 0) return long.format(years, "year");
  for (const [unit, size] of units) {
    if (Math.abs(seconds) >= size) return relative.format(Math.trunc(seconds / size), unit);
  }
  return seconds > 1 ? "in a moment" : "just now";
}

const dateTime = new Intl.DateTimeFormat(undefined, { dateStyle: "medium", timeStyle: "short" });
export const when = (value: string) => dateTime.format(new Date(value));

const date = new Intl.DateTimeFormat(undefined, { dateStyle: "long", timeZone: "UTC" });
/** A date without a time, such as "2027-01-01", which is the same day everywhere. */
export const day = (value: string) => date.format(new Date(value));

const number = new Intl.NumberFormat("en", { maximumFractionDigits: 1 });
export const num = (value: number) => number.format(value);

const short = new Intl.NumberFormat("en", { notation: "compact", maximumSignificantDigits: 3 });
/** Large counts, such as "118M" or "3.88M". */
export const compact = (value: number) => short.format(value);

/** Megabytes as people say them: "850 MB", "4 GB", "1.2 TB". */
export function megabytes(mb: number): string {
  if (mb < 1024) return `${num(Math.round(mb))} MB`;
  if (mb < 1024 * 1024) return `${num(mb / 1024)} GB`;
  return `${num(mb / 1024 / 1024)} TB`;
}

export function bytes(n: number): string {
  if (n < 1024) return `${n} B`;
  if (n < 1024 * 1024) return `${num(n / 1024)} KB`;
  return megabytes(n / 1024 / 1024);
}

/** "1.9 of 4 GB", without repeating a unit both share. */
export function ofMegabytes(value: number, max: number): string {
  const [a, b] = [megabytes(value), megabytes(max)];
  const [amount, unit] = a.split(" ");
  return unit === b.split(" ")[1] ? `${amount} of ${b}` : `${a} of ${b}`;
}

export function duration(seconds: number): string {
  if (seconds === 0) return "none";
  if (seconds < 60) return count(seconds, "second");
  const minutes = Math.floor(seconds / 60);
  return seconds % 60 ? `${count(minutes, "minute")} ${count(seconds % 60, "second")}` : count(minutes, "minute");
}

/** How long somebody played: "12 min", "3 h 20 min" or "140 h". */
export function playtime(seconds: number): string {
  const minutes = Math.floor(seconds / 60);
  if (minutes < 1) return "under 1 min";
  if (minutes < 60) return `${minutes} min`;
  const hours = Math.floor(minutes / 60);
  return hours >= 100 || minutes % 60 === 0 ? `${num(hours)} h` : `${hours} h ${minutes % 60} min`;
}

export function count(n: number, one: string, many = `${one}s`): string {
  return `${num(n)} ${n === 1 ? one : many}`;
}

