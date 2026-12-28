import { useQuery } from "@tanstack/react-query";
import { useSearchParams } from "react-router";
import { api, call, queries } from "@/api";
import { FormActions, LinkButton, Page, Section } from "@/components";
import { CurseForgeSearch } from "../plugins/CurseForgeSearch";
import { mcpedl } from "./addons";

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
      <Section title="More on MCPEDL" description="MCPEDL does not let programs search it, so download the file there yourself. Then upload it on the page Add-ons of your server. This needs no key.">
        <FormActions>
          {server && <LinkButton icon="import" to={`/servers/${server.id}/addons`}>Upload a file</LinkButton>}
          <LinkButton to={mcpedl}>Open MCPEDL</LinkButton>
        </FormActions>
      </Section>
    </Page>
  );
}
