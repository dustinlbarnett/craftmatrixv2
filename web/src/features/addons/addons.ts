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

/** Sites with many add-ons. Their terms forbid programs to read them, so people go there themselves. */
export const mcpedl = "https://mcpedl.com/addons/";
export const curseforge = "https://www.curseforge.com/minecraft-bedrock/addons";

/** What is wrong with a link to an add-on. The control plane checks the rest. */
export function linkProblem(link: string): string | null {
  const text = link.trim();
  if (!text) return null;
  const url = URL.canParse(text) ? new URL(text) : null;
  if (url?.protocol !== "https:") return "Enter a link that begins with https://";
  const site = /(^|\.)(curseforge\.com|forgecdn\.net|mcpedl\.com|overwolf\.com)$/.exec(url.hostname);
  // The page of an add-on works through the API of CurseForge.
  return site && !(/^(www\.)?curseforge\.com$/.test(url.hostname) && url.pathname.startsWith("/minecraft-bedrock/addons/"))
    ? "This site does not let programs take its files. Download the file there, and then upload it." : null;
}

/** The form for a new Bedrock server. */
export const newBedrock = "/deploy?software=bedrock";

/** Stands for a server that is made with the add-on, where a server is chosen. */
export const fresh = "new";

export const onBedrock = (all: Schema["Instance"][]) => all.filter((i) => i.software === "bedrock" && i.state !== "removed");
