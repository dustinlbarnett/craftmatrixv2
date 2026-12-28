import type { Schema } from "@/api";

/** The largest file in MB. */
export const largest = 250;

export function fileProblem(file: Pick<File, "name" | "size">): string | null {
  if (!/\.(mcaddon|mcpack|zip)$/i.test(file.name)) return "Choose a .mcaddon, .mcpack or .zip file.";
  return file.size === 0 ? "The file is empty." : file.size > largest * 1024 * 1024 ? `The file is over ${largest} MB.` : null;
}

/** Add-ons that are on and only work with the experiment. */
export const needBeta = (data: Pick<Schema["AddonList"], "items">) => data.items.filter((a) => a.enabled && a.needs_beta_apis);

/** Joins names as in "A, B and C". */
export function namesOf(items: { name: string }[]): string {
  const names = items.map((i) => i.name);
  return names.length < 2 ? names.join("") : `${names.slice(0, -1).join(", ")} and ${names.at(-1)}`;
}

type Version = Schema["AddonVersion"];

const problems: Record<NonNullable<Version["problem"]>, string> = { not_an_addon: "not an add-on file", too_large: `over ${largest} MB` };

export function versionLabel(v: Pick<Version, "name" | "minecraft_versions" | "channel" | "problem">): string {
  const game = v.minecraft_versions[0];
  return `${v.name}${game ? `, Minecraft ${game}` : ""}${v.channel === "release" ? "" : `, ${v.channel}`}${v.problem ? ` (${problems[v.problem]})` : ""}`;
}

/** The newest finished file, and rather one that needs no detour. */
export function firstFile<T extends Pick<Version, "channel" | "manual_url" | "problem">>(versions: T[]): T | undefined {
  const usable = versions.filter((v) => !v.problem);
  return usable.find((v) => v.channel === "release" && !v.manual_url) ?? usable.find((v) => !v.manual_url) ?? usable[0];
}

/** A site with many add-ons. Its terms forbid programs to read it, so people go there themselves. */
export const mcpedl = "https://mcpedl.com/addons/";
