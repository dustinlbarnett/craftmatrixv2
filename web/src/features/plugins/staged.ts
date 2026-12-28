import type { Schema } from "@/api/client";

type Plugin = Schema["InstalledPlugin"];
const same = (a: Pick<Plugin, "source" | "project_id">) => (b: Pick<Plugin, "source" | "project_id">) => a.source === b.source && a.project_id === b.project_id;

/** What the saved changes to plugins do, in words. */
export function stagedChanges(data: Pick<Schema["InstancePlugins"], "items" | "staged">): string[] {
  const next = data.staged?.items ?? [];
  const label = (p: Plugin) => `${p.name}${p.version_name ? ` ${p.version_name}` : ""}`;
  return [
    ...next.flatMap((p) => {
      const now = data.items.find(same(p));
      if (!now) return [`Install ${label(p)}`];
      if (now.version_id !== p.version_id) return [`Update ${p.name} from ${now.version_name ?? "an uploaded file"} to ${p.version_name ?? "another file"}`];
      return now.enabled !== p.enabled ? [`Turn ${p.enabled ? "on" : "off"} ${p.name}`] : [];
    }),
    ...data.items.filter((p) => !next.some(same(p))).map((p) => `Remove ${p.name}`),
  ];
}
