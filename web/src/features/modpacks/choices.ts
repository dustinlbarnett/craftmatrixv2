import type { Schema } from "@/api/client";
import { count } from "@/lib/format";
import { isRelease } from "@/lib/version";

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

/** What an uploaded server pack runs on, as a person has filled it in. */
export type Needs = { software: Schema["ModpackSoftware"] | ""; minecraft: string; loader: string };
export const needsOf = (info: Schema["ModpackFileInfo"]): Needs => ({ software: info.software ?? "", minecraft: info.minecraft_version ?? "", loader: info.loader_version ?? "" });
export const targetOf = (n: Needs) => ({ software: n.software || undefined, minecraft_version: n.minecraft.trim(), loader_version: n.loader.trim() || undefined });
export const needsProblem = (n: Needs): string | null =>
  !n.software ? "Choose the loader." : !isRelease(n.minecraft.trim()) ? "Enter the Minecraft version, such as 1.20.1." : null;

/** Asks for the files that the platform may not download. */
export function filesProblem(mods: Mod[], c: Choices): string | null {
  const files = mods.filter((m) => needsFile(m, c));
  return files.length > 0 ? `Add the ${files.length === 1 ? "file" : "files"} of ${files.map((m) => m.name).join(", ")}, or leave ${files.length === 1 ? "it" : "them"} out.` : null;
}

/** What another version of the pack does to the mods, such as "2 mods get another version, 1 mod is new and 40 mods stay the same." */
export function changeText(mods: Mod[], c: Choices): string {
  const many = (change: Mod["change"], one: string, more: string) => {
    const n = mods.filter((m) => m.change === change && isOn(m, c)).length;
    return n > 0 ? [`${count(n, "mod")} ${n === 1 ? one : more}`] : [];
  };
  const parts = [...many("updated", "gets another version", "get another version"), ...many("new", "is new", "are new"), ...many("same", "stays the same", "stay the same")];
  return parts.length === 0 ? "The server gets no mods." : `${parts.slice(0, -1).join(", ")}${parts.length > 1 ? " and " : ""}${parts.at(-1)}.`;
}

/** Changed mods come first. */
export const byChange = (mods: Mod[]): Mod[] => {
  const order = ["updated", "new", "same"];
  return [...mods].sort((a, b) => order.indexOf(a.change ?? "") - order.indexOf(b.change ?? ""));
};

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
