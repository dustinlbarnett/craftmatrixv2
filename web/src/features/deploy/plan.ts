import type { Schema } from "@/api/client";
import { tidy } from "@/lib/settings";
import { compareVersions, isRelease } from "@/lib/version";

/** What a person fills in to create a server, for a new one and for an import. */
export type Plan = {
  templateId: string;
  name: string;
  memory: number | null;
  cpu: number | null;
  settings: Schema["InstanceSettings"];
  exposure: Schema["Exposure"];
  /** The person picked how players get in. Until then it follows from the proxies there are. */
  accessChosen: boolean;
  port: number | null;
  proxyId: string;
  alias: string;
  landing: boolean;
  proxyRestart: boolean;
  eula: boolean;
  upgrade: boolean;
  forwarding: boolean;
  /** Set if the server gets a proxy of its own, for players of both editions. */
  both: Both | null;
};

/** The proxy that comes with a server for Java and Bedrock. */
export type Both = {
  templateId: string;
  /** Null follows the name of the server. */
  proxyName: string | null;
  proxyMemory: number;
  bedrockPort: number | null;
  /** Where Bedrock players connect to. Null follows the host. */
  address: string | null;
  lan: boolean;
  consoles: boolean;
};

export const emptyPlan: Plan = {
  templateId: "", name: "", memory: null, cpu: null, settings: {}, exposure: "proxy_only", accessChosen: false, port: 25565,
  proxyId: "", alias: "", landing: false, proxyRestart: false, eula: false, upgrade: false, forwarding: false, both: null,
};

/** The oldest version with Velocity's modern forwarding, and so the oldest that runs here. */
const oldest = "1.13";

const usualPort = (software: Schema["Software"]) => (software === "bedrock" ? 19132 : 25565);

/** Whether players always reach it on a port of its own. */
export const standsAlone = (t: Pick<Schema["Template"], "kind" | "software">) => t.kind === "proxy" || t.software === "bedrock";

/** Fills a plan with what a template says. */
export function withTemplate(plan: Plan, t: Schema["Template"]): Plan {
  return {
    ...plan, templateId: t.id, memory: t.memory_mb, cpu: t.cpu_limit, settings: { ...t.settings },
    exposure: standsAlone(t) ? "direct" : plan.exposure, proxyId: standsAlone(t) ? "" : plan.proxyId,
    // A port that the person typed stays.
    port: plan.port === usualPort(t.software === "bedrock" ? "paper" : "bedrock") ? usualPort(t.software) : plan.port,
    eula: t.kind === "proxy" ? false : plan.eula, both: null,
  };
}

/** Stands for a server with its own proxy, among the templates. */
export const bothId = "both";
/** What Geyser needs. The API gives a proxy with a smaller template this much. */
const geyserMemory = 768;

/** The templates that Java and Bedrock is made of, with the best server first, or null if one is missing. */
export function forBoth(templates: Schema["Template"][]): { servers: Schema["Template"][]; proxy: Schema["Template"] } | null {
  const proxy = templates.find((t) => t.kind === "proxy");
  const servers = templates.filter((t) => t.kind === "server" && t.software !== "bedrock" && t.minecraft_version !== null && compareVersions(t.minecraft_version, oldest) >= 0)
    .sort((a, b) => Number(b.software === "paper") - Number(a.software === "paper") || compareVersions(b.minecraft_version!, a.minecraft_version!));
  return proxy && servers.length > 0 ? { servers, proxy } : null;
}

/** Fills a plan with a server and a proxy in front of it. */
export function withBoth(plan: Plan, server: Schema["Template"], proxy: Schema["Template"]): Plan {
  return {
    ...withTemplate(plan, server), exposure: "proxy_only", proxyId: "",
    both: plan.both ?? { templateId: proxy.id, proxyName: null, proxyMemory: Math.max(geyserMemory, proxy.memory_mb), bedrockPort: usualPort("bedrock"), address: null, lan: true, consoles: false },
  };
}

export const proxyNameOf = (plan: Plan): string => plan.both?.proxyName ?? (plan.name && `${plan.name.slice(0, 34)}-proxy`);

/** A host fits if it fits both checks. */
export function togetherFits(a: Schema["PlacementResultList"], b: Schema["PlacementResultList"]): Schema["PlacementResultList"] {
  return {
    items: a.items.map((x) => {
      const other = b.items.find((y) => y.host_id === x.host_id);
      const problems = [...new Set([...x.problems, ...(other?.problems ?? [])])];
      return { ...x, problems, fits: problems.length === 0 };
    }),
  };
}

/** What the request says about the new proxy. */
export function newProxy(plan: Plan, both: Both, address: string): Schema["NewProxy"] {
  return {
    name: proxyNameOf(plan), template_id: both.templateId, host_port: plan.port!, lan_visible: both.lan,
    bedrock: { address: address.trim(), port: both.bedrockPort!, console_players: both.consoles },
  };
}

/** Starts with a way in that works: through the only proxy, or directly if there is none. With several, the person has to choose. */
export function withAccess(plan: Plan, instances: Pick<Schema["Instance"], "id" | "kind">[] | undefined): Plan {
  if (plan.accessChosen || plan.both || !instances) return plan;
  const proxies = instances.filter((i) => i.kind === "proxy");
  return { ...plan, exposure: proxies.length > 0 ? "proxy_only" : "direct", proxyId: proxies.length === 1 ? proxies[0]!.id : "" };
}

const namePattern = /^[a-z0-9][a-z0-9-]{0,38}[a-z0-9]$/;
export const nameProblem = (name: string, taken: string[]): string | null =>
  !name ? null : !namePattern.test(name) ? "Use 2 to 40 small letters, digits and dashes. It cannot start or end with a dash." : taken.includes(name) ? "Another server has this name." : null;

/** Stands for the answer that no template is used, and a world decides the version. */
export const ownId = "own";
/** What a new server for a world is like without a template, or null if its version cannot run here. */
export function ownTemplate(world: string | null | undefined): Schema["Template"] | null {
  if (!isRelease(world) || compareVersions(world, oldest) < 0) return null;
  return { id: ownId, name: `Paper ${world}`, kind: "server", software: "paper", minecraft_version: world, memory_mb: 4096, cpu_limit: null, settings: {} } as Schema["Template"];
}

/** The parts of a request that deploying and importing share. */
export function toRequest(plan: Plan, t: Schema["Template"]) {
  return { ...toServer(plan, t), template_id: t.id, accept_world_upgrade: plan.upgrade };
}

/** The same without a template, for a modpack. */
export function toServer(plan: Plan, t: Pick<Schema["Template"], "kind" | "memory_mb">) {
  const joins = t.kind === "server" && plan.exposure === "proxy_only" && plan.proxyId;
  return {
    name: plan.name,
    exposure: plan.exposure,
    host_port: plan.exposure === "direct" ? plan.port : null,
    memory_mb: plan.memory ?? t.memory_mb,
    cpu_limit: plan.cpu,
    settings: tidy(plan.settings),
    eula_accepted: t.kind === "server" && plan.eula,
    ...(joins ? { proxy: { proxy_id: plan.proxyId, alias: plan.alias.trim() || plan.name, landing: plan.landing, confirm_restarts: true as const } } : {}),
  };
}

export const playerNames = (text: string): string[] => [...new Set(text.split(/[\s,]+/).filter(Boolean))];
export const badNames = (names: string[]): string[] => names.filter((n) => !/^[A-Za-z0-9_]{3,16}$/.test(n));

/** Gamertags can have spaces, so only commas and line breaks separate them. */
export const gamertags = (text: string): string[] => [...new Set(text.split(/[,\n]+/).map((n) => n.trim()).filter(Boolean))];
export const badGamertags = (names: string[]): string[] => names.filter((n) => !/^[\p{L}\p{N}\p{M}_# -]{1,20}$/u.test(n));
