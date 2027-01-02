import { describe, expect, test } from "vitest";
import { nearest, runs, ticks } from "./chart";
import { fromCron, sayRhythm, toCron } from "./cron";
import { ago, bytes, count, duration, megabytes, ofMegabytes, playtime } from "./format";
import { changesBetween, fittingSettings, tidy, whyLocked, whyLockedBedrock } from "./settings";
import { compareVersions, worldFit } from "./version";

describe("format", () => {
  test("says how long ago something was", () => {
    const now = Date.parse("2026-01-10T12:00:00Z");
    expect(ago("2026-01-10T11:59:30Z", now)).toBe("just now");
    expect(ago("2026-01-10T11:55:00Z", now)).toBe("5 minutes ago");
    expect(ago("2026-01-10T14:30:00Z", now)).toBe("in 2 hours");
    expect(ago("2026-01-09T12:00:00Z", now)).toBe("yesterday");
    expect(ago("2025-02-10T12:00:00Z", now)).toBe("334 days ago");
    expect(ago("2024-12-01T12:00:00Z", now)).toBe("1 year ago");
    expect(ago("2022-03-19T12:00:00Z", now)).toBe("3 years ago");
  });
  test("writes sizes in the unit people use", () => {
    expect(megabytes(850)).toBe("850 MB");
    expect(megabytes(4096)).toBe("4 GB");
    expect(megabytes(1.2 * 1024 * 1024)).toBe("1.2 TB");
    expect(bytes(28)).toBe("28 B");
    expect(bytes(300_000)).toBe("293 KB");
    expect(ofMegabytes(1946, 4096)).toBe("1.9 of 4 GB");
    expect(ofMegabytes(500, 4096)).toBe("500 MB of 4 GB");
  });
  test("counts and times in words", () => {
    expect(count(1, "player")).toBe("1 player");
    expect(count(0, "player")).toBe("0 players");
    expect(duration(0)).toBe("none");
    expect(duration(90)).toBe("1 minute 30 seconds");
    expect([59, 60, 3_599, 3_600, 12_000, 504_000].map(playtime)).toEqual(["under 1 min", "1 min", "59 min", "1 h", "3 h 20 min", "140 h"]);
  });
});

describe("chart", () => {
  test("picks round steps that cover the highest value", () => {
    expect(ticks(3.6)).toEqual([0, 1, 2, 3, 4]);
    expect(ticks(0)).toEqual([0, 1]);
    expect(ticks(0.7)).toEqual([0, 0.2, 0.4, 0.6, 0.8]);
  });
  test("breaks the line where a step is missing", () => {
    const at = (s: number) => ({ time: s * 1000, value: 1 });
    expect(runs([at(0), at(60), at(180), at(240)], 60).map((r) => r.length)).toEqual([2, 2]);
  });
  test("finds the closest point", () => {
    const points = [0, 100, 200].map((time) => ({ time, value: time }));
    expect(nearest(points, 140)?.time).toBe(100);
    expect(nearest(points, 160)?.time).toBe(200);
    expect(nearest(points, 999)?.time).toBe(200);
    expect(nearest([], 1)).toBeUndefined();
  });
});

describe("cron", () => {
  test("reads the forms the console can edit, and keeps the rest as it is", () => {
    expect(fromCron("0 4 * * *")).toEqual({ kind: "daily", time: "04:00" });
    expect(fromCron("30 5 * * 6,7")).toEqual({ kind: "weekly", time: "05:30", days: [0, 6] });
    for (const cron of ["*/5 * * * *", "0 4 1 * *", "0 25 * * *", "0 4 * * 1-5"]) expect(fromCron(cron)).toEqual({ kind: "custom", cron });
  });
  test("writes back what it read", () => {
    for (const cron of ["0 4 * * *", "30 5 * * 0,6", "*/5 * * * *"]) expect(toCron(fromCron(cron))).toBe(cron);
  });
  test("says it in words", () => {
    expect(sayRhythm("0 4 * * *", "en-GB")).toBe("Every day at 04:00");
    expect(sayRhythm("30 5 * * 0,6", "en-US").replace("\u202f", " ")).toBe("Sunday and Saturday at 5:30 AM");
  });
});

describe("settings", () => {
  const config = { memory_mb: 4096, cpu_limit: null, stop_timeout_seconds: 120, settings: { max_players: 20 } };
  test("lists what changed in words", () => {
    const next = { ...config, memory_mb: 6144, settings: { max_players: 20, pvp: false, properties: { "spawn-protection": "0" } } };
    expect(changesBetween(config, next)).toEqual([
      { name: "Memory", from: "4 GB", to: "6 GB" },
      { name: "Players can fight each other", from: "not set", to: "off" },
      { name: "spawn-protection", from: "not set", to: "0" },
    ]);
    expect(changesBetween(config, config)).toEqual([]);
  });
  test("explains entries that cannot be set by hand", () => {
    expect(whyLocked("online-mode", true)).toMatch(/platform/);
    expect(whyLocked("rcon.password", true)).toMatch(/platform/);
    expect(whyLocked("difficulty", true)).toMatch(/own field/);
    expect(whyLocked("enforce-whitelist", true)).toMatch(/own field/);
    expect(whyLocked("Online-Mode", true)).toMatch(/platform/);
    expect(whyLocked("_foo", true)).toMatch(/letters/);
    expect(whyLocked("level-type", true)).toMatch(/new worlds/);
    expect(whyLocked("level-type", false)).toBeNull();
    expect(whyLocked("spawn-protection", true)).toBeNull();
  });
  test("drops empty fields but keeps false", () => {
    expect(tidy({ motd: "", pvp: false, properties: {} })).toEqual({ pvp: false });
  });
});

test("compares Minecraft versions by number", () => {
  expect(compareVersions("1.21.10", "1.21.4")).toBe(1);
  expect(compareVersions("1.21", "1.21.0")).toBe(0);
  expect(worldFit("1.20.4", "1.21.4")).toBe("upgrade");
  expect(worldFit("1.21.4", "1.20.4")).toBe("downgrade");
  expect(worldFit(null, "1.21.4")).toBe("unknown");
  expect(worldFit("24w14a", "1.21.4")).toBe("unknown");
  expect(worldFit("1.26.72", "1.26.71.1", true)).toBe("same");
  expect(worldFit("1.26.60", "1.26.71.1", true)).toBe("upgrade");
  expect(worldFit("1.27.0", "1.26.71.1", true)).toBe("downgrade");
});

describe("settings of a Bedrock server", () => {
  test("have other names", () => {
    expect(whyLockedBedrock("allow-list", false)).toMatch(/own field/);
    expect(whyLockedBedrock("online-mode", false)).toMatch(/platform/);
    expect(whyLockedBedrock("level-type", true)).toMatch(/new worlds/);
    expect(whyLockedBedrock("allow-cheats", true)).toBeNull();
  });
  test("leave out what only the other game has", () => {
    expect(tidy(fittingSettings({ pvp: true, hardcore: false, gamemode: "spectator", motd: "Hi" }, true))).toEqual({ motd: "Hi" });
    expect(tidy(fittingSettings({ pvp: true, player_address: "203.0.113.7", lan_visible: true }, false))).toEqual({ pvp: true });
  });
});
