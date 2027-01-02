import type { Schema } from "@/api/client";
import type { ConsoleLine } from "@/components";

/** What somebody typed here and what came back is shown between the lines of the log, but is not in it. */
export type ShownLine = Omit<Schema["LogLine"], "stream"> & { stream: Schema["LogLine"]["stream"] | "command" | "answer" | "refusal" };
type Line = ShownLine;

const reasons: Record<Schema["LogGap"]["reason"], string> = {
  low_disk: "the host had under 2 GB of free disk",
  agent_stopped: "the agent was not running",
};
const clock = new Intl.DateTimeFormat(undefined, { month: "short", day: "2-digit", hour: "2-digit", minute: "2-digit", second: "2-digit" });
export const stamp = (time: string) => clock.format(new Date(time));

function tone(line: Line): ConsoleLine["tone"] {
  if (line.stream === "command") return "sent";
  if (line.stream === "answer") return "normal";
  if (line.stream === "refusal" || line.stream === "crash_report" || /\b(ERROR|FATAL|SEVERE)\b/.test(line.text)) return "bad";
  return line.stream === "stderr" || /\bWARN(ING)?\b/.test(line.text) ? "warn" : "normal";
}

/**
 * Joins pages read from the log with lines that came in live, and puts a note where
 * nothing was recorded. The live stream can repeat lines that a page already has.
 */
export function consoleLines(pages: Schema["LogPage"][], live: Line[]): ConsoleLine[] {
  const seen = new Set<string>();
  const out: (ConsoleLine & { at: string })[] = [];
  const counts = new Map<string, number>();
  const push = (line: Line) => {
    const base = `${line.time} ${line.stream} ${line.text}`;
    const n = counts.get(base) ?? 0;
    counts.set(base, n + 1);
    out.push({ at: line.time, key: `${base} ${n}`, time: stamp(line.time), text: line.text, tone: tone(line) });
  };
  const known = [...pages].reverse().flatMap((p) => p.items); // later pages hold older lines
  for (const line of known) {
    seen.add(`${line.time} ${line.text}`);
    push(line);
  }
  for (const line of live) if (!seen.has(`${line.time} ${line.text}`)) push(line);
  for (const gap of pages.flatMap((p) => p.gaps)) {
    const note = { at: gap.from, key: `gap ${gap.from}`, time: stamp(gap.from), tone: "muted" as const, text: `No log until ${gap.to ? stamp(gap.to) : "now"}, because ${reasons[gap.reason]}.` };
    if (out.some((l) => l.key === note.key)) continue;
    const i = out.findIndex((l) => new Date(l.at) > new Date(gap.from));
    out.splice(i < 0 ? out.length : i, 0, note);
  }
  return out;
}
