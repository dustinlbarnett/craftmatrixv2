import { useQuery } from "@tanstack/react-query";
import { useParams } from "react-router";
import { queries, type Schema } from "@/api";
import { useMay } from "@/app/session";
import { DataTable, EmptyState, Page, Section, Status, TextLink, Time } from "@/components";
import { bytes } from "@/lib/format";
import { QueryView } from "../QueryView";
import { LogViewer } from "./LogViewer";

type LogSet = Schema["LogSet"];
const kinds: [string, string, (s: LogSet) => boolean][] = [
  ["Servers and proxies", "No servers yet", (s) => s.source === "instance" && !s.removed],
  ["Removed servers", "No removed servers have logs", (s) => s.source === "instance" && s.removed],
  ["Platform", "No platform logs", (s) => s.source !== "instance"],
];

export function LogsPage() {
  const sets = useQuery(queries.logSets());
  const hosts = useQuery(queries.hosts());
  const everything = useMay("operator");
  const retention = useQuery({ ...queries.retention(), enabled: useMay("viewer") });
  return (
    <Page title="Logs" description={retention.data && `Kept for ${retention.data.log_days} days, also after a server is removed.`}>
      <QueryView query={sets}>
        {(all) => kinds.slice(0, everything ? undefined : 1).map(([title, empty, pick]) => (
          <Section key={title} title={title} flush>
            <DataTable label={title} rows={all.filter(pick)} rowKey={(s) => s.id} empty={<EmptyState title={empty} />} columns={[
              { header: "Log", cell: (s) => <TextLink to={`/logs/${s.id}`}>{s.source === "agent" ? `Agent on ${s.name}` : s.name}</TextLink> },
              { header: "Host", cell: (s) => hosts.data?.find((h) => h.id === s.host_id)?.name ?? "-" },
              { header: "Since", cell: (s) => <Time value={s.first_day} /> },
              { header: "Size", numeric: true, cell: (s) => bytes(s.size_bytes) },
              { header: "Complete", cell: (s) => s.gaps.length === 0 ? <Status tone="good">Yes</Status> : <Status tone="warn">Has gaps</Status> },
            ]} />
          </Section>
        ))}
      </QueryView>
    </Page>
  );
}

export function LogPage() {
  const { id = "" } = useParams();
  return (
    <QueryView query={useQuery(queries.logSets())}>
      {(all) => {
        const set = all.find((s) => s.id === id);
        const name = !set ? "Log" : set.source === "agent" ? `Agent on ${set.name}` : set.name;
        return <Page title={name} parent={{ to: "/logs", label: "Logs" }}>{set ? <LogViewer id={id} name={name} live={!set.removed} /> : <EmptyState title="This log no longer exists" />}</Page>;
      }}
    </QueryView>
  );
}
