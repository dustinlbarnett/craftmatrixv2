import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { api, call, queries, useAction, type Schema } from "@/api";
import { useMay } from "@/app/session";
import { Button, DataTable, EmptyState, EntryList, LinkButton, Notice, Page, Row, Section, Stack, Text, TextLink, Time } from "@/components";
import { count } from "@/lib/format";
import { AgentButton, UpdateAllAgents } from "../hosts/AgentUpdate";
import { QueryView } from "../QueryView";
import { can, StopDialog } from "../servers/ServerActions";
import { software, softwareNames } from "../words";
import { VersionDialog } from "./VersionDialog";

type Instance = Schema["Instance"];

export function UpdatesPage() {
  const query = useQuery(queries.updates());
  const operator = useMay("operator");
  const check = useAction(() => call(api.POST("/updates/check")), { changes: [["updates"]] });
  const busy = check.isPending || query.data?.checking === true;
  return (
    <Page title="Updates" description={query.data && (query.data.checked_at ? <>Checked <Time value={query.data.checked_at} />, and again every 6 hours. Nothing is updated by itself.</> : "The first check starts soon.")}
      actions={operator && <Button icon="restart" busy={busy} onClick={() => check.mutate()}>Check now</Button>}>
      <QueryView query={query}>{(updates) => <Lists updates={updates} />}</QueryView>
    </Page>
  );
}

function Lists({ updates }: { updates: Schema["Updates"] }) {
  const instances = useQuery(queries.instances());
  const hosts = useQuery(queries.hosts());
  const platform = useMay("viewer");
  const old = platform ? (hosts.data ?? []).filter((h) => h.agent_outdated) : [];
  const own = platform ? updates.control_plane : { ...updates.control_plane, latest: null };
  const rows = updates.instances.flatMap((news) => {
    const instance = instances.data?.find((i) => i.id === news.instance_id);
    return instance ? [{ news, instance }] : [];
  });
  const nothing = rows.length === 0 && old.length === 0 && !own.latest;
  return (
    <Stack gap="loose">
      {updates.unavailable.length > 0 && <Notice tone="warn" title="Some sites did not answer">{`${updates.unavailable.join(", ")}. Updates from there may be missing.`}</Notice>}
      {nothing && updates.checked_at && instances.data && hosts.data && <Section><EmptyState title="Everything is up to date">New versions appear here, and next to Updates in the menu.</EmptyState></Section>}
      {(own.latest || old.length > 0) && (
        <Section title="CraftMatrix" actions={<UpdateAllAgents hosts={old} />}>
          <EntryList label="CraftMatrix" entries={[
            ...(own.latest ? [{ key: "own", title: `Version ${own.latest}`, note: <>This console runs {own.version}. On its machine, open the CraftMatrix folder and run <Text mono>sudo ./craftmatrix update</Text></> }] : []),
            ...old.map((h) => ({ key: h.id, title: <TextLink to={`/hosts/${h.id}`}>{`Agent on ${h.name}`}</TextLink>, note: agentNote(h), end: <Row><AgentButton host={h} named /><LinkButton small to={`/hosts/${h.id}`}>Open host</LinkButton></Row> })),
          ]} />
        </Section>
      )}
      {rows.length > 0 && (
        <Section title="Servers" flush>
          <DataTable label="Servers with updates" rows={rows} rowKey={(r) => r.instance.id} columns={[
            { header: "Name", cell: ({ instance: i }) => <Stack gap="none"><TextLink to={`/servers/${i.id}`}>{i.name}</TextLink><Text tone="muted" size="small">{software(i)}</Text></Stack> },
            { header: "Minecraft", cell: ({ news, instance: i }) => news.minecraft_version ?? (i.kind === "proxy" ? <Text tone="muted">-</Text> : <None />) },
            { header: "Server software", cell: ({ news, instance: i }) => news.modpack ? <Stack gap="none"><Text>{`Modpack ${news.modpack.version_name}`}</Text><Text tone="muted" size="small">It brings the rest</Text></Stack> : news.software ? <Stack gap="none"><Text>{`${softwareNames[i.software]} ${news.software.latest}`}</Text><Text tone="muted" size="small">{`Has ${news.software.current}`}</Text></Stack> : <None /> },
            { header: "Plugins and mods", cell: ({ news, instance: i }) => news.plugins > 0 ? <TextLink to={`/servers/${i.id}/plugins`}>{count(news.plugins, "update")}</TextLink> : <None /> },
            { header: "Actions", actions: true, cell: ({ news, instance: i }) => <Actions news={news} instance={i} /> },
          ]} />
        </Section>
      )}
    </Stack>
  );
}

function agentNote({ agent_version, agent_update: update }: Schema["Host"]) {
  if (update?.state === "running") return `Updating to ${update.version}. Servers keep running`;
  if (update) return `The agent was not updated. ${update.message ?? ""}`;
  return `Has ${agent_version}, which is older than this console`;
}

const None = () => <Text tone="muted">Up to date</Text>;

function Actions({ news, instance: i }: { news: Schema["InstanceUpdates"]; instance: Instance }) {
  const operator = useMay("operator", i.id);
  const admin = useMay("admin", i.id);
  const [ask, setAsk] = useState<"restart" | "version" | null>(null);
  return (
    <>
      {news.software && operator && <Button small disabled={!can("restart", i)} label={`Restart to update ${i.name}`} onClick={() => setAsk("restart")}>Restart to update</Button>}
      {" "}
      {news.minecraft_version && admin && <Button small disabled={i.active_job_id !== null} label={`Change version of ${i.name}`} onClick={() => setAsk("version")}>Change version</Button>}
      {news.modpack && admin && <LinkButton small label={`Update the modpack of ${i.name}`} to={`/servers/${i.id}/modpack`}>Update modpack</LinkButton>}
      {ask === "restart" && <StopDialog instance={i} restart onClose={() => setAsk(null)} />}
      {ask === "version" && <VersionDialog instance={i} onClose={() => setAsk(null)} />}
    </>
  );
}
