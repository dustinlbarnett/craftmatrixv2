import type { Schema } from "@/api/client";

type Config = Schema["ProxyConfig"];
type Assignment = Schema["ProxyAssignment"];

/** One server in the list while it is edited. */
export type Entry = {
  key: string;
  alias: string;
  /** Players who join can land here. */
  landing: boolean;
  serverId: string | null;
  backendId: string | null;
};
export type Domain = { key: string; domain: string; entries: string[] };
export type Draft = { entries: Entry[]; domains: Domain[] };
export type Leaving = Record<string, { exposure: Schema["Exposure"]; port: number | null }>;

const low = (s: string) => s.toLowerCase();

export function toDraft(config: Config): Draft {
  const last = Number.MAX_SAFE_INTEGER;
  const entries = [...config.backends]
    .sort((a, b) => (a.default_order ?? last) - (b.default_order ?? last))
    .map((b) => ({ key: b.id, alias: b.alias, landing: b.default_order !== null, serverId: b.server_id, backendId: b.server_id ? null : b.id }));
  // Domains point at entries, not names, so that renaming a server keeps them working.
  const domains = (config.forced_hosts ?? []).map((f) => ({
    key: f.domain, domain: f.domain, entries: f.aliases.flatMap((a) => entries.filter((e) => low(e.alias) === low(a)).map((e) => e.key)),
  }));
  return { entries, domains };
}

/** The servers that the draft takes off the proxy. */
export function leaving(config: Config, draft: Draft): string[] {
  const stay = new Set(draft.entries.map((e) => e.serverId));
  return config.backends.flatMap((b) => (b.server_id && !stay.has(b.server_id) ? [b.server_id] : []));
}

export function toAssignment(config: Config, draft: Draft, out: Leaving, confirm: { moves: boolean; restarts: boolean }): Assignment {
  const alias = new Map(draft.entries.map((e) => [e.key, e.alias.trim()]));
  return {
    based_on: config.revision,
    backends: draft.entries.map((e) => ({ alias: e.alias.trim(), ...(e.serverId ? { server_id: e.serverId } : {}), ...(e.backendId ? { backend_id: e.backendId } : {}) })),
    landing: draft.entries.filter((e) => e.landing).map((e) => e.alias.trim()),
    forced_hosts: draft.domains.flatMap((d) => {
      const aliases = d.entries.flatMap((key) => alias.get(key) ?? []);
      return d.domain.trim() && aliases.length > 0 ? [{ domain: d.domain.trim(), aliases }] : [];
    }),
    removed: leaving(config, draft).map((id) => {
      const to = out[id] ?? { exposure: "proxy_only", port: null };
      return { server_id: id, exposure: to.exposure, ...(to.exposure === "direct" && to.port ? { host_port: to.port } : {}) };
    }),
    confirm_moves: confirm.moves,
    confirm_restarts: confirm.restarts,
  };
}

/** Whether saving would change anything. */
export function differs(config: Config, draft: Draft): boolean {
  const plain = (d: Draft) => {
    const { based_on, backends, landing, forced_hosts, removed } = toAssignment(config, d, {}, { moves: false, restarts: false });
    // The order only matters between landing servers.
    return JSON.stringify([based_on, [...backends].sort((a, b) => a.alias.localeCompare(b.alias)), landing, forced_hosts, removed]);
  };
  return plain(toDraft(config)) !== plain(draft);
}

/** A name for a new entry that no other entry has. */
export function freeAlias(wanted: string, entries: Entry[]): string {
  const taken = new Set(entries.map((e) => low(e.alias)));
  let name = wanted;
  for (let n = 2; taken.has(low(name)); n++) name = `${wanted}-${n}`;
  return name;
}
