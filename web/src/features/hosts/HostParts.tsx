import type { Schema } from "@/api";
import { Meter, PartsBar, Status, Text } from "@/components";
import { megabytes, num, ofMegabytes } from "@/lib/format";
import { hostStates } from "../words";

export function HostStatus({ host }: { host: Schema["Host"] }) {
  const [tone, word] = host.enrollment && host.enrollment.state !== "waiting_for_agent"
    ? (["bad", host.enrollment.state === "failed" ? "Could not connect" : "Token expired"] as const)
    : hostStates[host.status];
  return <Status tone={tone}>{word}</Status>;
}

export const engineText = (host: Schema["Host"]) =>
  host.engine ? `${host.engine.name === "docker" ? "Docker" : "Podman"} ${host.engine.version}${host.engine.rootless ? ", rootless" : ""}` : "No agent yet";

/** Whether a host has an address that others can use. Behind a firewall, it may only have the one inside WireGuard. */
export const hasPublicAddress = (host: Schema["Host"]) => !host.network.behind_firewall || host.agent_address !== host.private_address;

/** How the memory of a host is given out. */
export function MemoryUse({ host, instances }: { host: Schema["Host"]; instances: Schema["Instance"][] }) {
  if (!host.capacity) return null;
  const total = host.capacity.memory_total_mb - host.capacity.memory_reserved_mb;
  const here = instances.filter((i) => i.host_id === host.id).sort((a, b) => a.created_at.localeCompare(b.created_at) || a.id.localeCompare(b.id));
  const free = total - here.reduce((n, i) => n + i.memory_mb, 0);
  return (
    <PartsBar label={`Memory given to servers on ${host.name}`} total={total} free={free >= 0 ? megabytes(free) : "None"}
      parts={here.map((i) => ({ key: i.id, label: i.name, value: i.memory_mb, text: megabytes(i.memory_mb) }))} />
  );
}

export function HostMeters({ host }: { host: Schema["Host"] }) {
  const { capacity: c, usage: u } = host;
  if (!c) return <Text tone="muted">No measurements yet.</Text>;
  const disk = c.disk_total_mb - c.disk_free_mb;
  return (
    <>
      {u && <Meter label="CPU" value={u.cpu_cores} max={c.cpu_count} text={`${num(u.cpu_cores)} of ${c.cpu_count} cores`} warnAt={0.9} />}
      {u && <Meter label="Memory in use" value={u.memory_mb} max={c.memory_total_mb} text={ofMegabytes(u.memory_mb, c.memory_total_mb)} warnAt={0.9} />}
      <Meter label="Disk" value={disk} max={c.disk_total_mb} text={ofMegabytes(disk, c.disk_total_mb)} warnAt={0.9} />
    </>
  );
}

/** Below this, log capture pauses to protect the worlds. */
const pausesLogs = 2 * 1024;
export const lowDisk = (host: Schema["Host"]) => (host.capacity ? host.capacity.disk_free_mb < pausesLogs : false);
