import type { Schema } from "@/api";

export type ListName = "whitelist" | "bans";
export type Entry = { name: string; reason?: string | null; shared: boolean; /** In the server's own files. */ here: boolean };
type Named = { name: string; reason?: string | null };
type SharedChange = Schema["SharedPlayerChanges"]["changes"][number];

const same = (a: string, b: string) => a.toLowerCase() === b.toLowerCase();

/** A server's own list together with the one for all servers. */
export function together(own: Named[], shared: Named[]): Entry[] {
  return [
    ...shared.map((s) => ({ name: s.name, reason: s.reason, shared: true, here: own.some((o) => same(o.name, s.name)) })),
    ...own.filter((o) => !shared.some((s) => same(o.name, s.name))).map((o) => ({ ...o, shared: false, here: true })),
  ];
}

export function adding(list: ListName, players: Named[]): SharedChange[] {
  return players.map((p) => (list === "bans" ? { action: "ban", name: p.name, ...(p.reason ? { reason: p.reason.slice(0, 100) } : {}) } : { action: "whitelist_add", name: p.name }));
}

export const removing = (list: ListName, name: string): SharedChange[] => [{ action: list === "bans" ? "unban" : "whitelist_remove", name }];
