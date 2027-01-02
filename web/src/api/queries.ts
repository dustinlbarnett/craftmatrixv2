import { keepPreviousData, queryOptions } from "@tanstack/react-query";
import { api, call, type Schema } from "./client";

const items = async <T,>(p: Promise<{ items: T[] }>) => (await p).items;
const at = (id: string) => ({ params: { path: { id } } });

/** Every read of the API. Keys start with the thing they show, so live updates can find them. */
export const queries = {
  session: () => queryOptions({ queryKey: ["session"], queryFn: () => call(api.GET("/auth/session")), staleTime: Infinity }),
  setup: () => queryOptions({ queryKey: ["setup"], queryFn: () => call(api.GET("/setup")) }),

  hosts: () => queryOptions({ queryKey: ["hosts"], queryFn: () => items(call(api.GET("/hosts"))) }),
  host: (id: string) => queryOptions({ queryKey: ["host", id], queryFn: () => call(api.GET("/hosts/{id}", at(id))) }),

  instances: () => queryOptions({ queryKey: ["instances"], queryFn: () => items(call(api.GET("/instances"))) }),
  instance: (id: string) => queryOptions({ queryKey: ["instance", id], queryFn: () => call(api.GET("/instances/{id}", at(id))) }),
  proxy: (id: string) => queryOptions({ queryKey: ["instance", id, "proxy"], queryFn: () => call(api.GET("/instances/{id}/proxy", at(id))) }),
  lobby: (id: string) => queryOptions({ queryKey: ["instance", id, "lobby"], queryFn: () => call(api.GET("/instances/{id}/lobby", at(id))) }),

  protection: (id: string) => queryOptions({ queryKey: ["instance", id, "protection"], queryFn: () => call(api.GET("/instances/{id}/protection", at(id))) }),
  map: (id: string) => queryOptions({ queryKey: ["instance", id, "map"], queryFn: () => call(api.GET("/instances/{id}/map", at(id))) }),
  settings: (id: string) => queryOptions({ queryKey: ["instance", id, "settings"], queryFn: () => call(api.GET("/instances/{id}/settings", at(id))) }),
  players: (id: string) => queryOptions({ queryKey: ["instance", id, "players"], queryFn: () => call(api.GET("/instances/{id}/players", at(id))) }),
  /** Each read leaves lines in the log of the server, so it is not read often. A changed number means other names. */
  onlinePlayers: (id: string, online?: number) =>
    queryOptions({
      queryKey: ["instance", id, "online", online],
      queryFn: () => call(api.GET("/instances/{id}/online-players", at(id))),
      placeholderData: keepPreviousData,
      refetchInterval: 60_000,
      retry: false,
    }),
  sharedPlayers: () =>
    queryOptions({
      queryKey: ["shared-players"],
      queryFn: () => call(api.GET("/shared-players")),
      // A server can be up to date without a job to tell about it.
      refetchInterval: (q) => (q.state.data?.servers.some((s) => s.state === "waiting" && s.running) ? 3_000 : false),
    }),
  plugins: (id: string) => queryOptions({ queryKey: ["instance", id, "plugins"], queryFn: () => call(api.GET("/instances/{id}/plugins", at(id))) }),
  addons: (id: string) => queryOptions({ queryKey: ["instance", id, "addons"], queryFn: () => call(api.GET("/instances/{id}/addons", at(id))) }),
  dataPacks: (id: string) => queryOptions({ queryKey: ["instance", id, "data-packs"], queryFn: () => call(api.GET("/instances/{id}/data-packs", at(id))) }),
  resourcePack: (id: string) => queryOptions({ queryKey: ["instance", id, "resource-pack"], queryFn: () => call(api.GET("/instances/{id}/resource-pack", at(id))) }),
  pluginSources: () => queryOptions({ queryKey: ["plugin-sources"], queryFn: () => items(call(api.GET("/plugin-sources"))) }),
  /** They come with the platform, so they stay the same. */
  projectCategories: (kind: Schema["ContentKind"]) =>
    queryOptions({ queryKey: ["project-categories", kind], queryFn: () => items(call(api.GET("/project-categories", { params: { query: { kind } } }))), staleTime: Infinity }),
  /** Changed by live events. */
  updates: () => queryOptions({ queryKey: ["updates"], queryFn: () => call(api.GET("/updates")) }),
  /** Texts of settings files that were saved for the next restart. Read from the host. */
  waitingFiles: (id: string) =>
    queryOptions({
      queryKey: ["instance", id, "files", "waiting"],
      queryFn: async () => (await items(call(api.GET("/instances/{id}/config-files", at(id))))).filter((f) => f.versions.includes("waiting")).map((f) => f.path),
      retry: false,
    }),
  versions: (id: string) => queryOptions({ queryKey: ["instance", id, "versions"], queryFn: () => items(call(api.GET("/instances/{id}/versions", at(id)))) }),
  versionCheck: (id: string, version: string) =>
    queryOptions({
      queryKey: ["instance", id, "version-check", version],
      queryFn: () => call(api.GET("/instances/{id}/version-check", { params: { path: { id }, query: { minecraft_version: version } } })),
    }),
  /** History that ends now. */
  metrics: (of: "hosts" | "instances", id: string, seconds: number) =>
    queryOptions({
      queryKey: ["metrics", of, id, seconds],
      queryFn: async () => {
        const to = Date.now();
        const from = to - seconds * 1000;
        const options = { params: { path: { id }, query: { from: new Date(from).toISOString(), to: new Date(to).toISOString(), max_points: 300 } } };
        const series = await call(of === "hosts" ? api.GET("/hosts/{id}/metrics", options) : api.GET("/instances/{id}/metrics", options));
        return { from, to, series };
      },
      refetchInterval: 60_000,
    }),

  templates: () => queryOptions({ queryKey: ["templates"], queryFn: () => items(call(api.GET("/templates"))) }),
  images: () => queryOptions({ queryKey: ["images"], queryFn: () => items(call(api.GET("/images"))) }),
  groups: () => queryOptions({ queryKey: ["groups"], queryFn: () => items(call(api.GET("/groups"))) }),
  schedules: () => queryOptions({ queryKey: ["schedules"], queryFn: () => items(call(api.GET("/schedules"))) }),
  users: () => queryOptions({ queryKey: ["users"], queryFn: () => items(call(api.GET("/users"))) }),
  /** The newest lines of a log with one of these texts. */
  logSearch: (id: string, texts: string[]) =>
    queryOptions({
      queryKey: ["log", id, "search", texts],
      queryFn: async () => (await Promise.all(texts.map((q) => call(api.GET("/log-sets/{id}/lines", { params: { path: { id }, query: { q, limit: 20 } } }))))).flatMap((p) => p.items),
    }),
  logSets: () => queryOptions({ queryKey: ["log-sets"], queryFn: () => items(call(api.GET("/log-sets"))) }),
  retention: () => queryOptions({ queryKey: ["retention"], queryFn: () => call(api.GET("/retention")) }),
  wireguard: () => queryOptions({ queryKey: ["wireguard"], queryFn: () => call(api.GET("/wireguard-settings")) }),
  imports: () => queryOptions({ queryKey: ["imports"], queryFn: () => items(call(api.GET("/imports"))) }),
  import: (id: string) => queryOptions({ queryKey: ["import", id], queryFn: () => call(api.GET("/imports/{id}", at(id))) }),
  batch: (id: string) =>
    queryOptions({
      queryKey: ["batch", id],
      queryFn: () => call(api.GET("/batches/{id}", at(id))),
      refetchInterval: (q) => (q.state.data && q.state.data.state !== "running" && q.state.data.rollback !== "running" ? false : 5_000),
    }),

  alerts: () => queryOptions({ queryKey: ["alerts"], queryFn: () => items(call(api.GET("/alerts"))) }),
  alertChannels: () => queryOptions({ queryKey: ["alert-channels"], queryFn: () => call(api.GET("/alert-channels")) }),
  alertSettings: () => queryOptions({ queryKey: ["alert-settings"], queryFn: () => call(api.GET("/alert-settings")) }),

  backups: () =>
    queryOptions({
      queryKey: ["backups"],
      queryFn: () => items(call(api.GET("/backups"))),
      // Files are deleted, and copies finished, without a job to tell about it.
      refetchInterval: (q) => (q.state.data?.some((b) => b.state !== "ready" || (b.copy && !["ready", "failed"].includes(b.copy.state))) ? 10_000 : false),
    }),
  backupStorage: () => queryOptions({ queryKey: ["backup-storage"], queryFn: () => items(call(api.GET("/backup-storage"))) }),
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
      queryFn: () => items(call(api.GET("/jobs", { params: { query: { instance_id: instanceId, limit: 20 } } }))),
    }),
  /** Tells which servers may have a failure to show, in one request for all of them. */
  failedJobs: () => queryOptions({ queryKey: ["failed-jobs"], queryFn: () => items(call(api.GET("/jobs", { params: { query: { state: "failed", limit: 50 } } }))) }),
};

const done: Schema["JobState"][] = ["succeeded", "failed", "canceled", "skipped"];
export const isDone = (job: Schema["Job"]) => done.includes(job.state);
