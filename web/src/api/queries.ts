import { queryOptions } from "@tanstack/react-query";
import { api, call, type Schema } from "./client";

const items = async <T,>(p: Promise<{ items: T[] }>) => (await p).items;
const at = (id: string) => ({ params: { path: { id } } });

/** Every read of the API. Keys start with the thing they show, so live updates can find them. */
export const queries = {
  session: () => queryOptions({ queryKey: ["session"], queryFn: () => call(api.GET("/auth/session")), retry: false, staleTime: Infinity }),
  setup: () => queryOptions({ queryKey: ["setup"], queryFn: () => call(api.GET("/setup")) }),

  hosts: () => queryOptions({ queryKey: ["hosts"], queryFn: () => items(call(api.GET("/hosts"))) }),
  host: (id: string) => queryOptions({ queryKey: ["host", id], queryFn: () => call(api.GET("/hosts/{id}", at(id))) }),

  instances: () => queryOptions({ queryKey: ["instances"], queryFn: () => items(call(api.GET("/instances"))) }),
  instance: (id: string) => queryOptions({ queryKey: ["instance", id], queryFn: () => call(api.GET("/instances/{id}", at(id))) }),
  proxy: (id: string) => queryOptions({ queryKey: ["instance", id, "proxy"], queryFn: () => call(api.GET("/instances/{id}/proxy", at(id))) }),

  volumes: () => queryOptions({ queryKey: ["volumes"], queryFn: () => items(call(api.GET("/volumes"))) }),

  job: (id: string) =>
    queryOptions({
      queryKey: ["job", id],
      queryFn: () => call(api.GET("/jobs/{id}", at(id))),
      // Live events normally bring the news. This covers a lost event.
      refetchInterval: (q) => (q.state.data && isDone(q.state.data) ? false : 5_000),
    }),
  recentJobs: (instanceId?: string) =>
    queryOptions({
      queryKey: ["jobs", instanceId ?? "all"],
      queryFn: () => items(call(api.GET("/jobs", { params: { query: { instance_id: instanceId, limit: 5 } } }))),
    }),
};

const done: Schema["JobState"][] = ["succeeded", "failed", "canceled", "skipped"];
export const isDone = (job: Schema["Job"]) => done.includes(job.state);
