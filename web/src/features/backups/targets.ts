import type { Schema } from "@/api/client";

type Backup = Schema["Backup"];
type Instance = Schema["Instance"];

export const hasCopy = (b: Pick<Backup, "copy">) => b.copy?.state === "ready";

/** Whether a host has to fetch the backup from the storage first. */
export const mustFetch = (b: Backup, into: Instance) => !b.on_host || into.host_id !== b.host_id;

/** Where a backup can go: the same software, with the server it is from first. Only one with a copy can go to another host. */
export function restoreTargets(b: Backup, instances: Instance[]): Instance[] {
  const own = (i: Instance) => Number(i.id === b.instance_id);
  return instances.filter((i) => (hasCopy(b) || !mustFetch(b, i)) && i.software === b.software).sort((x, y) => own(y) - own(x) || x.name.localeCompare(y.name));
}

/** Whether files of a server can be saved or replaced now. */
export const canBackUp = (i: Instance): boolean => ["running", "unhealthy", "stopped", "crashed"].includes(i.state) && !i.active_job_id;
