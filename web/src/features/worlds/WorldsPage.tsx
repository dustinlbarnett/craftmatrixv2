import { useQuery } from "@tanstack/react-query";
import { useSearchParams } from "react-router";
import { api, call, queries } from "@/api";
import { Page } from "@/components";
import { CurseForgeSearch } from "../plugins/CurseForgeSearch";

/** Worlds on CurseForge, for a new server or for the one in `?server=`. */
export function WorldsPage() {
  const [address] = useSearchParams();
  const serverId = address.get("server");
  const server = useQuery({ ...queries.instance(serverId ?? ""), enabled: serverId !== null }).data;
  return (
    <Page title="Worlds" parent={server ? { to: `/import?server=${server.id}`, label: `Replace the world of ${server.name}` } : { to: "/servers", label: "Servers" }}
      description={server ? `Adventure maps and finished worlds from CurseForge, for ${server.name}.` : "Adventure maps and finished worlds from CurseForge. One becomes a new server, or replaces the world of a server you have."}>
      <CurseForgeSearch what="world" name="worlds" byVersion to={(id) => `/worlds/${id}${serverId ? `?server=${serverId}` : ""}`}
        search={({ version, ...query }) => call(api.GET("/worlds", { params: { query: { ...query, minecraft_version: version } } }))} />
    </Page>
  );
}
