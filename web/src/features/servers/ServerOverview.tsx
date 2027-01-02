import { useQuery } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { queries, type Schema } from "@/api";
import { useMay } from "@/app/session";
import { Columns, EmptyState, EntryList, Facts, Meter, Section, Split, Stack, Text, TextLink, Time, CopyText, LinkButton, Notice } from "@/components";
import { megabytes, num, ofMegabytes } from "@/lib/format";
import { hasPublicAddress } from "../hosts/HostParts";
import { ActiveJob, LastFailure, RecentJobs } from "../jobs/JobProgress";
import { UpdateNotice } from "../updates/UpdateNotice";
import { useServer } from "./ServerPage";
import { ServerStatus } from "./ServerTable";
import { WaitingNotice } from "./WaitingNotice";

type Instance = Schema["Instance"];

export function ServerOverview() {
  const i = useServer();
  return (
    <Split
      aside={
        <>
          <Section title="Details"><Details instance={i} /></Section>
          <Section title="Recent activity"><RecentJobs instanceId={i.id} /></Section>
        </>
      }
    >
      {i.active_job_id ? <ActiveJob id={i.active_job_id} /> : <LastFailure instanceId={i.id} />}
      <WaitingNotice instance={i} />
      <UpdateNotice instance={i} />
      <Section title="Right now"><Usage instance={i} /></Section>
      {i.kind === "proxy" ? <Behind proxy={i} /> : <HowToJoin instance={i} />}
    </Split>
  );
}

function Usage({ instance: i }: { instance: Instance }) {
  const operator = useMay("operator", i.id);
  const u = i.usage;
  if (!u) return <Text tone="muted">{i.state === "stopped" ? "The server is stopped, so there is nothing to measure." : "No measurements yet."}</Text>;
  return (
    <Stack gap="loose">
      <Columns min="narrow">
        <Figure label="Players online" value={i.players ? `${i.players.online} of ${i.players.max}` : "Unknown"} more={operator && i.kind === "server" && !!i.players?.online && <TextLink to={`/servers/${i.id}/players`}>See who is online</TextLink>} />
        <Figure label="CPU" value={`${num(u.cpu_cores)} ${i.cpu_limit ? `of ${num(i.cpu_limit)} ` : ""}cores`} />
        <Figure label={i.kind === "proxy" ? "Files" : "World and files"} value={u.disk_used_mb === null ? "Not measured yet" : megabytes(u.disk_used_mb)} />
      </Columns>
      <Stack gap="tight">
        <Meter label="Memory" value={u.memory_mb} max={i.memory_mb} text={ofMegabytes(u.memory_mb, i.memory_mb)} />
        {i.software !== "bedrock" && <Text tone="muted" size="small">Java often reserves all of its memory at the start, so a high and flat value is normal.</Text>}
      </Stack>
    </Stack>
  );
}

function Figure({ label, value, more }: { label: string; value: string; more?: ReactNode }) {
  return <Stack gap="none"><Text tone="muted" size="small">{label}</Text><Text size="figure">{value}</Text>{more}</Stack>;
}

function Details({ instance: i }: { instance: Instance }) {
  const host = useQuery(queries.host(i.host_id));
  const hosts = useMay("viewer");
  const sources = { new: "Deployed new", imported: "Imported", existing_volume: "Deployed on kept data" };
  return (
    <Facts items={[
      { label: "Host", value: hosts ? <TextLink to={`/hosts/${i.host_id}`}>{host.data?.name ?? "Host"}</TextLink> : host.data?.name ?? "-" },
      ...(i.minecraft_version ? [{ label: "Minecraft version", value: i.minecraft_version }] : []),
      { label: "Memory limit", value: megabytes(i.memory_mb) },
      { label: "CPU limit", value: i.cpu_limit ? `${num(i.cpu_limit)} cores` : "None" },
      { label: "Origin", value: sources[i.source] },
      { label: "Created", value: <Time value={i.created_at} /> },
      { label: "Last checked", value: <Time value={i.observed_at} /> },
    ]} />
  );
}

function HowToJoin({ instance: i }: { instance: Instance }) {
  const host = useQuery(queries.host(i.host_id));
  const open = useMay("viewer", i.proxy_id) && i.proxy_id !== null;
  const proxy = useQuery({ ...queries.instance(i.proxy_id ?? ""), enabled: open });
  const config = useQuery({ ...queries.proxy(i.proxy_id ?? ""), enabled: open });
  const admin = useMay("admin", i.id);
  const entry = config.data?.backends.find((b) => b.server_id === i.id);
  if (i.software === "bedrock") {
    const address = i.settings.player_address || (host.data && hasPublicAddress(host.data) ? host.data.agent_address : "");
    return (
      <Section title="How players join">
        <Stack gap="tight">
          {address ? (
            <>
              <Text>{`In the game, players open Play, then Servers, and add a server with this address and port ${i.host_port}:`}</Text>
              <CopyText label="Address for players" text={address} />
            </>
          ) : host.data && (
            <Notice tone="warn" title="The address for players is missing" actions={admin && <LinkButton small to={`/servers/${i.id}/settings`}>Open settings</LinkButton>}>
              {`The host is behind a firewall, so the console does not know where players reach it. ${admin ? "Fill in" : "Ask an admin to fill in"} the address for players under Settings. The port is ${i.host_port}.`}
            </Notice>
          )}
          {address && !i.settings.player_address && <Text tone="muted" size="small">For players from the internet, fill in the address for players under Settings.</Text>}
          {i.settings.lan_visible
            ? <Text>Consoles and other devices in the same network as the host also find it by themselves, among the LAN games.</Text>
            : <Text tone="muted" size="small">Consoles cannot add a server by its address. For those in the same network as the host, turn on Show on the local network under Settings.</Text>}
        </Stack>
      </Section>
    );
  }
  return (
    <Section title="How players join">
      {i.exposure === "direct" && host.data && !hasPublicAddress(host.data) && <Text>{`The host is behind a firewall, so players on the internet cannot join directly. Put this server behind a proxy on another host, or forward port ${i.host_port} to the host and enter its address for players there.`}</Text>}
      {i.exposure === "direct" && host.data && hasPublicAddress(host.data) && <Stack gap="tight"><Text>Players connect straight to this server:</Text><CopyText label="Address for players" text={`${host.data.agent_address}:${i.host_port}`} /></Stack>}
      {i.exposure === "proxy_only" && !i.proxy_id && <Text>Nobody can join yet. The server accepts players only through a proxy, and it has none.</Text>}
      {i.proxy_id && (
        <Text>
          Through {open ? <TextLink to={`/servers/${i.proxy_id}`}>{proxy.data?.name ?? "its proxy"}</TextLink> : "a proxy that an admin looks after"}
          {entry && <>, with <Text mono strong>{`/server ${entry.alias}`}</Text></>}
          {entry?.default_order === 1 ? ". New players land here first." : "."}
        </Text>
      )}
    </Section>
  );
}

function Behind({ proxy }: { proxy: Instance }) {
  const config = useQuery(queries.proxy(proxy.id));
  const instances = useQuery(queries.instances());
  const backends = [...(config.data?.backends ?? [])].sort((a, b) => (a.default_order ?? 1e9) - (b.default_order ?? 1e9));
  return (
    <Section title="Servers behind this proxy" description={proxy.settings.lan_visible ? "Minecraft: Java Edition in the same network as the host lists this proxy by itself, among the LAN games. Bedrock players add it by its address." : undefined}>
      {config.data && backends.length === 0 && <EmptyState title="No servers yet" />}
      <EntryList label="Servers behind this proxy" entries={backends.map((b) => {
        const server = instances.data?.find((i) => i.id === b.server_id);
        return {
          key: b.id,
          title: server ? <TextLink to={`/servers/${server.id}`}>{b.alias}</TextLink> : b.alias,
          note: [b.default_order === 1 ? "Players land here first" : b.default_order ? `Landing server ${b.default_order}` : null, b.server_id ? null : `Outside the platform, ${b.address}:${b.port}`].filter(Boolean).join(". ") || "Reached with /server",
          end: server && <ServerStatus instance={server} />,
        };
      })} />
    </Section>
  );
}
