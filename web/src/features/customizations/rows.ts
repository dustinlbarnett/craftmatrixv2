import type { Schema } from "@/api/client";
import { count } from "@/lib/format";

/** Something that customizes a server, as its overview shows it. */
export type Row = { key: string; name: string; url: string | null; version: string | null; /** What the next restart does with it. */ next: "added" | "changed" | "removed" | null; enabled: boolean; /** The name of a newer version. */ update: string | null; /** What keeps it from working. */ problem?: string };

type Item = { name: string; url: string | null; version_id: string | null; version_name: string | null; update: { version_name: string } | null };

const row = (key: string, i: Item, enabled: boolean, next: Row["next"]): Row => ({ key, name: i.name, url: i.url, version: i.version_name, next, enabled, update: next === "removed" ? null : (i.update?.version_name ?? null) });

/** Plugins or mods as they are after the next restart, and those that it removes. */
export function pluginRows({ items, staged }: Pick<Schema["InstancePlugins"], "items" | "staged">): Row[] {
  const keyOf = (p: Schema["InstalledPlugin"]) => `${p.source} ${p.project_id}`;
  const after = staged?.state === "staged" ? staged.items : items;
  const before = new Map(items.map((p) => [keyOf(p), p]));
  const left = new Set(after.map(keyOf));
  return [
    ...after.map((p) => {
      const was = before.get(keyOf(p));
      return row(keyOf(p), p, p.enabled, !was ? "added" : was.version_id !== p.version_id || was.enabled !== p.enabled ? "changed" : null);
    }),
    ...items.filter((p) => !left.has(keyOf(p))).map((p) => row(keyOf(p), p, p.enabled, "removed")),
  ];
}

/** The server does not tell which data packs it has loaded already. */
export const dataPackRows = ({ items }: Pick<Schema["DataPackList"], "items">): Row[] => items.map((p) => row(p.file_name, p, p.enabled, null));

type AddonKind = "addon" | "behavior" | "resource";

/** An add-on has both types of packs, and a pack that came alone is only its own type. */
export function addonKind({ packs }: Pick<Schema["Addon"], "packs">): AddonKind {
  const types = new Set(packs.map((p) => p.type));
  return types.size === 1 ? [...types][0]! : "addon";
}

export const addonRows = ({ items }: Pick<Schema["AddonList"], "items">, kind: AddonKind): Row[] => items.filter((a) => addonKind(a) === kind).map((a) => ({
  key: a.id, name: a.name, url: null, version: a.version, next: null, enabled: a.enabled, update: null,
  ...(a.missing_packs > 0 ? { problem: `Needs ${count(a.missing_packs, "more pack")}` } : {}),
}));

/** The pack that is offered after the next restart, and the one that it replaces. */
export function resourcePackRows({ active, waiting }: Pick<Schema["ResourcePackView"], "active" | "waiting">): Row[] {
  if (waiting?.state !== "pending") return active ? [row("active", active, true, null)] : [];
  const { pack } = waiting;
  if (pack && pack.address === active?.address) return [row("active", pack, true, "changed")];
  return [...(pack ? [row("next", pack, true, "added")] : []), ...(active ? [row("active", active, true, "removed")] : [])];
}
