import type { Schema } from "@/api";

type Instance = Schema["Instance"];

/** Puts each server right after its proxy. Proxies come first, then servers without one here. */
export function byProxy(instances: Instance[]): { instance: Instance; nested: boolean }[] {
  const sorted = [...instances].sort((a, b) => a.name.localeCompare(b.name));
  const proxies = sorted.filter((i) => i.kind === "proxy");
  const shown = new Set(proxies.map((p) => p.id));
  const alone = sorted.filter((i) => i.kind === "server" && !(i.proxy_id && shown.has(i.proxy_id)));
  return [
    ...proxies.flatMap((p) => [
      { instance: p, nested: false },
      ...sorted.filter((i) => i.proxy_id === p.id).map((instance) => ({ instance, nested: true })),
    ]),
    ...alone.map((instance) => ({ instance, nested: false })),
  ];
}
