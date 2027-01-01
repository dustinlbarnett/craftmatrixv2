import type { Schema } from "@/api/client";
import { megabytes } from "./format";

type Config = Schema["InstanceConfig"];
type Settings = Schema["InstanceSettings"];

const names: Record<Exclude<keyof Settings, "properties">, string> = {
  motd: "Welcome message",
  max_players: "Player limit",
  difficulty: "Difficulty",
  gamemode: "Game mode",
  pvp: "Players can fight each other",
  hardcore: "Hardcore",
  whitelist_enabled: "Whitelist",
  seed: "World seed",
  view_distance: "View distance",
  player_address: "Address for players",
  lan_visible: "Show on the local network",
};

export type Change = { name: string; from: string; to: string };

function say(value: unknown): string {
  if (value === undefined || value === null || value === "") return "not set";
  if (typeof value === "boolean") return value ? "on" : "off";
  return String(value);
}

const settingNames = Object.keys(names) as (keyof typeof names)[];

/** What a person has set for a new server, in words. */
export function inWords(settings: Settings): { label: string; value: string }[] {
  const set = tidy(settings);
  return [
    ...settingNames.filter((key) => set[key] !== undefined).map((key) => ({ label: names[key], value: capital(say(set[key])) })),
    ...Object.entries(set.properties ?? {}).sort(([a], [b]) => a.localeCompare(b)).map(([label, value]) => ({ label, value: value || "Empty" })),
  ];
}
const capital = (text: string) => text.slice(0, 1).toUpperCase() + text.slice(1);

/** Every setting that differs, in words. */
export function changesBetween(before: Config, after: Config): Change[] {
  const out: Change[] = [];
  const add = (name: string, a: unknown, b: unknown, format: (v: unknown) => string = say) => {
    if (say(a) !== say(b)) out.push({ name, from: format(a), to: format(b) });
  };
  add("Memory", before.memory_mb, after.memory_mb, (v) => megabytes(v as number));
  add("CPU limit", before.cpu_limit, after.cpu_limit, (v) => (v == null ? "no limit" : `${String(v)} cores`));
  add("Time to stop", before.stop_timeout_seconds, after.stop_timeout_seconds, (v) => `${String(v)} seconds`);
  for (const key of settingNames) add(names[key], before.settings[key], after.settings[key]);
  const [a, b] = [before.settings.properties ?? {}, after.settings.properties ?? {}];
  for (const key of [...new Set([...Object.keys(a), ...Object.keys(b)])].sort()) add(key, a[key], b[key]);
  return out;
}

const own = ["motd", "max-players", "difficulty", "gamemode", "pvp", "hardcore", "white-list", "enforce-whitelist", "view-distance"];
const locked = ["online-mode", "server-ip", "server-port", "enable-status", "level-name", "enable-rcon", "enable-query"];
const lockedStarts = ["rcon.", "query.", "management-server-"];
const newWorldOnly = ["level-seed", "level-type", "generator-settings"];

/** Why an entry cannot be set by hand, or null if it can. The API has the last word. */
export function whyLocked(entry: string, deployed: boolean): string | null {
  if (!/^[a-z0-9][a-z0-9._-]{0,99}$/i.test(entry)) return "Use only letters, digits, dots, dashes and underscores.";
  const name = entry.toLowerCase();
  if (own.includes(name)) return "This has its own field above.";
  if (locked.includes(name) || lockedStarts.some((s) => name.startsWith(s))) return "The platform sets this itself.";
  if (name === "level-seed") return deployed ? "The seed cannot change after deployment." : "Use the world seed field above.";
  if (deployed && newWorldOnly.includes(name)) return "This only affects new worlds.";
  return null;
}

const bedrockOwn = ["server-name", "max-players", "difficulty", "gamemode", "allow-list", "view-distance", "level-seed"];

/** The same for a Bedrock server, whose entries have other names. */
export function whyLockedBedrock(name: string, deployed: boolean): string | null {
  if (bedrockOwn.includes(name)) return "This has its own field above.";
  if (["online-mode", "server-port", "server-portv6", "level-name", "enable-lan-visibility", "transport-layer"].includes(name)) return "The platform sets this itself.";
  return deployed && name === "level-type" ? "This only affects new worlds." : null;
}

/** Leaves out what the other kind of server has. */
export function fittingSettings(settings: Settings, bedrock: boolean): Settings {
  const { pvp, hardcore, player_address, lan_visible, ...rest } = settings;
  if (!bedrock) return { ...rest, pvp, hardcore };
  return { ...rest, player_address, lan_visible, gamemode: rest.gamemode === "spectator" ? undefined : rest.gamemode };
}

/** Leaves out empty fields, so that the server's own defaults apply. */
export function tidy(settings: Settings): Settings {
  const kept = Object.fromEntries(Object.entries(settings).filter(([, v]) => v !== undefined && v !== null && v !== "")) as Settings;
  if (kept.properties && Object.keys(kept.properties).length === 0) delete kept.properties;
  return kept;
}
