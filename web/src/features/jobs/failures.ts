import { useQuery } from "@tanstack/react-query";
import { useSyncExternalStore } from "react";
import { queries } from "@/api";
import type { Schema } from "@/api/client";

type Job = Schema["Job"];

/** These often run by themselves, and say nothing about whether the server itself is fine. */
const aside: Job["type"][] = ["manage_players", "backup", "upload_backup"];

/** The newest failure that nothing has made up for, in jobs with the newest first. */
export function openFailure(jobs: Job[], dismissed: ReadonlySet<string>): Job | null {
  const worked = new Set<Job["type"]>();
  let fine = false;
  for (const job of jobs) {
    if (job.state === "succeeded") {
      worked.add(job.type);
      fine ||= !aside.includes(job.type);
    } else if (job.state === "failed" && !worked.has(job.type) && !(fine && !aside.includes(job.type))) {
      return dismissed.has(job.id) ? null : job;
    }
  }
  return null;
}

const key = "craftmatrix.dismissed-failures";
let dismissed: ReadonlySet<string> = read();
const listeners = new Set<() => void>();

function read(): ReadonlySet<string> {
  try {
    return new Set(JSON.parse(localStorage.getItem(key) ?? "[]") as string[]);
  } catch {
    return new Set();
  }
}

/** Hides a failure for good in this browser. */
export function dismissFailure(id: string) {
  dismissed = new Set([...dismissed, id].slice(-100));
  try {
    localStorage.setItem(key, JSON.stringify([...dismissed]));
  } catch {
    // Without storage it is hidden until the page is loaded again.
  }
  for (const changed of listeners) changed();
}

function subscribe(changed: () => void) {
  listeners.add(changed);
  return () => void listeners.delete(changed);
}

/** The failure to show for a server. A list does not ask about servers without one. */
export function useFailure(instanceId: string, inList = false): Job | null {
  const gone = useSyncExternalStore(subscribe, () => dismissed);
  const failed = useQuery({ ...queries.failedJobs(), enabled: inList });
  const suspect = !inList || !!failed.data?.some((j) => j.instance_id === instanceId && !gone.has(j.id));
  const jobs = useQuery({ ...queries.recentJobs(instanceId), enabled: suspect });
  return suspect && jobs.data ? openFailure(jobs.data, gone) : null;
}
