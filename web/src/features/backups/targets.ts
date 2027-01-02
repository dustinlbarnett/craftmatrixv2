import type { Schema } from "@/api/client";

type Backup = Schema["Backup"];
type Instance = Schema["Instance"];
type Live = Pick<Schema["FileEntry"], "name" | "type" | "size_bytes" | "modified_at" | "access" | "managed_by">;

export const hasCopy = (b: Pick<Backup, "copy">) => b.copy?.state === "ready";

/** Whether a host has to get the backup first, from the storage or from the other host. */
export const mustFetch = (b: Backup, into: Instance) => !b.on_host || into.host_id !== b.host_id;

/** Where a backup can go: the same software, with the server it is from first. */
export function restoreTargets(b: Backup, instances: Instance[]): Instance[] {
  const own = (i: Instance) => Number(i.id === b.instance_id);
  return instances.filter((i) => (hasCopy(b) || b.on_host) && i.software === b.software).sort((x, y) => own(y) - own(x) || x.name.localeCompare(y.name));
}

/** Whether files of a server can be saved or replaced now. */
export const canBackUp = (i: Instance): boolean => ["running", "unhealthy", "stopped", "crashed"].includes(i.state) && !i.active_job_id;

/** The address of a backup's contents on the Backups tab: its players, or a folder. */
export const inside = (backup: string, path?: string) => `?${new URLSearchParams({ backup, ...(path === undefined ? {} : { path }) })}`;

/** An entry of a backup, and what the server has in its place now. */
export type Compared = Schema["BackupFileList"]["items"][number] & {
  /** Not known for folders, and while the server's files cannot be read. */
  now?: "same" | "changed" | "gone";
  /** Set if the platform looks after the file, so it cannot come back on its own. */
  managed?: Pick<Live, "managed_by" | "access">;
};

const second = (time: string | null) => (time ? Math.floor(Date.parse(time) / 1000) : NaN);

export function compare(items: Schema["BackupFileList"]["items"], live: Live[] | undefined): Compared[] {
  const there = new Map(live?.map((e) => [e.name, e]));
  return items.map((e) => {
    const now = there.get(e.name);
    if (!live) return e;
    if (!now) return { ...e, now: "gone" };
    const managed = now.access === "full" ? {} : { managed: now };
    if (e.type === now.type && e.type !== "file") return { ...e, ...managed };
    const same = e.type === now.type && e.size_bytes === now.size_bytes && second(e.modified_at) === second(now.modified_at);
    return { ...e, ...managed, now: same ? "same" : "changed" };
  });
}
