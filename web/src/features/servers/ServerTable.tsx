import { useQuery } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { queries, type Schema } from "@/api";
import { useMay } from "@/app/session";
import { DataTable, IconLink, Meter, Row, Stack, Status, Text, TextLink, type Column } from "@/components";
import { num, ofMegabytes } from "@/lib/format";
import { useFailure } from "../jobs/failures";
import { inShort, useNews } from "../updates/news";
import { instanceStates, jobDoing, jobNames, software } from "../words";
import { ServerQuickActions } from "./ServerActions";
import { byProxy } from "./tree";

type Instance = Schema["Instance"];

export function ServerStatus({ instance }: { instance: Instance }) {
  const job = useQuery({ ...queries.job(instance.active_job_id ?? ""), enabled: instance.active_job_id !== null });
  const [tone, word] = instanceStates[instance.state];
  if (instance.active_job_id && job.data) return <Status tone="busy">{jobDoing[job.data.type]}</Status>;
  return <Status tone={tone}>{word}</Status>;
}

function Update({ instance }: { instance: Instance }) {
  const news = useNews(instance.id);
  return news ? <IconLink icon="update" to="/updates" label={`Updates for ${instance.name}: ${inShort(news, instance)}`} /> : null;
}

/** Points to the server, which says more. */
function Failure({ instance: i }: { instance: Instance }) {
  const job = useFailure(i.id, true);
  return job && !i.active_job_id ? <Status tone="bad"><Text size="small"><TextLink to={`/servers/${i.id}`}>{`${jobNames[job.type]} failed`}</TextLink></Text></Status> : null;
}

/** Servers under the proxy that leads to them. */
export function ServerTable({ instances, hideHost, empty }: { instances: Instance[]; hideHost?: boolean; empty: ReactNode }) {
  const hosts = useQuery(queries.hosts());
  const hostName = (id: string) => hosts.data?.find((h) => h.id === id)?.name ?? "";
  const linked = useMay("viewer");
  const rows = byProxy(instances);
  const columns: Column<(typeof rows)[number]>[] = [
    {
      header: "Name",
      cell: ({ instance: i }) => <Stack gap="none"><Row><TextLink to={`/servers/${i.id}`}>{i.name}</TextLink><Update instance={i} /></Row><Text tone="muted" size="small">{software(i)}</Text></Stack>,
    },
    { header: "Status", cell: ({ instance: i }) => <Stack gap="none"><ServerStatus instance={i} /><Failure instance={i} /></Stack> },
    { header: "Players", numeric: true, cell: ({ instance: i }) => (i.players ? `${i.players.online} / ${i.players.max}` : <Text tone="muted">-</Text>) },
    { header: "CPU", numeric: true, wideOnly: true, cell: ({ instance: i }) => (i.usage ? `${num(i.usage.cpu_cores)} cores` : <Text tone="muted">-</Text>) },
    { header: "Memory", wideOnly: true, cell: ({ instance: i }) => <Meter small label={`Memory of ${i.name}`} value={i.usage?.memory_mb ?? 0} max={i.memory_mb} text={ofMegabytes(i.usage?.memory_mb ?? 0, i.memory_mb)} /> },
    { header: "Host", wideOnly: true, cell: ({ instance: i }) => linked ? <TextLink to={`/hosts/${i.host_id}`}>{hostName(i.host_id)}</TextLink> : hostName(i.host_id) },
    { header: "Actions", actions: true, cell: ({ instance: i }) => <ServerQuickActions instance={i} /> },
  ];
  return <DataTable dense label="Servers" rows={rows} rowKey={(r) => r.instance.id} nested={(r) => r.nested} columns={hideHost ? columns.filter((c) => c.header !== "Host") : columns} empty={empty} />;
}
