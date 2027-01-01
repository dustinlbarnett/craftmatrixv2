import type { QueryClient } from "@tanstack/react-query";
import { useSyncExternalStore } from "react";
import { api, call, codeOf, messageOf, putFile } from "@/api";
import type { LocalFile } from "@/components";
import { count } from "@/lib/format";
import { holdOpen, transferNews } from "@/lib/transfers";
import { join, largestUpload } from "./paths";

export type Item = { path: string; file: File; replace: boolean; state: "waiting" | "sending" | "done" | "failed"; error: string | null };
export type Uploads = { items: Item[]; sent: number; active: boolean; problem: string | null };

const none: Uploads = { items: [], sent: 0, active: false, problem: null };
// Uploads go on while the person looks at other screens, so they do not belong to one.
const all = new Map<string, Uploads>();
const requests = new Map<string, AbortController>();
const listeners = new Set<() => void>();

function set(server: string, change: Partial<Uploads>) {
  all.set(server, { ...(all.get(server) ?? none), ...change });
  for (const l of listeners) l();
}
const setItem = (server: string, at: Item, change: Partial<Item>) => {
  const next = { ...at, ...change };
  set(server, { items: all.get(server)!.items.map((i) => (i === at ? next : i)) });
  return next;
};

export function useUploads(server: string): Uploads {
  return useSyncExternalStore((l) => { listeners.add(l); return () => listeners.delete(l); }, () => all.get(server) ?? none);
}

/** Adds files and sends them one after another. */
export function startUploads(client: QueryClient, server: string, files: { path: string; file: File; replace: boolean }[]) {
  const before = all.get(server) ?? none;
  // After a lost connection, files still wait. A file that is chosen again replaces its earlier entry.
  const again = new Set(files.map((f) => f.path));
  const open = before.active || before.items.some((i) => i.state === "waiting");
  const kept = open ? before.items.filter((i) => i.state !== "waiting" || !again.has(i.path)) : [];
  set(server, { items: [...kept, ...files.map((f) => ({ ...f, state: "waiting" as const, error: null }))], problem: null });
  if (!before.active) void run(client, server);
}

export function retryUploads(client: QueryClient, server: string) {
  const { items } = all.get(server) ?? none;
  set(server, { problem: null, items: items.map((i) => (i.state === "failed" ? { ...i, state: "waiting", error: null } : i)) });
  void run(client, server);
}

export function cancelUploads(server: string) {
  const request = requests.get(server);
  all.delete(server);
  for (const l of listeners) l();
  request?.abort();
}

/** Errors about one file. After any other, the next file would fail as well. */
const aboutOneFile = new Set(["name_taken", "file_not_allowed", "not_found", "invalid_request", "too_large"]);

async function run(client: QueryClient, server: string) {
  set(server, { active: true });
  holdOpen(all, true);
  for (;;) {
    const next = all.get(server)?.items.find((i) => i.state === "waiting");
    if (!next) break;
    const item = setItem(server, next, { state: "sending" });
    set(server, { sent: 0 });
    try {
      await put(server, item);
    } catch (error) {
      if (!all.get(server)?.items.includes(item)) break; // cancelled
      if (!aboutOneFile.has(codeOf(error) ?? "")) {
        setItem(server, item, { state: "waiting" });
        set(server, { problem: messageOf(error) });
        break;
      }
      setItem(server, item, { state: "failed", error: messageOf(error) });
      continue;
    }
    if (!all.get(server)?.items.includes(item)) break;
    setItem(server, item, { state: "done" });
  }
  if (all.has(server)) set(server, { active: false });
  holdOpen(all, [...all.values()].some((u) => u.active));
  tellEnd(server);
  void client.invalidateQueries({ queryKey: ["instance", server, "files"] });
}

/** Says on other pages how it went. */
function tellEnd(server: string) {
  const end = all.get(server);
  if (!end) return; // cancelled
  const failed = end.items.filter((i) => i.state === "failed").length;
  const page = `/servers/${server}/files`;
  if (end.problem) transferNews({ tone: "bad", text: `The upload stopped. ${end.problem}`, page, link: "Open files" });
  else if (failed > 0) transferNews({ tone: "bad", text: `${count(failed, "file")} could not be uploaded.`, page, link: "Open files" });
  else transferNews({ tone: "good", text: `Uploaded ${count(end.items.length, "file")}.`, page, link: "Open files" });
}

async function put(server: string, item: Item): Promise<void> {
  const stop = new AbortController();
  requests.set(server, stop);
  await putFile("/instances/{id}/files/content", item.file, {
    path: { id: server }, query: { path: item.path, ...(item.replace && { replace: "true" }) }, signal: stop.signal,
    onProgress: (sent) => { if (all.get(server)?.items.includes(item)) set(server, { sent }); },
  });
}

export type Plan = {
  /** Files with a free name. */
  fresh: LocalFile[];
  /** Files that would replace one. */
  taken: LocalFile[];
  /** Files that cannot go there, and why. */
  refused: { path: string; why: string }[];
};

/** Compares files with what is in a folder, and in the folders below it that they go to. */
export async function plan(server: string, folder: string, files: LocalFile[]): Promise<Plan> {
  const out: Plan = { fresh: [], taken: [], refused: [] };
  async function compare(at: string, inside: { rest: string[]; file: LocalFile }[]) {
    const { items } = await call(api.GET("/instances/{id}/files", { params: { path: { id: server }, query: at ? { path: at } : {} } }));
    const there = new Map(items.map((i) => [i.name, i]));
    const deeper = new Map<string, typeof inside>();
    for (const { rest, file } of inside) {
      const [name = "", ...below] = rest;
      const entry = there.get(name);
      const target = { path: join(folder, file.path), file: file.file };
      const refuse = (why: string) => out.refused.push({ path: target.path, why });
      if (file.file.size > largestUpload) refuse("larger than 4 GB");
      else if (!entry) out.fresh.push(target);
      else if (below.length > 0) {
        if (entry.type === "folder") deeper.set(name, [...(deeper.get(name) ?? []), { rest: below, file }]);
        else refuse(`${name} is not a folder on the server`);
      } else if (entry.type !== "file") refuse("a folder on the server has this name");
      else if (entry.access !== "full") refuse("managed by the console");
      else out.taken.push(target);
    }
    for (const [name, list] of deeper) await compare(join(at, name), list);
  }
  await compare(folder, files.map((file) => ({ rest: file.path.split("/"), file })));
  return out;
}
