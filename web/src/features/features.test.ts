import { describe, expect, test } from "vitest";
import type { Schema } from "@/api/client";
import { fromAddress, toAddress } from "./backups/providers";
import { compare, restoreTargets } from "./backups/targets";
import { fileProblem, firstFile, namesOf, needBeta, versionLabel as addonLabel } from "./addons/addons";
import { badGamertags, badNames, emptyPlan, gamertags, nameProblem, ownTemplate, playerNames, toRequest, withAccess, withTemplate } from "./deploy/plan";
import { narrowed, serversFor, type Kind } from "./browse/sections";
import { addonRows, pluginRows, resourcePackRows } from "./customizations/rows";
import { openFailure } from "./jobs/failures";
import { consoleLines } from "./logs/lines";
import { byChange, changeText, firstVersion, isOn, modsRequest, needsFile, noChoices, packProblem, versionLabel, type Mod } from "./modpacks/choices";
import { hostOf, isPrivateAddress, largestPack, packName } from "./packs/files";
import { adding, together } from "./players/lists";
import { playersMark } from "./plugins/players";
import { planInstall } from "./plugins/resolve";
import { differs, freeAlias, leaving, toAssignment, toDraft } from "./proxies/draft";
import { byProxy, matching } from "./servers/tree";
import { above, needed, same, serversIn } from "./users/access";
import { mayAnywhere, mayOn } from "@/app/session";
import { changesFor, firstChoice, type Fit } from "./updates/plan";

const template = { id: "t", name: "Paper", kind: "server", software: "paper", minecraft_version: "1.21.4", memory_mb: 4096, cpu_limit: null, settings: { max_players: 20 } } as Schema["Template"];

describe("player lists", () => {
  test("names on the list for all servers count once, however they are written", () => {
    expect(together([{ name: "griefer", reason: "old" }, { name: "Local" }], [{ name: "Griefer", reason: "tnt" }, { name: "Later" }])).toEqual([
      { name: "Griefer", reason: "tnt", shared: true, here: true }, { name: "Later", reason: undefined, shared: true, here: false }, { name: "Local", shared: false, here: true },
    ]);
  });
  test("only a ban has a reason, and never one that is too long", () => {
    expect(adding("whitelist", [{ name: "Alex", reason: "x" }])).toEqual([{ action: "whitelist_add", name: "Alex" }]);
    expect(adding("bans", [{ name: "Alex", reason: "x".repeat(200) }, { name: "Steve", reason: null }])).toEqual([{ action: "ban", name: "Alex", reason: "x".repeat(100) }, { action: "ban", name: "Steve" }]);
  });
});

describe("deploy plan", () => {
  test("starts from the template and asks for the proxy only when one is chosen", () => {
    const plan = { ...withTemplate(emptyPlan, template), name: "creative", eula: true };
    expect(toRequest(plan, template)).toMatchObject({ name: "creative", memory_mb: 4096, exposure: "proxy_only", host_port: null, eula_accepted: true });
    expect(toRequest(plan, template)).not.toHaveProperty("proxy");
    expect(toRequest({ ...plan, proxyId: "p", landing: true }, template).proxy).toEqual({ proxy_id: "p", alias: "creative", landing: true, confirm_restarts: true });
    expect(toRequest({ ...plan, proxyId: "p", exposure: "direct" }, template)).not.toHaveProperty("proxy");
  });
  test("a proxy always gets a public port and needs no EULA", () => {
    const plan = withTemplate({ ...emptyPlan, eula: true, proxyId: "p" }, { ...template, kind: "proxy" });
    expect(plan).toMatchObject({ exposure: "direct", proxyId: "", eula: false });
  });
  test("starts with a way in that works, until the person picks one", () => {
    const [server, one, two] = [{ id: "s", kind: "server" }, { id: "p", kind: "proxy" }, { id: "q", kind: "proxy" }] as const;
    expect(withAccess(emptyPlan, [server])).toMatchObject({ exposure: "direct", proxyId: "" });
    expect(withAccess(emptyPlan, [server, one])).toMatchObject({ exposure: "proxy_only", proxyId: "p" });
    expect(withAccess(emptyPlan, [one, two])).toMatchObject({ exposure: "proxy_only", proxyId: "" });
    const chosen = { ...emptyPlan, accessChosen: true };
    expect(withAccess(chosen, [one])).toBe(chosen);
  });
  test("checks names", () => {
    expect(nameProblem("survival", ["survival"])).toMatch(/Another/);
    for (const bad of ["A", "Survival", "-x", "x-"]) expect(nameProblem(bad, [])).toMatch(/small letters/);
    expect(nameProblem("survival-2", ["survival"])).toBeNull();
    expect(playerNames("Steve, Alex\nSteve")).toEqual(["Steve", "Alex"]);
    expect(badNames(["Steve", "a;b", "ab"])).toEqual(["a;b", "ab"]);
    expect(gamertags("Two Words, Steve\nSteve,")).toEqual(["Two Words", "Steve"]);
    expect(badGamertags(["Two Words", "Zoë", "a;b", "x".repeat(21)])).toEqual(["a;b", "x".repeat(21)]);
  });
  test("gives a Bedrock server its own way in", () => {
    const template = (software: string) => ({ id: software, kind: "server", software, memory_mb: 2048, settings: {} }) as unknown as Schema["Template"];
    const behind = { ...emptyPlan, proxyId: "p" };
    expect(withTemplate(behind, template("bedrock"))).toMatchObject({ exposure: "direct", proxyId: "", port: 19132 });
    expect(withTemplate(withTemplate(behind, template("bedrock")), template("paper"))).toMatchObject({ port: 25565 });
    expect(withTemplate({ ...behind, port: 20000 }, template("bedrock"))).toMatchObject({ port: 20000 });
  });
});

describe("browsing", () => {
  const all = [["a", "paper"], ["b", "velocity"], ["c", "forge"], ["d", "bedrock"], ["e", "paper", "removed"]].map(([id, software, state = "running"]) => ({ id, software, state }) as Schema["Instance"]);
  test("offers the servers that can use something", () => {
    const ids = (kind: Kind) => serversFor(kind, all).map((s) => s.id).join("");
    expect([ids("plugin"), ids("mod"), ids("data_pack"), ids("resource_pack")]).toEqual(["ab", "c", "ac", "ac"]);
  });
  test("narrows down to a server, its software or nothing", () => {
    expect(narrowed("b", "plugin", all)).toEqual({ software: "velocity", server: all[1] });
    expect(narrowed("fabric", "mod", all)).toEqual({ software: "fabric" });
    expect(narrowed("gone", "plugin", all)).toEqual({ software: "" });
  });
});

describe("add-ons", () => {
  test("checks a file before it is sent", () => {
    expect(fileProblem({ name: "a.MCPACK", size: 1 })).toBeNull();
    const file = { name: "A", channel: "release" as const, manual_url: null, problem: null, minecraft_versions: ["26.70"] };
    expect(firstFile([{ ...file, problem: "too_large" }, { ...file, manual_url: "x" }, { ...file, channel: "beta" }])?.channel).toBe("beta");
    expect(firstFile([{ ...file, problem: "too_large" }])).toBeUndefined();
    expect(addonLabel({ ...file, channel: "beta", problem: "not_an_addon" })).toBe("A, Minecraft 26.70, beta (not an add-on file)");
    expect(fileProblem({ name: "a.jar", size: 1 })).toMatch(/Choose/);
    expect(fileProblem({ name: "a.zip", size: 1024 ** 3 })).toBeNull();
    expect(fileProblem({ name: "a.zip", size: 1024 ** 3 + 1 })).toMatch(/over 1 GB/);
  });
  test("names what needs the experiment", () => {
    const addon = (name: string, enabled: boolean, needs_beta_apis: boolean) => ({ name, enabled, needs_beta_apis }) as Schema["Addon"];
    expect(needBeta({ items: [addon("a", true, true), addon("b", false, true), addon("c", true, false)] }).map((a) => a.name)).toEqual(["a"]);
    expect(namesOf([{ name: "a" }, { name: "b" }, { name: "c" }])).toBe("a, b and c");
  });
});

describe("failures of a server", () => {
  const job = (type: string, state: string) => ({ id: `${type} ${state}`, type, state }) as Schema["Job"];
  const open = (...jobs: Schema["Job"][]) => openFailure(jobs, new Set())?.type;
  test("stay after work that runs by itself", () => {
    expect(open(job("manage_players", "succeeded"), job("backup", "succeeded"), job("restart", "failed"))).toBe("restart");
  });
  test("end when the server was changed or started since, or the same worked", () => {
    expect(open(job("start", "succeeded"), job("restart", "failed"))).toBeUndefined();
    expect(open(job("backup", "succeeded"), job("backup", "failed"))).toBeUndefined();
    expect(open(job("restart", "succeeded"), job("backup", "failed"))).toBe("backup");
  });
  test("can be dismissed, which does not bring back an older one", () => {
    expect(openFailure([job("stop", "failed"), job("restart", "failed")], new Set(["stop failed"]))).toBeNull();
  });
});

describe("modpack", () => {
  const mod = (id: string, install = true, manual: string | null = null) => ({ source: "modrinth", project_id: id, name: id, file_name: `${id}.jar`, install, manual_url: manual }) as Mod;
  const version = (id: string, more = {}) => ({ version_id: id, name: id, channel: "release", loader: "Fabric", minecraft_version: "1.21.1", problem: null, ...more }) as Schema["ModpackVersion"];

  test("asks only for what differs from the pack", () => {
    const mods = [mod("a"), mod("b"), mod("game", false), mod("shader", false), mod("hand", true, "https://x"), mod("other", true, "https://x")];
    expect(modsRequest(mods, noChoices)).toEqual({ leave_out: [], add: [], uploads: [] });
    const choices = { on: { "modrinth b": false, "modrinth game": true, "modrinth other": false, "modrinth a": true }, files: { "modrinth hand": "f1", "modrinth other": "f2" } };
    const ref = (project_id: string) => ({ source: "modrinth", project_id });
    expect(modsRequest(mods, choices)).toEqual({ leave_out: [ref("b"), ref("other")], add: [ref("game")], uploads: [{ mod: ref("hand"), file_name: "hand.jar", sha256: "f1" }] });
    expect(mods.filter((m) => needsFile(m, noChoices)).map((m) => m.name)).toEqual(["hand", "other"]);
    expect(mods.filter((m) => needsFile(m, choices))).toEqual([]);
    expect(isOn(mods[2]!, noChoices)).toBe(false);
  });
  test("tells what an update changes", () => {
    const of = (id: string, change: Mod["change"], install = true) => ({ ...mod(id, install), change });
    const mods = [of("a", "same"), of("b", "same"), of("c", "new"), of("d", "updated"), of("game", "new", false)];
    expect(changeText(mods, noChoices)).toBe("1 mod gets another version, 1 mod is new and 2 mods stay the same.");
    expect(changeText(mods, { on: { "modrinth d": false, "modrinth c": false }, files: {} })).toBe("2 mods stay the same.");
    expect(changeText([], noChoices)).toBe("The server gets no mods.");
    expect(byChange(mods).map((m) => m.name)).toEqual(["d", "c", "game", "a", "b"]);
  });
  test("starts with the newest finished version that can run here", () => {
    const list = [version("4", { problem: "loader", loader: "Quilt" }), version("3", { channel: "beta" }), version("2")];
    expect(firstVersion(list)?.version_id).toBe("2");
    expect(firstVersion(list.slice(0, 2))?.version_id).toBe("3");
    expect(firstVersion(list.slice(0, 1))).toBeUndefined();
    expect(list.map(versionLabel)).toEqual(["4 for Quilt 1.21.1 (cannot run here)", "3 for Fabric 1.21.1 (beta)", "2 for Fabric 1.21.1"]);
  });

  test("refuses files that cannot be a server pack before the upload", () => {
    expect(packProblem({ name: "Server-Files-1.2.ZIP", size: 5 })).toBeNull();
    expect(packProblem({ name: "Pack.mrpack", size: 5 })).toContain(".zip");
    expect(packProblem({ name: "a.zip", size: 0 })).toContain("empty");
    expect(packProblem({ name: "a.zip", size: 2 * 1024 ** 3 + 1 })).toContain("2 GB");
  });
});

describe("plugin plan", () => {
  const version = (id: string, dependencies: Schema["PluginVersion"]["dependencies"] = [], manual: string | null = null, channel = "release") =>
    ({ version_id: id, name: id, channel, published_at: "", size_bytes: 1, manual_url: manual, dependencies }) as Schema["PluginVersion"];
  const need = (project_id: string, more = {}) => ({ source: "hangar", project_id, name: project_id, required: true, installed: false, ...more }) as Schema["PluginVersion"]["dependencies"][number];
  const read = (all: Record<string, Schema["PluginVersion"][]>) => async (_: string, id: string) => all[id] ?? [];

  test("brings in what is needed, deepest first and only once", async () => {
    const all = { b: [version("b-beta", [], null, "beta"), version("b2", [need("c")])], c: [version("c1", [need("a")])] };
    const plan = await planInstall("install", { source: "hangar", project_id: "a" }, version("a1", [need("b"), need("c"), need("d", { installed: true }), need("e", { required: false })]), read(all));
    expect(plan.changes.map((c) => ("version_id" in c ? c.version_id : null))).toEqual(["c1", "b2", "a1"]);
    expect(plan.missing).toEqual([]);
  });
  test("reports what the platform cannot download", async () => {
    const plan = await planInstall("update", { source: "hangar", project_id: "a" }, version("a1", [need("b")]), read({ b: [version("b1", [], "https://example.invalid/b")] }));
    expect(plan.missing).toEqual([{ name: "b", url: "https://example.invalid/b" }]);
    expect(plan.changes).toHaveLength(1);
  });
});

describe("proxy draft", () => {
  const backend = (id: string, alias: string, server: string | null, order: number | null) => ({ id, alias, server_id: server, default_order: order }) as Schema["ProxyBackend"];
  const config = {
    revision: 7, applied_revision: 7, proxy_id: "p", forced_hosts: [{ domain: "s.example.com", aliases: ["SURVIVAL"] }],
    backends: [backend("1", "survival", "s", null), backend("2", "lobby", "l", 1), backend("3", "old", null, 2)],
  } as unknown as Schema["ProxyConfig"];
  const yes = { moves: true, restarts: true };

  test("puts landing servers first, and sends back the same list unchanged", () => {
    const draft = toDraft(config);
    expect(draft.entries.map((e) => e.alias)).toEqual(["lobby", "old", "survival"]);
    expect(differs(config, draft)).toBe(false);
    expect(toAssignment(config, draft, {}, yes)).toMatchObject({
      based_on: 7, landing: ["lobby", "old"], removed: [], forced_hosts: [{ domain: "s.example.com", aliases: ["survival"] }],
      backends: [{ alias: "lobby", server_id: "l" }, { alias: "old", backend_id: "3" }, { alias: "survival", server_id: "s" }],
    });
  });
  test("a renamed server keeps its domain", () => {
    const draft = toDraft(config);
    draft.entries[2]!.alias = "smp";
    expect(toAssignment(config, draft, {}, yes).forced_hosts).toEqual([{ domain: "s.example.com", aliases: ["smp"] }]);
    expect(differs(config, draft)).toBe(true);
  });
  test("a server that leaves takes its domain along and says how players reach it", () => {
    const draft = toDraft(config);
    draft.entries.pop();
    expect(leaving(config, draft)).toEqual(["s"]);
    const sent = toAssignment(config, draft, { s: { exposure: "direct", port: 25580 } }, yes);
    expect(sent.removed).toEqual([{ server_id: "s", exposure: "direct", host_port: 25580 }]);
    expect(sent.forced_hosts).toEqual([]);
  });
  test("the order matters only between landing servers", () => {
    const draft = toDraft(config);
    const [lobby, old, survival] = draft.entries;
    expect(differs(config, { ...draft, entries: [survival!, lobby!, old!] })).toBe(false);
    expect(differs(config, { ...draft, entries: [old!, lobby!, survival!] })).toBe(true);
  });
  test("new names never clash", () => expect(freeAlias("Lobby", toDraft(config).entries)).toBe("Lobby-2"));
});

describe("log lines", () => {
  const line = (time: string, text: string, stream = "stdout") => ({ time, text, stream }) as Schema["LogLine"];
  const page = (items: Schema["LogLine"][], gaps: Schema["LogGap"][] = []) => ({ items, gaps, next_cursor: null }) as unknown as Schema["LogPage"];

  test("joins older pages with live lines, without repeats", () => {
    const pages = [page([line("2026-01-01T00:00:03Z", "c")]), page([line("2026-01-01T00:00:01Z", "a"), line("2026-01-01T00:00:01Z", "a")])];
    const live = [line("2026-01-01T00:00:03Z", "c"), line("2026-01-01T00:00:04Z", "d")];
    const out = consoleLines(pages, live);
    expect(out.map((l) => l.text)).toEqual(["a", "a", "c", "d"]);
    expect(new Set(out.map((l) => l.key)).size).toBe(4);
  });
  test("shows commands and answers where they came in", () => {
    const at = "2026-01-01T00:00:00Z"; // the clock of the browser can be behind that of the host
    const out = consoleLines([page([line("2026-01-01T00:00:01Z", "a")])], [{ time: at, stream: "command", text: "list" }, { time: at, stream: "answer", text: "ERROR is only a word here" }, { time: at, stream: "refusal", text: "no" }]);
    expect(out.map((l) => l.tone)).toEqual(["normal", "sent", "normal", "bad"]);
  });
  test("marks problems and gaps", () => {
    const gap = { from: "2026-01-01T00:00:02Z", to: "2026-01-01T00:00:05Z", reason: "low_disk" } as Schema["LogGap"];
    const out = consoleLines([page([line("2026-01-01T00:00:01Z", "[main/WARN]: slow"), line("2026-01-01T00:00:06Z", "[main/ERROR]: no")], [gap])], []);
    expect(out.map((l) => l.tone)).toEqual(["warn", "muted", "bad"]);
    expect(out[1]!.text).toContain("free disk");
  });
});

test("servers are listed under their proxy", () => {
  const i = (id: string, kind: string, proxy_id: string | null = null) => ({ id, name: id, kind, proxy_id }) as Schema["Instance"];
  const rows = byProxy([i("z", "server", "p"), i("alone", "server"), i("p", "proxy"), i("elsewhere", "server", "other-host")]);
  expect(rows.map((r) => [r.instance.id, r.nested])).toEqual([["p", false], ["z", true], ["alone", false], ["elsewhere", false]]);
});

test("a backup goes back to its own server first, and only where it fits", () => {
  const server = (id: string, more = {}) => ({ id, name: id, host_id: "h", software: "paper", ...more }) as Schema["Instance"];
  const backup = { instance_id: "lobby", host_id: "h", software: "paper", on_host: true, copy: null } as Schema["Backup"];
  const all = [server("a"), server("far", { host_id: "x" }), server("lobby"), server("mods", { software: "fabric" })];
  expect(restoreTargets(backup, all).map((i) => i.id)).toEqual(["lobby", "a", "far"]);
  expect(restoreTargets(backup, all.slice(0, 2)).map((i) => i.id)).toEqual(["a", "far"]);
  const copied = { ...backup, on_host: false, copy: { state: "ready" } } as Schema["Backup"];
  expect(restoreTargets(copied, all).map((i) => i.id)).toEqual(["lobby", "a", "far"]);
  expect(restoreTargets({ ...copied, copy: { ...copied.copy!, state: "uploading" } }, all)).toEqual([]);
});

test("a backup says what is different on the server now", () => {
  const entry = (name: string, more = {}) => ({ name, type: "file" as const, size_bytes: 5, modified_at: "2026-10-01T10:00:00Z", world: false, ...more });
  const live = (name: string, more = {}) => ({ name, type: "file" as const, size_bytes: 5, modified_at: "2026-10-01T10:00:00.25Z", access: "full" as const, managed_by: null, ...more });
  const saved = [entry("same"), entry("longer"), entry("later"), entry("gone"), entry("folder", { type: "folder", modified_at: null }), entry("swapped"), entry("ops.json")];
  const now = [live("same"), live("longer", { size_bytes: 6 }), live("later", { modified_at: "2026-10-01T10:00:01Z" }), live("folder", { type: "folder", size_bytes: null }), live("swapped", { type: "folder", size_bytes: null }), live("ops.json", { access: "read", managed_by: "players" })];
  expect(compare(saved, now).map((e) => e.now)).toEqual(["same", "changed", "changed", "gone", undefined, "changed", "same"]);
  expect(compare(saved, now).filter((e) => e.managed).map((e) => e.name)).toEqual(["ops.json"]);
  expect(compare(saved, undefined)).toEqual(saved);
});

test("a provider and a region make the address of a storage, and back", () => {
  const typed = { provider: "backblaze", place: " US-west-004 ", endpoint: "", region: "" } as const;
  const saved = { provider: "backblaze", endpoint: "https://s3.us-west-004.backblazeb2.com", region: "us-west-004" } as const;
  expect(toAddress(typed)).toEqual(saved);
  expect(fromAddress(saved)).toEqual({ ...typed, place: "us-west-004" });
  const r2 = { provider: "cloudflare", endpoint: "https://abc.eu.r2.cloudflarestorage.com", region: "auto" } as const;
  expect(fromAddress(r2).place).toBe("abc.eu");
  expect(toAddress(fromAddress(r2))).toEqual(r2);
  // One that the preset does not make, such as Amazon in China, stays as it is.
  const china = { provider: "aws", endpoint: "https://s3.cn-north-1.amazonaws.com.cn", region: "cn-north-1" } as const;
  expect(toAddress(fromAddress(china))).toEqual({ ...china, provider: "other" });
});

describe("plugins in a version change", () => {
  const fit = (id: string, more: Partial<Fit>): Fit => ({ source: "modrinth", project_id: id, name: id, enabled: true, locked: false, fit: "fits", update: null, ...more });
  const list = [
    fit("stays", {}),
    fit("newer", { fit: "update", update: { version_id: "2", version_name: "2.0" } }),
    fit("silent", { fit: "missing" }),
    fit("off", { fit: "missing", enabled: false }),
    fit("upload", { fit: "unknown", source: "manual" }),
    fit("forwarding", { fit: "missing", locked: true }),
  ];
  const ids = (mods: boolean) => changesFor(list, (p) => firstChoice(p, mods)).map((c) => `${c.action} ${c.project_id} ${c.version_id ?? ""}`.trim());
  test("updates what has an update, and turns off only mods that would stop the server", () => {
    expect(ids(false)).toEqual(["update newer 2"]);
    expect(ids(true)).toEqual(["update newer 2", "disable silent"]);
  });
});

describe("packs", () => {
  test("a file gets a name that the server takes", () => {
    expect(["Faithful 32x (1.21).zip", "ok_1.0+a.ZIP", "§lBig.zip"].map(packName)).toEqual(["Faithful-32x-1.21-.zip", "ok_1.0+a.zip", "lBig.zip"]);
    expect(packName(`${"a".repeat(200)}.zip`)).toHaveLength(121);
  });
  test("older games take smaller resource packs", () => {
    expect(["1.8.9", "1.14.4", "1.15", "1.17.1", "1.18", "1.21.4", "26.1", null].map(largestPack)).toEqual([50, 50, 100, 100, 250, 250, 250, 250]);
  });
  test("tells addresses that only work at home", () => {
    for (const a of ["http://192.168.1.5:8080", "http://10.0.0.2", "http://172.20.1.1", "http://localhost", "http://panel", "http://panel.local", "http://[fd00::1]"]) expect(isPrivateAddress(a), a).toBe(true);
    for (const a of ["https://panel.example.com", "http://203.0.113.9:8080", "http://172.32.1.1", "http://[2001:db8::1]", "not an address"]) expect(isPrivateAddress(a), a).toBe(false);
    expect([hostOf("https://a.example/x.zip"), hostOf("odd")]).toEqual(["a.example", "odd"]);
  });
});

test("a world gets a server of its own version, if that can run here", () => {
  expect(ownTemplate("1.20.4")).toMatchObject({ name: "Paper 1.20.4", minecraft_version: "1.20.4" });
  for (const v of ["1.12.2", "24w14a", null, undefined]) expect(ownTemplate(v), String(v)).toBeNull();
});

describe("a long list of servers", () => {
  const server = (name: string, state: string) => ({ name, state, software: "paper", minecraft_version: "1.21.4" }) as Schema["Instance"];
  const all = [server("lobby", "running"), server("event", "crashed"), server("old", "stopped")];
  const names = (text: string, kind: Parameters<typeof matching>[2]) => matching(all, text, kind).map((i) => i.name);
  test("is searched by name and software, and by state", () => {
    expect(names(" LOB ", "")).toEqual(["lobby"]);
    expect(names("paper", "")).toHaveLength(3);
    expect(names("", "problem")).toEqual(["event"]);
    expect(names("lobby", "stopped")).toEqual([]);
  });
});

describe("customizations of a server", () => {
  const plugin = (id: string, more: object = {}) => ({ source: "modrinth", project_id: id, name: id, url: null, version_id: "1", version_name: "1.0", enabled: true, update: null, ...more }) as Schema["InstalledPlugin"];
  test("plugins are shown as the next restart leaves them, with those that go", () => {
    const items = [plugin("same", { update: { version_id: "2", version_name: "2.0" } }), plugin("newer"), plugin("off"), plugin("gone", { update: { version_id: "2", version_name: "2.0" } })];
    const next = [items[0]!, plugin("newer", { version_id: "2", version_name: "2.0" }), plugin("off", { enabled: false }), plugin("fresh")];
    const rows = pluginRows({ items, staged: { state: "staged", error: null, items: next } });
    expect(rows.map((r) => [r.name, r.next, r.update])).toEqual([["same", null, "2.0"], ["newer", "changed", null], ["off", "changed", null], ["fresh", "added", null], ["gone", "removed", null]]);
    expect(pluginRows({ items, staged: { state: "failed", error: null, items: next } }).map((r) => r.next)).toEqual([null, null, null, null]);
  });
  test("a waiting resource pack comes before the one that it replaces", () => {
    const pack = (name: string) => ({ name, address: name, url: null, version_id: null, version_name: null, update: null }) as Schema["ResourcePack"];
    const rows = (active: string | null, next?: string | null) => resourcePackRows({ active: active ? pack(active) : null, waiting: next === undefined ? null : { state: "pending", error: null, pack: next ? pack(next) : null } }).map((r) => [r.name, r.next]);
    expect(rows(null)).toEqual([]);
    expect(rows("a")).toEqual([["a", null]]);
    expect(rows("a", "a")).toEqual([["a", "changed"]]);
    expect(rows("a", "b")).toEqual([["b", "added"], ["a", "removed"]]);
    expect(rows("a", null)).toEqual([["a", "removed"]]);
  });
  test("a Bedrock file with one type of pack is listed as that type", () => {
    const addon = (name: string, ...types: string[]) => ({ id: name, name, version: "1", enabled: true, missing_packs: name === "both" ? 1 : 0, packs: types.map((type) => ({ type })) }) as Schema["Addon"];
    const items = [addon("both", "behavior", "resource"), addon("rules", "behavior"), addon("looks", "resource", "resource")];
    expect((["addon", "behavior", "resource"] as const).map((k) => addonRows({ items }, k).map((r) => r.name))).toEqual([["both"], ["rules"], ["looks"]]);
    expect(addonRows({ items }, "addon")[0]!.problem).toBe("Needs 1 more pack");
  });
});

describe("what players must install", () => {
  test("only what someone has to install is a warning", () => {
    expect(playersMark("mod", { needs: "required", loaders: ["Fabric", "Forge"] })).toEqual({ tone: "warn", text: "Players must install Fabric or Forge and this mod" });
    expect(playersMark("mod", { needs: "unknown", loaders: [] }).tone).toBe("warn");
    expect(playersMark("mod", { needs: "optional", loaders: ["Fabric"] }).tone).toBe("info");
    expect(playersMark("plugin", { needs: "nothing", loaders: [] })).toEqual({ tone: "good", text: "Players install nothing" });
    expect(playersMark("shader", { needs: "nothing", loaders: [] }).text).toBe("Needs no shader loader");
  });
});

describe("access per server", () => {
  const friend = { role: "limited" as const, servers: [{ instance_id: "a", role: "operator" as const }] };
  test("a role on one server adds to the one for all", () => {
    expect([mayOn(friend, "operator", "a"), mayOn(friend, "admin", "a"), mayOn(friend, "viewer", "b"), mayOn(friend, "viewer"), mayOn(friend, "viewer", null)]).toEqual([true, false, false, false, false]);
    expect([mayAnywhere(friend, "operator"), mayAnywhere(friend, "admin")]).toEqual([true, false]);
    expect(mayOn({ ...friend, role: "viewer" }, "viewer", "b")).toBe(true);
  });
  test("leaves out what the role for all gives already", () => {
    expect(above("limited")).toEqual(["viewer", "operator", "admin"]);
    expect(needed({ ...friend, role: "viewer" }).servers).toHaveLength(1);
    expect(needed({ ...friend, role: "operator" }).servers).toEqual([]);
    expect(needed({ ...friend, role: "admin" }).servers).toEqual([]);
    expect(same(friend, { ...friend, servers: [] })).toBe(false);
    expect(serversIn([...friend.servers, { instance_id: "b", role: "admin" }], [{ id: "a", name: "survival" }, { id: "b", name: "lobby" }])).toBe("lobby (Admin), survival (Operator)");
  });
});
