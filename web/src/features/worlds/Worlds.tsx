import { useNavigate, useSearchParams } from "react-router";
import { api, call } from "@/api";
import { FileField, Section } from "@/components";
import { hand } from "@/lib/handed";
import { SiteLinks } from "../plugins/categories";
import { PlanetMinecraftLink } from "../plugins/PlanetMinecraft";
import { CurseForgeSearch } from "../plugins/CurseForgeSearch";

/** Finished worlds, for a new server or for the one in `?server=`. */
export function Worlds() {
  const navigate = useNavigate();
  const [address] = useSearchParams();
  const serverId = address.get("server");
  return (
    <>
      <Section title="1. Download a world" description="Both sites open in a new tab, and need no key.">
        <SiteLinks of="world" />
        <PlanetMinecraftLink of="world" />
      </Section>
      <Section title="2. Bring it here">
        <FileField label="File that you downloaded" accept=".zip,.gz" file={null} hint="A .zip or .tar.gz file. The next page asks where it goes"
          onChange={(file) => {
            if (!file) return;
            hand([file]);
            void navigate(`/import?content=world${serverId ? `&server=${serverId}` : ""}`);
          }} />
      </Section>
      <CurseForgeSearch of="world" what="world" name="worlds" byVersion to={(id) => `/browse/worlds/${id}${serverId ? `?server=${serverId}` : ""}`}
        search={({ version, ...query }) => call(api.GET("/worlds", { params: { query: { ...query, minecraft_version: version } } }))} />
    </>
  );
}
