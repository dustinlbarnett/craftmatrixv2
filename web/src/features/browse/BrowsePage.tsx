import { useQuery } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { useNavigate, useParams, useSearchParams } from "react-router";
import { queries, type Schema } from "@/api";
import { EmptyState, LinkButton, Page, Segments, Text, TextLink } from "@/components";
import { Addons } from "../addons/Addons";
import { ListedServers, Modpacks, ServerModpacks } from "../modpacks/Modpacks";
import { OnPlanetMinecraft } from "../plugins/PlanetMinecraft";
import { places, planetMinecraft, type Listed } from "../plugins/planet";
import { Worlds } from "../worlds/Worlds";
import { Listings } from "./Listings";
import { Projects } from "./Projects";

type Edition = "both" | "java" | "bedrock";

type Section = {
  path: string;
  edition: Edition;
  /** On its tab, where the edition is clear. */
  label: string;
  title?: string;
  description: ReactNode;
  content: ReactNode;
  /** Planet Minecraft has it too. */
  planet?: Listed;
  /** The page of a server that leads here for that server only. */
  from?: (server: Schema["Instance"]) => { to: string; label: string };
};

const editions: { value: Edition; label: string; about: string }[] = [
  { value: "both", label: "Java and Bedrock", about: "For Java servers. Bedrock players can join these too, through a proxy that lets them in." },
  { value: "java", label: "Java only", about: "For the Java game. Bedrock players cannot join a server whose mods players must install." },
  { value: "bedrock", label: "Bedrock only", about: "For the Bedrock game and Bedrock servers. Java players cannot use these." },
];

/** The first one of an edition opens with it. */
const sections: Section[] = [
  { path: "plugins", edition: "both", label: "Plugins", description: "New features for Paper servers and Velocity proxies.", content: <Projects key="plugin" kind="plugin" /> },
  { path: "server-mods", edition: "both", label: "Server-side mods", description: "Mods for Fabric and Forge servers that players do not have to install. They come from Modrinth, because CurseForge does not say what players need.", content: <Projects key="server-mods" kind="mod" players="nothing" /> },
  { path: "server-modpacks", edition: "both", label: "Server-side modpacks", description: "Modpacks that players do not have to install. One becomes a new server. They come from Modrinth, because CurseForge does not say what players need.", content: <ServerModpacks key="server-modpacks" /> },
  { path: "data-packs", edition: "both", label: "Data packs", description: "Changes to the game itself, such as recipes and landscapes. They work on every Java server.", content: <Projects key="data_pack" kind="data_pack" />, planet: "data_pack" },
  {
    path: "worlds", edition: "both", label: "Worlds", description: "Adventure maps and finished worlds. One becomes a new server, or replaces the world of a server you have.", content: <Worlds />,
    from: (s) => ({ to: `/import?server=${s.id}`, label: `Replace the world of ${s.name}` }),
  },
  { path: "mods", edition: "java", label: "Mods", description: <>New content for Fabric and Forge servers. Players must install these mods too, with the same loader. For mods that only the server needs, see <TextLink to="/browse/server-mods">Server-side mods</TextLink>.</>, content: <Projects key="mods" kind="mod" players="required" />, planet: "mod" },
  { path: "modpacks", edition: "java", label: "Modpacks", description: <>A modpack becomes a new server, with its mods and settings installed. Players must install the same pack. For the others, see <TextLink to="/browse/server-modpacks">Server-side modpacks</TextLink>.</>, content: <Modpacks key="modpacks" /> },
  { path: "servers", edition: "java", label: "Servers", description: "Start from a server that somebody else has set up. Players must install its modpack.", content: <ListedServers key="servers" /> },
  { path: "resource-packs", edition: "java", label: "Resource packs", description: "How the game looks and sounds. A server offers one to its players when they join, so they install nothing.", content: <Projects key="resource_pack" kind="resource_pack" />, planet: "resource_pack" },
  { path: "shaders", edition: "java", label: "Shaders", description: "Light, shadows and water. Shaders run in each player's own game, mostly with a loader such as Iris. A server does not need them.", content: <Listings key="shader" kind="shader" /> },
  { path: "skins", edition: "java", label: "Skins", description: "How players and creatures look. The skins come from Planet Minecraft.", content: <><OnPlanetMinecraft of="skin" /><OnPlanetMinecraft of="mob_skin" /></> },
  { path: "customization", edition: "java", label: "Customization", description: "Settings, quests, recipes and scripts for modpacks. Their files go into the folders of a server that has the right mods, on its Files page.", content: <Listings key="customization" kind="customization" /> },
  { path: "mod-addons", edition: "java", label: "Mod add-ons", description: "Extra content for one mod, such as a pack of heroes or vehicles. The page of each says which mod it needs and where its files go.", content: <Listings key="mod_addon" kind="mod_addon" /> },
  {
    path: "addons", edition: "bedrock", label: "Add-ons", title: "Bedrock add-ons", description: "New blocks, creatures and more, for your Bedrock servers. Players get them when they join.", content: <Addons />,
    from: (s) => ({ to: `/servers/${s.id}/addons`, label: `Add-ons of ${s.name}` }),
  },
  { path: "bedrock-worlds", edition: "bedrock", label: "Worlds", title: "Bedrock worlds", description: <>Finished worlds for the Bedrock game. Download one, and bring the file to <TextLink to="/import">Import</TextLink>. It becomes a new server, or replaces the world of one.</>, content: <Listings key="bedrock_world" kind="bedrock_world" />, planet: "bedrock_world" },
  { path: "bedrock-textures", edition: "bedrock", label: "Texture packs", title: "Bedrock texture packs", description: "How the Bedrock game looks. To use a pack on a Bedrock server, download it and bring the file to Add-ons.", content: <Listings key="bedrock_resource_pack" kind="bedrock_resource_pack" />, planet: "bedrock_resource_pack" },
  { path: "bedrock-scripts", edition: "bedrock", label: "Scripts", title: "Bedrock scripts", description: "Small programs for Bedrock worlds. Those that come as an add-on can be brought to Add-ons.", content: <Listings key="bedrock_script" kind="bedrock_script" /> },
  { path: "bedrock-skins", edition: "bedrock", label: "Skins", title: "Bedrock skins", description: "How players look in the Bedrock game. Each player adds a skin in their own game.", content: <Listings key="bedrock_skin" kind="bedrock_skin" />, planet: "bedrock_skin" },
];

/** Everything that can be added to a server or become one, by the edition of the game that can use it. */
export function BrowsePage() {
  const { section: path } = useParams();
  const [address] = useSearchParams();
  const navigate = useNavigate();
  const section = sections.find((s) => s.path === path);
  const serverId = section?.from ? address.get("server") : null;
  const server = useQuery({ ...queries.instance(serverId ?? ""), enabled: serverId !== null }).data;
  if (!section) return <Page title="Page not found"><EmptyState title="There is nothing at this address" actions={<LinkButton to="/browse" kind="primary">Browse</LinkButton>} /></Page>;
  const title = section.title ?? section.label;
  // Whoever comes from a server only wants this for it, and goes back there.
  if (server) return <Page title={title} parent={section.from!(server)} description={`For ${server.name}.`}>{section.content}</Page>;
  return (
    <Page title={title} description={section.description} tabs={sections.filter((s) => s.edition === section.edition).map((s) => ({ to: `/browse/${s.path}`, label: s.label }))}
      actions={<Segments label="Edition" value={section.edition} options={editions} onChange={(edition) => void navigate(`/browse/${sections.find((s) => s.edition === edition)!.path}`)} />}>
      <Text tone="muted" size="small">{editions.find((e) => e.value === section.edition)!.about}</Text>
      {section.planet && <Text size="small"><TextLink to={planetMinecraft(section.planet)}>{`Look for ${places[section.planet].what} on Planet Minecraft too`}</TextLink></Text>}
      {section.content}
      {section.planet && <OnPlanetMinecraft key={section.planet} of={section.planet} />}
    </Page>
  );
}
