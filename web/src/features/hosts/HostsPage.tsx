import { useQuery } from "@tanstack/react-query";
import { queries, type Schema } from "@/api";
import { useMay } from "@/app/session";
import { Card, Columns, EmptyState, LinkButton, Notice, Page, Section, Stack, Text } from "@/components";
import { count } from "@/lib/format";
import { QueryView } from "../QueryView";
import { AgentNotice } from "./AgentUpdate";
import { engineText, hasPublicAddress, HostMeters, HostStatus, lowDisk, MemoryUse } from "./HostParts";

export function HostsPage() {
  const hosts = useQuery(queries.hosts());
  const instances = useQuery(queries.instances());
  const admin = useMay("admin");
  const add = admin && <LinkButton to="/hosts/new" kind="primary" icon="add">Add host</LinkButton>;
  return (
    <Page title="Hosts" description="The Linux machines that run your servers." actions={hosts.data?.length ? add : undefined}>
      <QueryView query={hosts}>
        {(all) => all.length === 0
          ? <Section><EmptyState title="No hosts yet" actions={add}>Add a Linux machine to run your first server on it.</EmptyState></Section>
          : <Columns min="wide">{all.map((h) => <HostCard key={h.id} host={h} instances={instances.data ?? []} />)}</Columns>}
      </QueryView>
    </Page>
  );
}

function HostCard({ host, instances }: { host: Schema["Host"]; instances: Schema["Instance"][] }) {
  const running = instances.filter((i) => i.host_id === host.id);
  return (
    <Card title={host.name} to={`/hosts/${host.id}`} status={<HostStatus host={host} />} subtitle={`${hasPublicAddress(host) ? host.agent_address : "Behind a firewall"}, ${engineText(host)}`}>
      {host.capacity ? (
        <>
          <Stack gap="tight">
            <Text strong>{running.length ? `Memory given to ${count(running.length, "server")}` : "No servers on this host"}</Text>
            <MemoryUse host={host} instances={instances} />
          </Stack>
          <Stack><HostMeters host={host} /></Stack>
          <HostWarnings host={host} />
        </>
      ) : <Text tone="muted">{host.enrollment?.message ?? "Run the install command on the host to connect it."}</Text>}
    </Card>
  );
}

export function HostWarnings({ host }: { host: Schema["Host"] }) {
  const problems = host.checks.filter((c) => c.result !== "pass");
  return (
    <>
      {lowDisk(host) && <Notice tone="bad" title="Under 2 GB of disk left">New log lines are not kept until there is more space.</Notice>}
      <AgentNotice host={host} />
      {problems.map((c) => <Notice key={c.name} tone={c.result === "fail" ? "bad" : "warn"}>{c.message}</Notice>)}
    </>
  );
}
