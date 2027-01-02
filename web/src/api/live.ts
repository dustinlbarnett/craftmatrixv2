import { useQueryClient, type QueryClient } from "@tanstack/react-query";
import { useEffect, useEffectEvent, useState } from "react";
import type { Schema } from "./client";
import { isDone } from "./queries";

function put<T extends { id: string }>(client: QueryClient, list: string, one: string, item: T, gone = false) {
  client.setQueryData<T[]>([list], (all) => {
    if (!all) return all;
    if (gone) return all.filter((x) => x.id !== item.id);
    return all.some((x) => x.id === item.id) ? all.map((x) => (x.id === item.id ? item : x)) : [...all, item];
  });
  client.setQueryData([one, item.id], item);
}

export function applyEvent(client: QueryClient, name: string, data: unknown) {
  switch (name) {
    case "host":
      put(client, "hosts", "host", data as Schema["Host"]);
      break;
    case "instance": {
      const instance = data as Schema["Instance"];
      put(client, "instances", "instance", instance, instance.state === "removed");
      break;
    }
    case "job":
      onJob(client, data as Schema["Job"]);
      break;
    case "batch": {
      const batch = data as Schema["Batch"];
      client.setQueryData(["batch", batch.id], batch);
      for (const job of batch.jobs) client.setQueryData(["job", job.id], job);
      if (batch.state !== "running") refresh(client);
      break;
    }
    case "import":
      put(client, "imports", "import", data as Schema["Import"]);
      break;
    case "updates":
      client.setQueryData(["updates"], data as Schema["Updates"]);
      break;
    case "alert":
      void client.invalidateQueries({ queryKey: ["alerts"] });
      break;
  }
}

function onJob(client: QueryClient, job: Schema["Job"]) {
  client.setQueryData(["job", job.id], job);
  client.setQueryData<Schema["Batch"]>(["batch", job.batch_id], (b) => b && { ...b, jobs: b.jobs.map((j) => (j.id === job.id ? job : j)) });
  void client.invalidateQueries({ queryKey: ["jobs"] });
  if (isDone(job)) refresh(client);
}

/** A finished job can change settings, plugins, proxies, volumes, backups, player lists and free memory. */
function refresh(client: QueryClient) {
  for (const key of ["failed-jobs", "instances", "instance", "hosts", "host", "volumes", "backups", "backup-storage", "groups", "schedules", "updates", "shared-players"]) void client.invalidateQueries({ queryKey: [key] });
}

/** Follows the event stream while the console is open, and passes on news of jobs. Returns whether it is connected. */
export function useLiveUpdates(onNews: (job: Schema["Job"]) => void): boolean {
  const tell = useEffectEvent(onNews);
  const client = useQueryClient();
  const [connected, setConnected] = useState(true);
  useEffect(() => {
    let source: EventSource;
    let retry: ReturnType<typeof setTimeout>;
    function open() {
      source = new EventSource("/api/v1/events");
      source.onopen = () => {
        setConnected(true);
        // Events are not replayed, so everything on screen may be old. That also
        // goes for the first time: a job can end after the page has read it.
        void client.invalidateQueries();
      };
      source.onerror = () => {
        setConnected(false);
        // The browser reconnects by itself, except after an error answer.
        if (source.readyState === EventSource.CLOSED) retry = setTimeout(open, 5_000);
      };
      for (const name of ["job", "batch", "instance", "host", "import", "updates", "alert"]) {
        source.addEventListener(name, (e) => {
          const data: unknown = JSON.parse((e as MessageEvent<string>).data);
          applyEvent(client, name, data);
          if (name === "job") tell(data as Schema["Job"]);
        });
      }
    }
    open();
    return () => {
      clearTimeout(retry);
      source.close();
    };
  }, [client]);
  return connected;
}
