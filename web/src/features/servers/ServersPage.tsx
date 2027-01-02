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
  const limited = !useMay("viewer");
  const buttons = admin && (
    <>
      <LinkButton to="/import" icon="import">Import</LinkButton>
      <LinkButton to="/deploy" kind="primary" icon="add">New server</LinkButton>
    </>
  );
  const all = instances.data ?? [];
  // Players behind a proxy are counted by the proxy already.
  const online = all.filter((i) => !all.some((p) => p.id === i.proxy_id)).reduce((n, i) => n + (i.players?.online ?? 0), 0);
  const running = all.filter((i) => i.state === "running").length;
  return (
    <Page title="Servers" description={all.length > 0 && `${running} of ${all.length} running, ${count(online, "player")} online`} actions={all.length > 0 && buttons}>
      <QueryView query={instances}>
        {(list) => (
          <Section flush>
            <List all={list} empty={limited
              ? <EmptyState title="No servers yet">An admin chooses which servers you can see. Ask them for access to one.</EmptyState>
              : <EmptyState title="No servers yet" actions={<>{admin && <LinkButton to="/browse" icon="browse">Browse modpacks and worlds</LinkButton>}{buttons}</>}>Deploy a new server, start from a modpack or a world, or import a world or server you already have.</EmptyState>} />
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
