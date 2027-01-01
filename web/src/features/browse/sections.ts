import type { Schema } from "@/api/client";

type Instance = Schema["Instance"];
/** What a server can get from here. */
export type Kind = Extract<Schema["ProjectKind"], "plugin" | "mod" | "data_pack" | "resource_pack">;
type Software = Schema["Software"];

/** What runs a kind of project, in the order in which people are asked. Any Java server takes packs. */
export const runs: Record<Kind, Software[]> = { plugin: ["paper", "velocity"], mod: ["fabric", "forge", "neoforge"], data_pack: ["paper", "fabric", "forge", "neoforge"], resource_pack: ["paper", "fabric", "forge", "neoforge"] };

/** The servers that can get a kind of project. */
export const serversFor = (kind: Kind, all: Instance[]) => all.filter((i) => i.state !== "removed" && runs[kind].includes(i.software));

/** What a search is narrowed down to: nothing, one software, or a server by its id. */
export function narrowed(fits: string, kind: Kind, servers: Instance[]): { software: Software | ""; server?: Instance } {
  const server = servers.find((s) => s.id === fits);
  if (server) return { software: server.software, server };
  return { software: runs[kind].find((s) => s === fits) ?? "" };
}
