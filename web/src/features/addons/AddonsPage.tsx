import { useQuery } from "@tanstack/react-query";
import { useSearchParams } from "react-router";
import { api, call, queries } from "@/api";
import { Page } from "@/components";
import { CurseForgeSearch } from "../plugins/CurseForgeSearch";

/** Add-ons on CurseForge, for the Bedrock server in `?server=` or for one that is chosen later. */
export function AddonsPage() {
  const [address] = useSearchParams();
  const serverId = address.get("server");
  const server = useQuery({ ...queries.instance(serverId ?? ""), enabled: serverId !== null }).data;
  return (
    <Page title="Add-ons" parent={server ? { to: `/servers/${server.id}/addons`, label: `Add-ons of ${server.name}` } : { to: "/servers", label: "Servers" }}
      description={server ? `Add-ons from CurseForge, for ${server.name}.` : "Add-ons from CurseForge, for your Bedrock servers. Java servers use plugins and mods in their place."}>
      <CurseForgeSearch what="add-on" name="addons" to={(id) => `/addons/${id}${serverId ? `?server=${serverId}` : ""}`}
        search={({ q, sort, cursor }) => call(api.GET("/addons", { params: { query: { q, sort, cursor } } }))} />
    </Page>
  );
}
