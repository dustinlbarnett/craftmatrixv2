import { useQuery } from "@tanstack/react-query";
import { queries } from "@/api";
import { useMay } from "@/app/session";
import { EmptyState, LinkButton, Page, Section } from "@/components";
import { count } from "@/lib/format";
import { QueryView } from "../QueryView";
import { ServerTable } from "./ServerTable";

export function ServersPage() {
  const instances = useQuery(queries.instances());
  const admin = useMay("admin");
  const buttons = admin && (
    <>
      <LinkButton to="/import" icon="import">Import</LinkButton>
      <LinkButton to="/modpacks" icon="modpack">Browse modpacks</LinkButton>
      <LinkButton to="/worlds" icon="world">Browse worlds</LinkButton>
      <LinkButton to="/deploy" kind="primary" icon="add">New server</LinkButton>
    </>
  );
  const all = instances.data ?? [];
  // Players behind a proxy are counted by the proxy already.
  const online = all.filter((i) => !i.proxy_id).reduce((n, i) => n + (i.players?.online ?? 0), 0);
  const running = all.filter((i) => i.state === "running").length;
  return (
    <Page title="Servers" description={all.length > 0 && `${running} of ${all.length} running, ${count(online, "player")} online`} actions={all.length > 0 && buttons}>
      <QueryView query={instances}>
        {(list) => (
          <Section flush>
            <ServerTable instances={list} empty={<EmptyState title="No servers yet" actions={buttons}>Deploy a new server, start from a modpack or a world, or import a world or server you already have.</EmptyState>} />
          </Section>
        )}
      </QueryView>
    </Page>
  );
}
