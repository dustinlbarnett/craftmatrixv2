import type { Schema } from "@/api/client";

export type Fit = Schema["VersionCheck"]["plugins"][number];
export type Choice = "update" | "keep" | "off";
type Change = Schema["PluginChange"];

/** A plugin that is off does not run, so it needs a decision only if it has an update. */
export const needsChoice = (p: Fit) => p.fit === "update" || (p.enabled && p.fit !== "fits");

export function choicesFor(p: Fit): { value: Choice; label: string }[] {
  return [
    ...(p.update ? [{ value: "update" as const, label: `Update to ${p.update.version_name}` }] : []),
    ...(p.locked && p.update ? [] : [{ value: "keep" as const, label: "Keep it as it is" }]),
    ...(p.enabled && !p.locked ? [{ value: "off" as const, label: "Turn it off" }] : []),
  ];
}

export const fitHints: Record<Fit["fit"], string | undefined> = {
  fits: undefined,
  update: "The installed version does not run there, but a newer one does.",
  missing: "No version says that it runs there. It may still work.",
  unknown: "Nobody can tell whether it runs there. Check its own page.",
};

/** Most plugins survive a new version. A mod that does not know it keeps the server from starting. */
export function firstChoice(p: Fit, mods: boolean): Choice {
  if (p.update) return "update";
  return mods && p.fit === "missing" && p.enabled && !p.locked ? "off" : "keep";
}

export function changesFor(plugins: Fit[], choice: (p: Fit) => Choice): Change[] {
  return plugins.filter(needsChoice).flatMap((p): Change[] => {
    const of = { source: p.source, project_id: p.project_id };
    const wanted = choice(p);
    if (wanted === "update" && p.update) return [{ action: "update", ...of, version_id: p.update.version_id }];
    return wanted === "off" ? [{ action: "disable", ...of }] : [];
  });
}
