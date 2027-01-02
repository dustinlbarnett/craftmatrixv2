import { useQuery } from "@tanstack/react-query";
import { queries, type Schema } from "@/api";
import { useMay } from "@/app/session";
import { changesBetween } from "@/lib/settings";
import { count } from "@/lib/format";
import { show } from "../files/paths";
import { stagedChanges } from "../plugins/staged";
import { runsMods } from "../words";

type Instance = Schema["Instance"];
export type WaitingChange = { key: string; title: string; note: string; to: string };

/** Everything that was saved for the next restart of a server. What cannot be read is left out. */
export function useWaiting(i: Instance): WaitingChange[] {
  const admin = useMay("admin", i.id);
  const there = i.state !== "removed";
  const settings = useQuery({ ...queries.settings(i.id), enabled: admin && there }).data;
  const bedrock = i.software === "bedrock";
  const plugins = useQuery({ ...queries.plugins(i.id), enabled: there && !bedrock }).data;
  const addons = useQuery({ ...queries.addons(i.id), enabled: there && bedrock, retry: false }).data;
  const pack = useQuery({ ...queries.resourcePack(i.id), enabled: there && i.kind === "server" && !bedrock }).data;
  const files = useQuery({ ...queries.waitingFiles(i.id), enabled: admin && there }).data ?? [];
  const proxy = useQuery({ ...queries.proxy(i.id), enabled: there && i.kind === "proxy" }).data;
  const tab = (name: string) => `/servers/${i.id}/${name}`;
  const word = runsMods(i) ? "Mods" : "Plugins";
  const next = pack?.waiting?.state === "pending" ? pack.waiting.pack : undefined;
  return [
    ...(settings?.waiting?.state === "pending"
      ? [{ key: "settings", title: "Settings", note: changesBetween(settings.active.config, settings.waiting.config).map((c) => `${c.name}: ${c.from} to ${c.to}`).join(". "), to: tab("settings") }] : []),
    ...(plugins?.staged?.state === "staged" ? [{ key: "plugins", title: word, note: stagedChanges(plugins).join(". "), to: tab("plugins") }] : []),
    ...(addons?.restart_needed ? [{ key: "addons", title: "Add-ons", note: "Added, removed or switched since the last start", to: tab("addons") }] : []),
    ...(next !== undefined ? [{ key: "pack", title: "Resource pack", note: next ? next.name : "No longer offered", to: tab("packs?view=resource-pack") }] : []),
    ...(files.length > 0 ? [{ key: "files", title: count(files.length, "file"), note: files.join(", "), to: files.length === 1 ? tab(`files${show({ file: files[0]! })}`) : tab("files") }] : []),
    ...(proxy && proxy.applied_revision < proxy.revision ? [{ key: "proxy", title: "Servers", note: "The list of servers changed", to: tab("proxy") }] : []),
  ];
}
