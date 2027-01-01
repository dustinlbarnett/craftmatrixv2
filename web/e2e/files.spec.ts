import { mkdtempSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import type { Locator, Page } from "@playwright/test";
import { expect, ids, test } from "./console";

const files = `/servers/${ids.lobby}/files`;
const text = (name: string, content = "hello") => ({ name, mimeType: "text/plain", buffer: Buffer.from(content) });

async function choose(page: Page, open: () => Promise<void>, what: Parameters<Locator["setInputFiles"]>[0]) {
  const chooser = page.waitForEvent("filechooser");
  await open();
  await (await chooser).setFiles(what);
}

test("walks through folders and downloads", async ({ ui, page }) => {
  await ui.enter(files);
  await ui.link("plugins").click();
  await ui.link("Demo").click();
  await expect(ui.link("config.yml")).toBeVisible();
  await ui.open(new URL(page.url()).pathname + new URL(page.url()).search); // the address leads back here
  await ui.link("plugins").click();
  await expect(ui.link("Demo.jar")).toBeHidden(); // not a text
  const file = page.waitForEvent("download");
  await ui.menu("Actions for Demo.jar", "Download");
  expect((await file).suggestedFilename()).toBe("Demo.jar");
  const folder = page.waitForEvent("download");
  await ui.menu("Actions for Demo", "Download as .zip");
  expect((await folder).suggestedFilename()).toBe("Demo.zip");
  await ui.link("All files").click();
  await expect(ui.link("plugins")).toBeVisible();
});

test("edits a file and saves it at once", async ({ ui, page }) => {
  await ui.enter(`${files}?path=plugins/Demo`);
  await ui.link("config.yml").click();
  const editor = ui.field("Text of plugins/Demo/config.yml");
  await editor.fill("greeting: Hi\n");
  // Unsaved text stays while the person looks elsewhere.
  await ui.link("Overview").click();
  await page.goBack();
  await expect(editor).toContainText("greeting: Hi");
  await ui.button("Save now").click();
  await expect(ui.text("Saved").first()).toBeVisible();
  await expect(ui.button("Save now")).toBeDisabled();
  await ui.button("Previous").click();
  await expect(editor).toContainText("greeting: Hello");
  await ui.button("Edit this version").click();
  await ui.button("Save now").click();
  await expect(editor).toContainText("greeting: Hello");
});

test("sends a large file in pieces", async ({ ui, page }) => {
  await ui.enter(files);
  const sizes: number[] = [];
  page.on("request", (r) => { if (r.method() === "PUT") sizes.push(Number(r.headers()["upload-offset"])); });
  await choose(page, () => ui.menu("Upload", "Upload files"), { name: "large.bin", mimeType: "application/octet-stream", buffer: Buffer.alloc(40 * 1024 * 1024) });
  await expect(ui.text("large.bin").first()).toBeVisible();
  await expect(ui.text("Uploaded 1 file")).toBeVisible({ timeout: 15_000 });
  const stored = await page.request.get(`/api/v1/instances/${ids.lobby}/files/content?path=large.bin`);
  expect((await stored.body()).length).toBe(40 * 1024 * 1024);
  expect(sizes).toEqual([0, 32 * 1024 * 1024]);
});

test("keeps Windows line ends", async ({ ui, page }) => {
  const csrf = await ui.enter(files);
  await page.request.put(`/api/v1/instances/${ids.lobby}/files/content?path=win.txt`, { data: Buffer.from("a\r\nb\r\n"), headers: { "X-CSRF-Token": csrf, "Content-Type": "application/octet-stream" } });
  await ui.open(`${files}?file=win.txt`);
  await ui.field("Text of win.txt").press("Control+End");
  await page.keyboard.type("c");
  await ui.button("Save now").click();
  await expect(ui.button("Save now")).toBeDisabled();
  expect(await (await page.request.get(`/api/v1/instances/${ids.lobby}/files/content?path=win.txt`)).text()).toBe("a\r\nb\r\nc");
});

test("notices that a file changed meanwhile", async ({ ui, page }) => {
  const csrf = await ui.enter(`${files}?file=bukkit.yml`);
  await ui.field("Text of bukkit.yml").fill("mine: 1");
  await page.request.put(`/api/v1/instances/${ids.lobby}/files/content?path=bukkit.yml&replace=true`, { data: Buffer.from("theirs: 1"), headers: { "X-CSRF-Token": csrf, "Content-Type": "application/octet-stream" } });
  await ui.button("Save now").click();
  await expect(ui.text("The file changed since you opened it")).toBeVisible();
  await ui.button("Load the new text").click();
  await expect(ui.field("Text of bukkit.yml")).toContainText("theirs: 1");
});

test("shows managed files without letting anyone break them", async ({ ui }) => {
  await ui.enter(files);
  await expect(ui.row(/forwarding\.secret/).getByRole("button")).toHaveCount(0);
  await expect(ui.check("Select server.properties")).toHaveCount(0);
  await ui.link("server.properties").click();
  await expect(ui.field("Text of server.properties")).toContainText("<managed by CraftMatrix>");
  await expect(ui.button("Save now")).toHaveCount(0);
  await ui.page.getByRole("main").getByRole("status").getByRole("link", { name: "Settings" }).click();
  await expect(ui.page).toHaveURL(/\/settings/);
});

test("creates, renames, moves and deletes", async ({ ui, page }) => {
  await ui.enter(files);
  await ui.menu("New", "New folder");
  await ui.field("Name").fill("plugins");
  await ui.button("Create folder").click();
  await expect(ui.field("Name")).toBeFocused();
  await ui.field("Name").fill("kits");
  await ui.button("Create folder").click();
  await expect(ui.text("This folder is empty")).toBeVisible();
  await ui.menu("New", "New file");
  await ui.field("Name").fill("start.txt");
  await ui.button("Create file").click();
  await expect(ui.field("Text of kits/start.txt")).toBeVisible();
  await ui.link("kits").click();
  await ui.menu("Actions for start.txt", "Rename");
  await ui.field("New name").fill("first.txt");
  await ui.button("Rename").click();
  await expect(ui.link("first.txt")).toBeVisible();

  await ui.check("Select first.txt").check();
  await ui.button("Move").click();
  const move = ui.dialog("Move first.txt");
  await expect(move.getByRole("button", { name: "Move here" })).toBeDisabled();
  await move.getByRole("button", { name: "All files" }).click();
  await move.getByRole("button", { name: "logs" }).click();
  await move.getByRole("button", { name: "Move here" }).click();
  await expect(ui.text("This folder is empty")).toBeVisible();

  await ui.link("All files").click();
  await ui.menu("Actions for kits", "Delete");
  await ui.button("Delete").click();
  await expect(ui.field("Type kits to confirm")).toBeFocused();
  await ui.field("Type kits to confirm").fill("kits");
  await ui.button("Delete").click();
  await expect(ui.link("kits")).toBeHidden();
  await ui.link("logs").click();
  await ui.check("Select all").check();
  await expect(ui.text("2 items selected")).toBeVisible();
  await ui.button("Delete").click();
  await ui.dialog("Delete 2 items?").getByRole("button", { name: "Delete" }).click();
  await expect(ui.text("This folder is empty")).toBeVisible();
  await expect(page).toHaveURL(/path=logs/);
});

test("uploads files, and asks before it replaces one", async ({ ui, page }) => {
  await ui.enter(`${files}?path=plugins`);
  await choose(page, () => ui.menu("Upload", "Upload files"), [text("Fresh.jar"), text("Other.jar")]);
  await expect(ui.text("Uploaded 2 files")).toBeVisible();
  await expect(ui.row(/Fresh\.jar/)).toBeVisible();
  await choose(page, () => ui.menu("Upload", "Upload files"), [text("Fresh.jar", "new"), text("Third.jar")]);
  await ui.dialog("Replace 1 file?").getByRole("button", { name: "Upload all and replace" }).click();
  await expect(ui.row(/Third\.jar/)).toBeVisible();
  await expect(ui.row(/Fresh\.jar/)).toContainText("3 B");
});

test("uploads a folder", async ({ ui, page }) => {
  const root = join(mkdtempSync(join(tmpdir(), "cm-")), "Pack");
  mkdirSync(join(root, "lang"), { recursive: true });
  writeFileSync(join(root, "pack.yml"), "a: 1");
  writeFileSync(join(root, "lang", "en.yml"), "b: 1");
  await ui.enter(`${files}?path=plugins`);
  await choose(page, () => ui.menu("Upload", "Upload a folder"), root);
  await ui.link("Pack").click();
  await ui.link("lang").click();
  await expect(ui.link("en.yml")).toBeVisible();
});

test("unzips an archive into a new folder", async ({ ui, page }) => {
  const csrf = await ui.enter(files);
  const at = `/api/v1/instances/${ids.lobby}/files/content`;
  const archive = await (await page.request.get(`${at}?path=plugins`)).body(); // a folder is sent as a .zip file
  await page.request.put(`${at}?path=worlds/Castle.mcworld`, { data: archive, headers: { "X-CSRF-Token": csrf, "Content-Type": "application/octet-stream" } });
  await ui.open(`${files}?path=worlds`);
  await ui.menu("Actions for Castle.mcworld", "Unzip");
  await expect(ui.field("New folder")).toHaveValue("Castle");
  await ui.field("New folder").fill("Castle.mcworld");
  await ui.button("Unzip").click();
  await expect(ui.field("New folder")).toBeFocused();
  await ui.field("New folder").fill("Fort");
  await ui.button("Unzip").click();
  await ui.link("plugins").click();
  await expect(ui.row(/Demo\.jar/)).toBeVisible();
  await expect(page).toHaveURL(/worlds%2FFort%2Fplugins/);

  await page.request.put(`${at}?path=bad.zip`, { data: Buffer.from("no"), headers: { "X-CSRF-Token": csrf, "Content-Type": "application/octet-stream" } });
  await ui.open(files);
  await ui.menu("Actions for bad.zip", "Unzip");
  await ui.button("Unzip").click();
  await expect(ui.text("This is not a valid .zip file")).toBeVisible();
});

test("takes files that are dropped, and goes on after a lost connection", async ({ ui, page }) => {
  await ui.enter(`${files}?path=world`);
  const data = await page.evaluateHandle(() => {
    const d = new DataTransfer();
    d.items.add(new File(["1"], "one.txt"));
    d.items.add(new File(["2"], "two.txt"));
    return d;
  });
  await page.route(/files\/content\?path=world%2Ftwo/, (r) => r.abort());
  const table = page.getByRole("table", { name: "Files in world" });
  await table.dispatchEvent("dragenter", { dataTransfer: data });
  await expect(ui.text("Drop to upload to world")).toBeVisible();
  await table.dispatchEvent("drop", { dataTransfer: data });
  await expect(ui.text("The connection was lost.")).toBeVisible();
  await expect(ui.link("one.txt")).toBeVisible();
  await page.unrouteAll();
  await ui.button("Try again").click();
  await expect(ui.text("Uploaded 2 files")).toBeVisible();
  await expect(ui.link("two.txt")).toBeVisible();
});

test("works for proxies, and for admins only", async ({ ui, page }) => {
  await ui.enter(`/servers/${ids.proxy}/files`);
  const all = page.waitForEvent("download");
  await ui.button("Download all").click();
  const download = await all;
  expect(download.suggestedFilename()).toBe("main-proxy.zip");
  expect(readFileSync(await download.path()).subarray(0, 2).toString()).toBe("PK");
  await ui.enter(files, "operator");
  await expect(page.getByRole("table")).toHaveCount(0);
});
