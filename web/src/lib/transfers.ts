import { useSyncExternalStore } from "react";

/** A file on its way to the control plane. It goes on while the person looks at other screens. */
export type Transfer = {
  name: string; size: number; sent: number; state: "sending" | "paused" | "failed" | "sent"; error: string | null;
  /** Where the person started it, or can go on with it. */
  page: string;
  /** Ends it and forgets it. */
  stop: () => void;
};
/** What to say on other pages once an upload has ended. */
export type News = { tone: "good" | "bad"; text: string; page: string; link?: string };

/** One for each place that files are sent from. */
const all = new Map<string, Transfer>();
const listeners = new Set<() => void>();
const holders = new Set<unknown>();
let tell: (news: News) => void = () => {};

const warn = (e: BeforeUnloadEvent) => e.preventDefault();
/** Asks before the page is closed, for as long as someone holds it open. */
export function holdOpen(holder: unknown, on: boolean) {
  if (on) holders.add(holder);
  else holders.delete(holder);
  if (holders.size > 0) addEventListener("beforeunload", warn);
  else removeEventListener("beforeunload", warn);
}

function changed() {
  holdOpen(all, [...all.values()].some((t) => t.state === "sending"));
  for (const l of listeners) l();
}

export const transferAt = (place: string): Transfer | null => all.get(place) ?? null;
export function startTransfer(place: string, transfer: Transfer) {
  all.set(place, transfer);
  changed();
}
export function updateTransfer(place: string, change: Partial<Transfer>) {
  const now = all.get(place);
  if (!now) return;
  all.set(place, { ...now, ...change });
  changed();
}
export function forgetTransfer(place: string) {
  if (all.delete(place)) changed();
}
export function stopTransfers() {
  for (const t of [...all.values()]) t.stop();
}

export function useTransfer(place: string): Transfer | null {
  return useSyncExternalStore((l) => { listeners.add(l); return () => listeners.delete(l); }, () => transferAt(place));
}

/** Calls `run` when an upload ends, if the person looks at another page by then. */
export function whenTransferEnds(run: (news: News) => void) {
  tell = (news) => { if (new URL(news.page, location.origin).pathname !== location.pathname) run(news); };
}
export const transferNews = (news: News) => tell(news);
