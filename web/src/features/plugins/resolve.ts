import type { Schema } from "@/api/client";

type Source = Schema["PluginSourceName"];
type Version = Schema["PluginVersion"];
type Install = Schema["PluginChanges"]["changes"][number];

export type Extra = { name: string; versionName: string };
export type Plan = { changes: Install[]; extras: Extra[]; missing: { name: string; url: string | null }[] };
type Read = (source: Source, projectId: string) => Promise<Version[]>;

const newest = (versions: Version[]) => versions.find((v) => v.channel === "release" && !v.manual_url) ?? versions.find((v) => !v.manual_url);

/**
 * Finds what a version needs that is not installed, and what those need in turn.
 * Each gets its newest compatible release. What cannot be installed is reported.
 */
export async function planInstall(action: "install" | "update", project: { source: Source; project_id: string }, version: Version, read: Read): Promise<Plan> {
  const plan: Plan = { changes: [], extras: [], missing: [] };
  const seen = new Set([`${project.source} ${project.project_id}`]);
  async function add(needs: Version["dependencies"]) {
    for (const d of needs) {
      if (!d.required || d.installed) continue;
      if (!d.project_id) {
        plan.missing.push({ name: d.name, url: null });
        continue;
      }
      const key = `${d.source} ${d.project_id}`;
      if (seen.has(key)) continue;
      seen.add(key);
      const versions = await read(d.source, d.project_id);
      const pick = newest(versions);
      if (!pick) {
        plan.missing.push({ name: d.name, url: versions[0]?.manual_url ?? null });
        continue;
      }
      await add(pick.dependencies);
      plan.changes.push({ action: "install", source: d.source, project_id: d.project_id, version_id: pick.version_id });
      plan.extras.push({ name: d.name, versionName: pick.name });
    }
  }
  await add(version.dependencies);
  plan.changes.push({ action, ...project, version_id: version.version_id });
  return plan;
}
