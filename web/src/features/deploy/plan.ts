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
};

export const emptyPlan: Plan = {
  templateId: "", name: "", memory: null, cpu: null, settings: {}, exposure: "proxy_only", accessChosen: false, port: 25565,
  proxyId: "", alias: "", landing: false, proxyRestart: false, eula: false, upgrade: false, forwarding: false,
};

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
    eula: t.kind === "proxy" ? false : plan.eula,
  };
}

/** Starts with a way in that works: through the only proxy, or directly if there is none. With several, the person has to choose. */
export function withAccess(plan: Plan, instances: Pick<Schema["Instance"], "id" | "kind">[] | undefined): Plan {
  if (plan.accessChosen || !instances) return plan;
  const proxies = instances.filter((i) => i.kind === "proxy");
  return { ...plan, exposure: proxies.length > 0 ? "proxy_only" : "direct", proxyId: proxies.length === 1 ? proxies[0]!.id : "" };
}

const namePattern = /^[a-z0-9][a-z0-9-]{0,38}[a-z0-9]$/;
export const nameProblem = (name: string, taken: string[]): string | null =>
  !name ? null : !namePattern.test(name) ? "Use 2 to 40 small letters, digits and dashes. It cannot start or end with a dash." : taken.includes(name) ? "Another server has this name." : null;

/** Stands for the answer that no template is used, and a world decides the version. */
export const ownId = "own";
/** The oldest version with Velocity's modern forwarding, and so the oldest that runs here. */
const oldest = "1.13";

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
