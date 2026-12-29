import { useQuery } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { useParams, useSearchParams } from "react-router";
import { queries, type Schema } from "@/api";
import { EmptyState, LinkButton, Page } from "@/components";
import { Addons } from "../addons/Addons";
import { ListedServers, Modpacks } from "../modpacks/Modpacks";
import { Worlds } from "../worlds/Worlds";
import { Projects } from "./Projects";

type Section = {
  path: string;
  label: string;
  description: string;
  content: ReactNode;
  /** The page of a server that leads here for that server only. */
  from?: (server: Schema["Instance"]) => { to: string; label: string };
};

const sections: Section[] = [
  { path: "plugins", label: "Plugins", description: "New features for Paper servers and Velocity proxies. Players need nothing for them.", content: <Projects key="plugin" kind="plugin" /> },
  { path: "mods", label: "Mods", description: "New content for Fabric and Forge servers. Players often need the same mods.", content: <Projects key="mod" kind="mod" /> },
  { path: "modpacks", label: "Modpacks", description: "A modpack becomes a new server, with its mods and settings installed.", content: <Modpacks /> },
  { path: "data-packs", label: "Data packs", description: "Changes to the game itself, such as recipes and landscapes. They work on every Java server, and players need nothing for them.", content: <Projects key="data_pack" kind="data_pack" /> },
  { path: "resource-packs", label: "Resource packs", description: "How the game looks and sounds. A server offers one to its players when they join.", content: <Projects key="resource_pack" kind="resource_pack" /> },
  {
    path: "addons", label: "Add-ons", description: "New blocks, creatures and more, for your Bedrock servers. Java servers use plugins and mods in their place.", content: <Addons />,
    from: (s) => ({ to: `/servers/${s.id}/addons`, label: `Add-ons of ${s.name}` }),
  },
  {
    path: "worlds", label: "Worlds", description: "Adventure maps and finished worlds. One becomes a new server, or replaces the world of a server you have.", content: <Worlds />,
    from: (s) => ({ to: `/import?server=${s.id}`, label: `Replace the world of ${s.name}` }),
  },
  { path: "servers", label: "Servers", description: "Start from a server that somebody else has set up.", content: <ListedServers /> },
];

/** Everything that can be added to a server or become one. */
export function BrowsePage() {
  const { section: path } = useParams();
  const [address] = useSearchParams();
  const section = sections.find((s) => s.path === path);
  const serverId = section?.from ? address.get("server") : null;
  const server = useQuery({ ...queries.instance(serverId ?? ""), enabled: serverId !== null }).data;
  if (!section) return <Page title="Page not found"><EmptyState title="There is nothing at this address" actions={<LinkButton to="/browse" kind="primary">Browse</LinkButton>} /></Page>;
  // Whoever comes from a server only wants this for it, and goes back there.
  if (server) return <Page title={section.label} parent={section.from!(server)} description={`For ${server.name}.`}>{section.content}</Page>;
  return (
    <Page title={section.label} description={section.description} tabs={sections.map((s) => ({ to: `/browse/${s.path}`, label: s.label }))}>
      {section.content}
    </Page>
  );
}
