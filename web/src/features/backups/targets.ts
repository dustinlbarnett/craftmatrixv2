import type { Schema } from "@/api/client";

/** Where a backup can go: the same host and software, with the server it is from first. */
export function restoreTargets(b: Schema["Backup"], instances: Schema["Instance"][]): Schema["Instance"][] {
  const own = (i: Schema["Instance"]) => Number(i.id === b.instance_id);
  return instances.filter((i) => i.host_id === b.host_id && i.software === b.software).sort((x, y) => own(y) - own(x) || x.name.localeCompare(y.name));
}
