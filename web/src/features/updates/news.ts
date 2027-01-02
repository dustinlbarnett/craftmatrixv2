import { useQuery } from "@tanstack/react-query";
import { queries, type Schema } from "@/api";
import { useMay } from "@/app/session";
import { count } from "@/lib/format";
import { softwareNames } from "../words";

type News = Schema["InstanceUpdates"];
type Instance = Schema["Instance"];

/** What is out of date on one server, or undefined. */
export function useNews(id: string): News | undefined {
  return useQuery(queries.updates()).data?.instances.find((n) => n.instance_id === id);
}

const pluginWord = (i: Pick<Instance, "software">) => (i.software === "fabric" || i.software === "forge" ? "mod" : "plugin");

/** The same in a few words, such as "Minecraft 26.3, 2 plugins". */
export function inShort(news: News, i: Pick<Instance, "software">): string {
  return [
    news.minecraft_version && `Minecraft ${news.minecraft_version}`,
    news.modpack && `modpack ${news.modpack.version_name}`,
    news.software && softwareNames[i.software],
    news.plugins > 0 && count(news.plugins, pluginWord(i)),
  ].filter(Boolean).join(", ");
}

/** How many things need an update: servers, and for who sees all of them also agents and the control plane. */
export function useUpdateCount(): number {
  const updates = useQuery(queries.updates()).data;
  const hosts = useQuery(queries.hosts()).data ?? [];
  const platform = useMay("viewer");
  if (!updates) return 0;
  if (!platform) return updates.instances.length;
  return updates.instances.length + hosts.filter((h) => h.agent_outdated).length + (updates.control_plane.latest ? 1 : 0);
}
