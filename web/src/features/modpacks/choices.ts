import type { Schema } from "@/api/client";

export type Mod = Schema["ModpackMod"];
type Ref = Schema["ModpackModRef"];
type Version = Schema["ModpackVersion"];

export const keyOf = (m: Ref) => `${m.source} ${m.project_id}`;

/** What a person decided about the mods of a pack. Everything else stays as the pack says. */
export type Choices = { on: Record<string, boolean>; /** SHA-256 of the uploaded file. */ files: Record<string, string> };
export const noChoices: Choices = { on: {}, files: {} };

export const isOn = (m: Mod, c: Choices) => c.on[keyOf(m)] ?? m.install;
export const needsFile = (m: Mod, c: Choices) => m.manual_url !== null && isOn(m, c) && !c.files[keyOf(m)];

/** The part of a request about the mods. */
export function modsRequest(mods: Mod[], c: Choices) {
  const ref = (m: Mod): Ref => ({ source: m.source, project_id: m.project_id });
  return {
    leave_out: mods.filter((m) => m.install && !isOn(m, c)).map(ref),
    add: mods.filter((m) => !m.install && isOn(m, c)).map(ref),
    uploads: mods.filter((m) => m.manual_url && isOn(m, c) && c.files[keyOf(m)]).map((m) => ({ mod: ref(m), file_name: m.file_name, sha256: c.files[keyOf(m)]! })),
  };
}

/** The version to start with is the newest finished one that can run here. */
export const firstVersion = (list: Version[]): Version | undefined =>
  list.find((v) => !v.problem && v.channel === "release") ?? list.find((v) => !v.problem);

export function versionLabel(v: Version): string {
  const made = [v.loader, v.minecraft_version].filter(Boolean).join(" ");
  const why = v.problem === "loader" ? "cannot run here" : v.problem === "too_old" ? "too old to run here" : v.channel !== "release" ? v.channel : null;
  return [v.name, made && `for ${made}`].filter(Boolean).join(" ") + (why ? ` (${why})` : "");
}

export const curseforgePacks = "https://www.curseforge.com/minecraft/search?class=modpacks";

/** Why a file cannot be a server pack, before it is uploaded. */
export const packProblem = (file: { name: string; size: number }): string | null =>
  !/\.zip$/i.test(file.name) ? "A server pack is a .zip file." : file.size === 0 ? "This file is empty." : file.size > 2 * 1024 ** 3 ? "The file is over 2 GB." : null;
