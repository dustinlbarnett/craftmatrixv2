import type { TileAt } from "@/lib/worldmap";

const known: Record<string, string> = { "minecraft:overworld": "Overworld", "minecraft:the_nether": "Nether", "minecraft:the_end": "The End" };

/** What people call a dimension. Those of mods become words, such as Twilight forest. */
export function dimensionName(id: string): string {
  const words = (id.split(":").pop() ?? id).split("/").pop()!.replace(/[_-]+/g, " ").trim();
  return known[id] ?? (words ? words[0]!.toUpperCase() + words.slice(1) : id);
}

export const tileAddress = (server: string, map: string, { level, x, z }: TileAt) =>
  `/api/v1/instances/${server}/map/tile?${new URLSearchParams({ map, level: String(level), x: String(x), z: String(z) })}`;
