import { afterEach, describe, expect, test, vi } from "vitest";
import { api } from "@/api";
import { contentUrl, folderOf, join, looksLikeArchive, looksLikeText, nameOf, nameProblem, show, sorted, type Entry } from "./paths";
import { plan, startUploads } from "./uploads";

const entry = (name: string, more: Partial<Entry> = {}): Entry => ({ name, type: "file", size_bytes: 10, modified_at: "2026-01-01T00:00:00Z", access: "full", managed_by: null, versions: [], ...more });

describe("paths", () => {
  test("take a path apart and put it together", () => {
    expect([join("", "a"), join("a/b", "c")]).toEqual(["a", "a/b/c"]);
    expect([folderOf("a/b/c"), folderOf("a")]).toEqual(["a/b", ""]);
    expect([nameOf("a/b/c"), nameOf("a")]).toEqual(["c", "a"]);
  });
  test("survive any name in an address", () => {
    expect(contentUrl("1", "")).toBe("/api/v1/instances/1/files/content");
    expect(new URL(contentUrl("1", "a b/ü&#?.txt"), "http://x").searchParams.get("path")).toBe("a b/ü&#?.txt");
    expect(show({})).toBe("?");
    expect(new URLSearchParams(show({ file: "a&b" })).get("file")).toBe("a&b");
  });
  test("list folders first and count numbers", () => {
    expect(sorted([entry("b10"), entry("b9"), entry("Z", { type: "folder" }), entry("A")]).map((e) => e.name)).toEqual(["Z", "A", "b9", "b10"]);
  });
  test("only offer texts to the editor", () => {
    expect(["a.yml", "a.SK", "README", "a.jar", "level.DAT"].map((n) => looksLikeText(entry(n)))).toEqual([true, true, true, false, false]);
    expect(looksLikeText(entry("big.log", { size_bytes: 1024 * 1024 + 1 }))).toBe(false);
    expect(looksLikeText(entry("folder", { type: "folder", size_bytes: null }))).toBe(false);
  });
  test("offer to unzip archives, also under Bedrock's names", () => {
    expect(["a.zip", "Castle.MCWORLD", "a.mcpack", "a.mcaddon", "a.jar", "zip", "a.zip.txt"].map((n) => looksLikeArchive(entry(n)))).toEqual([true, true, true, true, false, false, false]);
    expect(looksLikeArchive(entry("a.zip", { type: "folder" }))).toBe(false);
    expect(looksLikeText(entry("a.mcworld"))).toBe(false);
  });
  test("refuse names that a disk cannot have", () => {
    expect(["a.yml", ".hidden", "with space", "ü"].map((n) => nameProblem(n))).toEqual([null, null, null, null]);
    for (const name of ["..", "a/b", "a\\b", "a\nb", "ü".repeat(128)]) expect(nameProblem(name), name).not.toBeNull();
    expect(nameProblem("a", ["a"])).toMatch(/already/);
  });
});

describe("the check before an upload", () => {
  afterEach(() => vi.restoreAllMocks());
  test("finds files that are taken, in every folder that is there", async () => {
    const folders: Record<string, Entry[]> = {
      plugins: [entry("Demo", { type: "folder" }), entry("Ours.jar", { access: "read", managed_by: "plugins" }), entry("plain")],
      "plugins/Demo": [entry("config.yml"), entry("lang", { type: "folder" })],
      "plugins/Demo/lang": [],
    };
    const asked: string[] = [];
    vi.spyOn(api, "GET").mockImplementation((async (_: string, { params }: { params: { query: { path?: string } } }) => {
      const path = params.query.path ?? "";
      asked.push(path);
      return { data: { path, truncated: false, items: folders[path] }, response: Response.json({}) };
    }) as never);
    const file = new File(["x"], "x");
    const files = ["Demo/config.yml", "Demo/lang/en.yml", "Demo/new/a/b.yml", "Ours.jar", "plain/x", "Demo", "Fresh.jar"].map((path) => ({ path, file }));
    const p = await plan("1", "plugins", files);
    expect(p.taken.map((f) => f.path)).toEqual(["plugins/Demo/config.yml"]);
    expect(p.fresh.map((f) => f.path).sort()).toEqual(["plugins/Demo/lang/en.yml", "plugins/Demo/new/a/b.yml", "plugins/Fresh.jar"]);
    expect(p.refused.map((f) => f.path)).toEqual(["plugins/Ours.jar", "plugins/plain/x", "plugins/Demo"]);
    expect(asked).toEqual(["plugins", "plugins/Demo", "plugins/Demo/lang"]);
  });
});

describe("uploads", () => {
  afterEach(() => vi.unstubAllGlobals());
  test("keep what still waits after a lost connection", async () => {
    let online = false;
    const sent: string[] = [];
    vi.stubGlobal("addEventListener", () => {});
    vi.stubGlobal("removeEventListener", () => {});
    vi.stubGlobal("XMLHttpRequest", class {
      upload = {};
      status = 204;
      url = "";
      onload = () => {};
      onerror = () => {};
      open(_: string, url: string) { this.url = url; }
      setRequestHeader() {}
      send() {
        if (online) sent.push(new URL(this.url, "http://x").searchParams.get("path")!);
        setTimeout(() => (online ? this.onload() : this.onerror()));
      }
    });
    const client = { invalidateQueries: vi.fn() };
    const add = (...paths: string[]) => startUploads(client as never, "1", paths.map((path) => ({ path, file: new File(["x"], "x"), replace: false })));
    add("a", "b", "c");
    await vi.waitFor(() => expect(client.invalidateQueries).toHaveBeenCalledTimes(1));
    online = true;
    add("b", "new");
    await vi.waitFor(() => expect(client.invalidateQueries).toHaveBeenCalledTimes(2));
    expect(sent).toEqual(["a", "c", "b", "new"]);
  });
});
