import type { Schema } from "@/api/client";
import { software } from "../words";

type Instance = Schema["Instance"];

/** Puts each server right after its proxy. Proxies come first, then servers without one here. */
export function byProxy(instances: Instance[]): { instance: Instance; nested: boolean }[] {
  const sorted = [...instances].sort((a, b) => a.name.localeCompare(b.name));
  const proxies = sorted.filter((i) => i.kind === "proxy");
  const shown = new Set(proxies.map((p) => p.id));
  const alone = sorted.filter((i) => i.kind === "server" && !(i.proxy_id && shown.has(i.proxy_id)));
  return [
    ...proxies.flatMap((p) => [
      { instance: p, nested: false },
      ...sorted.filter((i) => i.proxy_id === p.id).map((instance) => ({ instance, nested: true })),
    ]),
    ...alone.map((instance) => ({ instance, nested: false })),
  ];
}

/** Players behind a proxy are counted by the proxy already. */
export const playersOnline = (all: Instance[]) =>
  all.filter((i) => !all.some((p) => p.id === i.proxy_id)).reduce((n, i) => n + (i.players?.online ?? 0), 0);

/** What people look for in a long list. */
export const kinds = {
  running: { label: "Running", states: ["running"] },
  stopped: { label: "Stopped", states: ["stopped"] },
  problem: { label: "Has a problem", states: ["unhealthy", "crashed", "missing", "unknown"] },
  changing: { label: "Changing", states: ["creating", "starting", "stopping"] },
} satisfies Record<string, { label: string; states: Instance["state"][] }>;
export type Kind = keyof typeof kinds;

/** The servers with a text in their name or software, and in a state. */
export function matching(all: Instance[], text: string, kind: Kind | ""): Instance[] {
  const wanted = text.trim().toLowerCase();
  const states: Instance["state"][] | null = kind ? kinds[kind].states : null;
  return all.filter((i) => `${i.name} ${software(i)}`.toLowerCase().includes(wanted) && (!states || states.includes(i.state)));
}
