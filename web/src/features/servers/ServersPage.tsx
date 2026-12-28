import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { queries, type Schema } from "@/api";
import { useMay } from "@/app/session";
import { EmptyState, FieldRow, Filters, Inset, LinkButton, Page, Section, SelectField, TextField } from "@/components";
import { count } from "@/lib/format";
import { QueryView } from "../QueryView";
import { ServerTable } from "./ServerTable";
import { kinds, matching, type Kind } from "./tree";

/** Fewer than this are easy to look through. */
const many = 8;

export function ServersPage() {
  const instances = useQuery(queries.instances());
  const admin = useMay("admin");
  const noKey = useQuery({ ...queries.pluginSources(), enabled: admin }).data?.some((s) => s.source === "curseforge" && !s.key_set);
  const buttons = admin && (
    <>
      <LinkButton to="/import" icon="import">Import</LinkButton>
      <LinkButton to="/modpacks" icon="modpack">Browse modpacks</LinkButton>
      <LinkButton to="/worlds" icon="world">{noKey ? "Browse worlds (needs a key)" : "Browse worlds"}</LinkButton>
      <LinkButton to="/addons" icon="addon">{noKey ? "Browse add-ons (needs a key)" : "Browse add-ons"}</LinkButton>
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
            <List all={list} empty={<EmptyState title="No servers yet" actions={buttons}>Deploy a new server, start from a modpack or a world, or import a world or server you already have.</EmptyState>} />
          </Section>
        )}
      </QueryView>
    </Page>
  );
}

function List({ all, empty }: { all: Schema["Instance"][]; empty: React.ReactNode }) {
  const [text, setText] = useState("");
  const [kind, setKind] = useState<Kind | "">("");
  if (all.length < many) return <ServerTable instances={all} empty={empty} />;
  return (
    <>
      <Inset>
        <Filters on={text !== "" || kind !== ""}>
          <FieldRow>
            <TextField type="search" label="Search servers" value={text} onChange={setText} maxLength={100} />
            <SelectField label="Status" value={kind} onChange={setKind} placeholder="All" options={(Object.keys(kinds) as Kind[]).map((k) => ({ value: k, label: kinds[k].label }))} />
          </FieldRow>
        </Filters>
      </Inset>
      <ServerTable instances={matching(all, text, kind)} empty={<EmptyState title="No server matches">Try another name or status.</EmptyState>} />
    </>
  );
}
