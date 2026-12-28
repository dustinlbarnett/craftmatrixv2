import { useQuery } from "@tanstack/react-query";
import { useNavigate, useSearchParams } from "react-router";
import { api, call, queries } from "@/api";
import { FileField, FormActions, LinkButton, Page, Section } from "@/components";
import { hand } from "@/lib/handed";
import { CurseForgeSearch } from "../plugins/CurseForgeSearch";

/** Finished worlds, for a new server or for the one in `?server=`. */
export function WorldsPage() {
  const navigate = useNavigate();
  const [address] = useSearchParams();
  const serverId = address.get("server");
  const server = useQuery({ ...queries.instance(serverId ?? ""), enabled: serverId !== null }).data;
  return (
    <Page title="Worlds" parent={server ? { to: `/import?server=${server.id}`, label: `Replace the world of ${server.name}` } : { to: "/servers", label: "Servers" }}
      description={server ? `Adventure maps and finished worlds, for ${server.name}.` : "Adventure maps and finished worlds. One becomes a new server, or replaces the world of a server you have."}>
      <Section title="1. Download a world" description="CurseForge opens in a new tab, and needs no key.">
        <FormActions><LinkButton to="https://www.curseforge.com/minecraft/worlds" kind="primary">Browse CurseForge</LinkButton></FormActions>
      </Section>
      <Section title="2. Bring it here">
        <FileField label="File that you downloaded" accept=".zip,.gz" file={null} hint="A .zip or .tar.gz file. The next page asks where it goes"
          onChange={(file) => {
            if (!file) return;
            hand([file]);
            void navigate(`/import?content=world${serverId ? `&server=${serverId}` : ""}`);
          }} />
      </Section>
      <CurseForgeSearch what="world" name="worlds" byVersion to={(id) => `/worlds/${id}${serverId ? `?server=${serverId}` : ""}`}
        search={({ version, ...query }) => call(api.GET("/worlds", { params: { query: { ...query, minecraft_version: version } } }))} />
    </Page>
  );
}
