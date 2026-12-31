type Place = {
  /** Several of them, in words. */
  what: string;
  path: string;
  /** Narrows it to one edition, or to what can be downloaded. */
  only?: string;
  /** All of them there, by the last part of their address. */
  categories: string[];
  /** What to do with a download. */
  then: string;
};

const maps = ["3d-art", "air-structure", "challenge-adventure", "complex", "educational", "environment-landscaping", "land-structure", "minecart", "music", "nether-structure", "piston", "pixel-art", "redstone-device", "underground-structure", "water-structure", "other"];
const textures = ["experimental", "pvp", "realistic", "simplistic", "themed", "unreleased", "other"];
const mods = ["aesthetic", "fix", "functional", "new-content", "program", "server", "other"];
const skins = ["animal", "cartoon", "experimental", "famous-people", "gaming", "human", "robot", "other"];

/** Where Planet Minecraft has each kind. It has no API, and its terms do not allow collecting its data, so this only links to it. */
export const places = {
  mod: { what: "mods", path: "mods", categories: mods, then: "Read there which loader a mod needs, and whether players must install it too. Then upload the file on the page of the server that gets it." },
  data_pack: {
    what: "data packs", path: "data-packs", then: "Download one there, and then upload it on the page of the server that gets it.",
    categories: ["adventure", "block", "challenge", "cosmetic", "crafting-recipe", "extensive", "farming-and-food", "game-mechanic", "item", "magic", "minecraft-but", "mini-game", "mob", "quality-of-life", "server-utility", "simple", "technology", "tool", "weapons-and-armor", "world-generation", "other"],
  },
  resource_pack: { what: "resource packs", path: "texture-packs", categories: textures, then: "It lists packs for Bedrock too, so check the version. Then upload the file on the page of the server that gets it." },
  world: { what: "worlds", path: "projects", only: "platform=1&share=world_link", categories: maps, then: "" },
  skin: { what: "player skins", path: "skins", only: "op1=1", categories: skins, then: "Each player adds a skin in their own game or launcher. A server does not need it." },
  mob_skin: {
    what: "mob skins", path: "mob-skins", then: "They change how creatures look, and come as a resource pack. A server can offer it to its players.",
    categories: ["abstract", "cartoon", "faithful", "fantasy", "gaming-crossover", "historical", "minimalism", "pop-culture", "realistic", "scary", "science-fiction", "other"],
  },
  addon: { what: "add-ons", path: "mods", only: "op1=128", categories: mods, then: "" },
  bedrock_world: { what: "Bedrock worlds", path: "projects", only: "platform=2&share=world_link", categories: maps, then: "Download one there. For a server, upload and unzip it on its Files page." },
  bedrock_resource_pack: { what: "Bedrock texture packs", path: "texture-packs", only: "op1=128", categories: textures, then: "Download one there, and then bring the file to Add-ons." },
  bedrock_skin: { what: "Bedrock skins", path: "skins", only: "op1=2", categories: skins, then: "Each player adds a skin in their own game." },
} satisfies Record<string, Place>;

export type Listed = keyof typeof places;

/** The page with a kind there, or with one category of it. */
export function planetMinecraft(of: Listed, category = ""): string {
  const { path, only }: Place = places[of];
  return `https://www.planetminecraft.com/${path}/${category && `${category}/`}${only ? `?${only}` : ""}`;
}

const special: Record<string, string> = { "3d-art": "3D art", pvp: "PvP", "minecraft-but": "Minecraft, but", "mini-game": "Mini-game", "challenge-adventure": "Challenge and adventure", "environment-landscaping": "Environment and landscaping" };
export const nameOf = (slug: string) => special[slug] ?? `${slug[0]!.toUpperCase()}${slug.slice(1).replaceAll("-", " ")}`;
