import type { Schema } from "@/api/client";
import type { ContentKind } from "./categories";

export type PlayerSetup = Schema["PlayerSetup"];
export type Mark = { tone: "good" | "info" | "warn"; text: string };

const either = (names: string[]) => (names.length > 1 ? `${names.slice(0, -1).join(", ")} or ${names.at(-1)}` : names[0]);

/** What stands on a project about the player's own game. Only what someone has to install is a warning. */
export function playersMark(of: ContentKind, { needs, loaders }: PlayerSetup): Mark {
  const loader = either(loaders);
  if (needs === "required") return { tone: "warn", text: required(of, loader) };
  if (needs === "unknown") return { tone: "warn", text: `Players may need it too${loader ? `, with ${loader}` : ""}. Its page says more` };
  if (needs === "optional") return { tone: "info", text: of === "resource_pack" || of === "data_pack" ? "Parts of it only work with a mod" : "Players can join without it, and get more with it" };
  if (of === "shader") return { tone: "good", text: "Needs no shader loader" };
  return { tone: "good", text: of.startsWith("bedrock") ? "Works in the normal Bedrock game" : "Players install nothing" };
}

function required(of: ContentKind, loader?: string): string {
  switch (of) {
    case "modpack": return `Players must install this modpack${loader ? ` for ${loader}` : ""}`;
    case "server": return `Players must install its modpack${loader ? ` for ${loader}` : ""}`;
    case "shader": return `Players must install ${loader ?? "a shader loader, such as Iris,"} and this shader`;
    case "customization": return "Only works with the mods that it is made for";
    case "mod_addon": return "Players must install the mod that it belongs to";
    case "world": return "Players must install the mods of this world";
    default: return `Players must install ${loader ?? "a mod loader"} and this mod`;
  }
}
