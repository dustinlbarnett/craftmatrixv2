import { describe, expect, test } from "vitest";
import type { Schema } from "@/api/client";
import { emptyPlan, forBoth, newProxy, proxyNameOf, togetherFits, withAccess, withBoth, withTemplate } from "./plan";

const template = (id: string, software: Schema["Software"], version: string | null, memory = 1024) =>
  ({ id, software, minecraft_version: version, kind: software === "velocity" ? "proxy" : "server", memory_mb: memory, cpu_limit: null, settings: {} }) as Schema["Template"];
const paper = template("paper", "paper", "1.21.4");
const velocity = template("proxy", "velocity", null, 512);

describe("a server for Java and Bedrock", () => {
  test("starts with the newest Paper", () => {
    const list = [template("fabric", "fabric", "26.1"), template("bedrock", "bedrock", null), paper, template("new", "paper", "26.1"), template("old", "paper", "1.12.2"), velocity];
    expect(forBoth(list)?.servers.map((t) => t.id)).toEqual(["new", "paper", "fabric"]);
    expect(forBoth([paper])).toBeNull();
    expect(forBoth([velocity, template("bedrock", "bedrock", null)])).toBeNull();
  });
  test("brings a proxy with room for Geyser", () => {
    const plan = withBoth({ ...emptyPlan, name: "island", port: 19132 }, paper, velocity);
    expect(plan).toMatchObject({ templateId: "paper", exposure: "proxy_only", port: 25565, both: { proxyMemory: 768 } });
    expect(newProxy(plan, plan.both!, " 192.168.1.20 ")).toEqual({
      name: "island-proxy", template_id: "proxy", host_port: 25565, lan_visible: true, bedrock: { address: "192.168.1.20", port: 19132, console_players: false },
    });
    // It does not go behind a proxy that is there already, until another template is chosen.
    const others = [{ id: "main", kind: "proxy" as const }];
    expect(withAccess(plan, others)).toBe(plan);
    expect(withAccess(withTemplate(plan, paper), others)).toMatchObject({ both: null, proxyId: "main" });
    expect(proxyNameOf({ ...plan, name: "a".repeat(40) })).toHaveLength(40);
  });
  test("needs room and both ports on one host", () => {
    const at = (...problems: ("port_used" | "not_enough_memory")[]) => ({ items: [{ host_id: "a", fits: problems.length === 0, problems }] });
    expect(togetherFits(at(), at()).items[0]!.fits).toBe(true);
    expect(togetherFits(at("not_enough_memory", "port_used"), at("port_used")).items[0]).toEqual({ host_id: "a", fits: false, problems: ["not_enough_memory", "port_used"] });
  });
});
