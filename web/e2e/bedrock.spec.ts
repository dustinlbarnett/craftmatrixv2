import AxeBuilder from "@axe-core/playwright";
import { crc32 } from "node:zlib";
import type { Locator } from "@playwright/test";
import { expect, ids, test, type Console } from "./console";

/** A zip file with one stored entry. */
function zip(name: string, text: string): Buffer {
  const [path, data] = [Buffer.from(name), Buffer.from(text)];
  const facts = Buffer.alloc(26);
  facts.writeUInt16LE(20, 0);
  facts.writeUInt32LE(crc32(data), 10);
  facts.writeUInt32LE(data.length, 14);
  facts.writeUInt32LE(data.length, 18);
  facts.writeUInt16LE(path.length, 22);
  const local = Buffer.concat([Buffer.from("PK\x03\x04"), facts, path, data]);
  const central = Buffer.concat([Buffer.from("PK\x01\x02"), Buffer.from([20, 0]), facts, Buffer.alloc(14), path]);
  const end = Buffer.alloc(22);
  end.write("PK\x05\x06");
  end.writeUInt16LE(1, 8);
  end.writeUInt16LE(1, 10);
  end.writeUInt32LE(central.length, 12);
  end.writeUInt32LE(local.length, 16);
  return Buffer.concat([local, central, end]);
}

const addon = (version: number[], script = false) => ({
  name: "dragons.mcaddon", mimeType: "application/octet-stream",
  buffer: zip("manifest.json", JSON.stringify({
    format_version: 2, header: { name: "Dragons", description: "Adds dragons to tame", uuid: "11111111-1111-4111-8111-111111111111", version },
    modules: [{ type: script ? "script" : "data", ...(script ? { language: "javascript", entry: "scripts/main.js" } : {}), uuid: "22222222-2222-4222-8222-222222222222", version: [1, 0, 0] }],
    ...(script ? { dependencies: [{ module_name: "@minecraft/server", version: "2.1.0-beta" }] } : {}),
  })),
});

async function deploy(ui: Console) {
  await ui.enter("/deploy");
  await ui.choice(/^Bedrock/).check();
  await ui.field("Name").fill("pocket");
  await ui.button("Continue").click();
  await expect(ui.choice(/^Through a proxy only/)).toBeHidden();
  await expect(ui.field("Port")).toHaveValue("19132");
  await ui.choice(/^host-a/).check();
  await ui.button("Continue").click();
  await expect(ui.check("Hardcore")).toBeHidden();
  await ui.field(/^Address for players/).fill("203.0.113.7");
  await ui.field(/^Whitelist/).last().fill("Two Words, Steve");
  await ui.button("Continue").click();
  await ui.check(/Minecraft EULA/).check();
  await ui.button("Deploy").click();
  await expect(ui.heading("pocket")).toBeVisible();
  await expect(ui.text("Bedrock 1.26.71.1 on host-a")).toBeVisible();
  await expect(ui.field("Address for players")).toContainText("203.0.113.7");
  await expect(ui.button("Restart")).toBeEnabled();
}

/** Opens the page Add-ons and packs of the open server. */
async function openAddons(ui: Console) {
  await ui.tab("Customizations").click();
  await ui.button("Add-ons and packs").click();
}

test("deploys a Bedrock server and runs add-ons on it", async ({ ui, page }) => {
  await deploy(ui);
  await openAddons(ui);
  await expect(ui.text("No add-ons yet")).toBeVisible();
  await ui.field("File").setInputFiles({ ...addon([1, 2, 0]), name: "dragons.rar" });
  await expect(ui.text("Choose a .mcaddon, .mcpack or .zip file.")).toBeVisible();
  await ui.field("File").setInputFiles(addon([1, 2, 0], true));
  await ui.button("Upload and add").click();
  const row = page.getByRole("table", { name: "Add-ons" }).getByRole("row", { name: /^Dragons/ });
  await expect(row).toContainText("1.2.0");
  await expect(ui.text("Dragons needs Beta APIs")).toBeVisible();
  await page.emulateMedia({ reducedMotion: "reduce" });
  const { violations } = await new AxeBuilder({ page }).withTags(["wcag2a", "wcag2aa", "wcag21a", "wcag21aa"]).analyze();
  expect(violations.map((v) => v.id)).toEqual([]);
  await page.setViewportSize({ width: 375, height: 800 });
  expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(0);
  await page.setViewportSize({ width: 1280, height: 800 });
  await ui.button("Turn on Beta APIs").click();
  await ui.button("Turn on").click();
  await expect(ui.text("On from the next start")).toBeVisible();

  await ui.button("Restart now").click();
  const dialog = ui.dialog("Restart pocket?");
  await expect(dialog.getByRole("list", { name: "Changes that go in use" })).toContainText("Add-ons");
  await dialog.getByRole("button", { name: "Restart" }).click();
  await expect(ui.text("Changes are waiting for the next restart")).toBeHidden();
  await expect(ui.text("On from the next start")).toBeHidden();

  await ui.field("File").setInputFiles(addon([1, 3, 0]));
  await ui.button("Upload and add").click();
  await expect(row).toContainText("1.3.0");
  await ui.button("All").click();
  await expect(page.getByRole("list", { name: "Behavior packs" }).getByRole("listitem")).toContainText("Dragons");
  await expect(ui.text("No add-ons yet")).toBeVisible();
  await expect(ui.text("No resource packs yet")).toBeVisible();
  await expect(ui.link("Add resource packs")).toHaveAttribute("href", /^\/browse\/addons\?server=/);
  await ui.link("Manage behavior packs").click();
  await page.getByRole("switch", { name: "Dragons is on" }).click();
  await expect(page.getByRole("switch", { name: "Dragons is on" })).not.toBeChecked();
  await ui.button("Remove Dragons").click();
  await ui.button("Remove add-on").click();
  await expect(ui.text("No add-ons yet")).toBeVisible();
});

test("explains a file that is not an add-on", async ({ ui }) => {
  await deploy(ui);
  await openAddons(ui);
  await ui.field("File").setInputFiles({ name: "x.zip", mimeType: "application/zip", buffer: zip("readme.txt", "Hello") });
  await ui.button("Upload and add").click();
  await expect(ui.text(/manifest\.json/)).toBeVisible();
  await expect(ui.text("No add-ons yet")).toBeVisible();
});

test("leaves out what a Bedrock server does not have", async ({ ui, page }) => {
  await deploy(ui);
  await ui.tab("Players").click();
  await expect(page.getByRole("list", { name: "Whitelist" })).toContainText("Two Words");
  await expect(ui.heading("Bans")).toBeHidden();
  await ui.field("Gamertag").first().fill("Three Word Name");
  await ui.button("Add to whitelist").click();
  await expect(page.getByRole("list", { name: "Whitelist" })).toContainText("Three Word Name");
  await ui.tab("Settings").click();
  await expect(ui.field(/^View distance/)).toBeVisible();
  await expect(ui.check("Players can fight each other")).toBeHidden();
  await ui.check(/^Show on the local network/).check();
  await expect(page.getByRole("list", { name: "Changes" })).toContainText("not set to on");
  await ui.button("Save and restart now").click();
  await ui.dialog("Restart pocket?").getByRole("button", { name: "Restart" }).click();
  await ui.tab("Overview").click();
  await expect(ui.text(/among the LAN games/)).toBeVisible();
  await ui.open(`/servers/${ids.proxy}/proxy`);
  await ui.button("Add servers").click();
  await expect(ui.dialog("Add servers to this proxy")).not.toContainText("pocket");
});

async function addKey(ui: Console) {
  await ui.button("Add key").click();
  await ui.field("API key").fill("good-key");
  await ui.button("Check and save").click();
}

test("adds an add-on from CurseForge", async ({ ui, page }) => {
  await deploy(ui);
  await openAddons(ui);
  await expect(ui.link("MCPEDL")).toHaveAttribute("href", "https://mcpedl.com/addons/");
  await ui.link("Browse add-ons").click();
  await expect(ui.link("Browse MCPEDL")).toHaveAttribute("href", "https://mcpedl.com/addons/");
  await expect(ui.link("Browse CurseForge")).toHaveAttribute("href", "https://www.curseforge.com/minecraft-bedrock/addons");
  await addKey(ui);
  await expect(page.getByRole("list", { name: "Available add-ons" }).getByRole("heading")).toHaveText(["Better Dragons", "Tree Chopper", "Cozy Furniture"]);
  await expect(ui.field("Minecraft version")).toBeHidden();
  await page.emulateMedia({ reducedMotion: "reduce" });
  const { violations } = await new AxeBuilder({ page }).withTags(["wcag2a", "wcag2aa", "wcag21a", "wcag21aa"]).analyze();
  expect(violations.map((v) => v.id)).toEqual([]);
  await ui.field("Search add-ons").fill("tree");
  await ui.button("Search").click();
  await ui.link("Choose Tree Chopper").click();
  await expect(ui.field("Server").locator("option:checked")).toHaveText("pocket");
  await expect(ui.field("Version").locator("option")).toHaveText(["Tree Chopper 1.2.0, Minecraft 26.70", "Tree Chopper 1.1.0, Minecraft 26.70", "Tree Chopper 1.0.0, Minecraft 26.70 (not an add-on file)"]);
  await ui.field("Version").selectOption("2");
  await expect(ui.link("Open CurseForge")).toBeVisible();
  await expect(ui.button("Add to server")).toBeDisabled();
  await ui.field("Version").selectOption("3");
  await page.setViewportSize({ width: 375, height: 800 });
  expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(0);
  await page.setViewportSize({ width: 1280, height: 800 });
  await ui.button("Add to server").click();
  await expect(page.getByRole("table", { name: "Add-ons" }).getByRole("row", { name: /^Tree Chopper/ })).toContainText("1.2.0");
  await expect(ui.text("Changes are waiting for the next restart")).toBeVisible();
  await expect(ui.text("Tree Chopper needs Beta APIs")).toBeVisible();
});

test("browses add-ons without a Bedrock server", async ({ ui, page }) => {
  await ui.enter("/servers");
  await page.setViewportSize({ width: 375, height: 800 });
  expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(0);
  await page.setViewportSize({ width: 1280, height: 800 });
  await ui.link("Browse").click();
  await ui.link("Bedrock add-ons").click();
  await addKey(ui);
  await ui.link("Choose Better Dragons").click();
  await expect(ui.field("Server").locator("option:checked")).toHaveText("A new Bedrock server");
  await ui.button("Continue").click();
  await expect(ui.choice(/^Bedrock/)).toBeChecked();
  const files = page.getByRole("table", { name: "Add-ons for the new server" });
  await expect(files.getByRole("row", { name: /^Better Dragons/ })).toBeVisible();
  await expect(ui.check(/Turn on Beta APIs/)).not.toBeChecked();
  await finish(ui, files);
  await expect(page.getByRole("table", { name: "Add-ons" }).getByRole("row", { name: /^Better Dragons/ })).toBeVisible();
});

/** Goes from the first step of the form to the page Add-ons of the new server. */
async function finish(ui: Console, files: Locator) {
  await ui.field("Name").fill("island");
  await ui.button("Continue").click();
  await expect(files).toBeHidden();
  await ui.choice(/^host-a/).check();
  await ui.button("Continue").click();
  await ui.button("Continue").click();
  await ui.check(/Minecraft EULA/).check();
  await ui.button("Deploy").click();
  await expect(ui.heading("island")).toBeVisible();
  await expect(ui.button("Restart")).toBeEnabled();
  await openAddons(ui);
}

test("makes a new server from an add-on", async ({ ui, page }) => {
  await ui.enter("/deploy?software=bedrock");
  await expect(ui.choice(/^Bedrock/)).toBeChecked();
  const files = page.getByRole("table", { name: "Add-ons for the new server" });
  await ui.field(/^Add-on file/).setInputFiles({ ...addon([1, 2, 0]), name: "dragons.rar" });
  await expect(ui.text("Choose a .mcaddon, .mcpack or .zip file.")).toBeVisible();
  await ui.field(/^Add-on file/).setInputFiles(addon([1, 2, 0], true));
  await expect(files.getByRole("row", { name: /^Dragons/ })).toContainText("1.2.0");
  await expect(ui.text("Choose a .mcaddon, .mcpack or .zip file.")).toBeHidden();
  await expect(ui.check(/Turn on Beta APIs/)).toBeChecked();
  await expect(ui.text("Beta APIs cannot be turned off again")).toBeVisible();

  const link = ui.field(/^Or a link to the file/);
  await link.fill("https://mcpedl.com/dragons/");
  await expect(ui.text(/does not let programs take its files/)).toBeVisible();
  await link.fill("https://example.com/other.mcaddon");
  await ui.field("Name").fill("island");
  await ui.button("Continue").click();
  await expect(ui.text("Press Add from link, or clear the link.")).toBeVisible();
  await ui.button("Add from link").click();
  await expect(files.getByRole("row", { name: /^Better Dragons/ })).toBeVisible();
  await page.emulateMedia({ reducedMotion: "reduce" });
  const { violations } = await new AxeBuilder({ page }).withTags(["wcag2a", "wcag2aa", "wcag21a", "wcag21aa"]).analyze();
  expect(violations.map((v) => v.id)).toEqual([]);
  await page.setViewportSize({ width: 375, height: 800 });
  expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(0);
  await page.setViewportSize({ width: 1280, height: 800 });
  await ui.button("Leave out Better Dragons").click();

  await finish(ui, files);
  await expect(page.getByRole("table", { name: "Add-ons" }).getByRole("row", { name: /^Dragons/ })).toBeVisible();
  await expect(ui.text("Changes are waiting for the next restart")).toBeHidden();

  await ui.field("Link").fill("http://example.com/x.mcaddon");
  await expect(ui.text("Enter a link that begins with https://")).toBeVisible();
  await ui.field("Link").fill("https://example.com/x.mcaddon");
  await ui.button("Add from link").click();
  await expect(page.getByRole("table", { name: "Add-ons" }).getByRole("row", { name: /^Better Dragons/ })).toBeVisible();
});

test("adds downloaded files without a key", async ({ ui, page }) => {
  await deploy(ui);
  await openAddons(ui);
  await ui.link("Browse add-ons").click();
  await expect(ui.field("Server").locator("option:checked")).toHaveText("pocket");
  await expect(ui.button("Add to server")).toBeDisabled();
  await ui.field("File that you downloaded").setInputFiles({ ...addon([1, 2, 0]), name: "dragons.rar" });
  await expect(ui.text("Choose a .mcaddon, .mcpack or .zip file.")).toBeVisible();
  await ui.field("File that you downloaded").setInputFiles(addon([1, 2, 0]));
  await ui.field("Another file").setInputFiles({ name: "broken.zip", mimeType: "application/zip", buffer: zip("readme.txt", "Hello") });
  await ui.button("Add to server").click();
  await expect(ui.text(/manifest\.json/)).toBeVisible();
  const files = page.getByRole("list", { name: "Chosen files" });
  await expect(files.getByRole("listitem")).toHaveCount(1); // the good one is on the server
  await ui.button("Leave out broken.zip").click();
  await page.emulateMedia({ reducedMotion: "reduce" });
  const { violations } = await new AxeBuilder({ page }).withTags(["wcag2a", "wcag2aa", "wcag21a", "wcag21aa"]).analyze();
  expect(violations.map((v) => v.id)).toEqual([]);
  await ui.field("File that you downloaded").setInputFiles(addon([1, 3, 0]));
  await page.setViewportSize({ width: 375, height: 800 });
  expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(0);
  await page.setViewportSize({ width: 1280, height: 800 });
  await ui.button("Add to server").click();
  await expect(page.getByRole("table", { name: "Add-ons" }).getByRole("row", { name: /^Dragons/ })).toContainText("1.3.0");
});

test("lets an iPad choose add-on files", async ({ ui, page }) => {
  // Safari there hides files with an ending that it does not know.
  await page.addInitScript(() => {
    Object.defineProperty(navigator, "userAgent", { value: "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/26.0 Safari/605.1.15" });
    Object.defineProperty(navigator, "maxTouchPoints", { value: 5 });
  });
  await deploy(ui);
  await openAddons(ui);
  await expect(ui.field("File")).not.toHaveAttribute("accept");
  await ui.field("File").setInputFiles({ ...addon([1, 2, 0]), name: "dragons.rar" });
  await expect(ui.text("Choose a .mcaddon, .mcpack or .zip file.")).toBeVisible();
  await ui.field("File").setInputFiles(addon([1, 2, 0]));
  await ui.button("Upload and add").click();
  await expect(page.getByRole("table", { name: "Add-ons" }).getByRole("row", { name: /^Dragons/ })).toBeVisible();
});

test("takes a file that was opened with the app", async ({ ui, page }) => {
  // Stands in for the browser of an installed app.
  await page.addInitScript((data) => {
    const file = new File([Uint8Array.from(data)], "dragons.mcaddon");
    Object.defineProperty(window, "launchQueue", { value: { setConsumer: (open: (launch: object) => void) => open({ files: [{ getFile: async () => file }] }) } });
  }, [...addon([1, 2, 0]).buffer]);
  await ui.enter("/addons");
  await expect(page.getByRole("list", { name: "Chosen files" })).toContainText("dragons.mcaddon");
  await expect(ui.field("Server").locator("option:checked")).toHaveText("A new Bedrock server");
  await ui.button("Continue").click();
  const files = page.getByRole("table", { name: "Add-ons for the new server" });
  await expect(files.getByRole("row", { name: /^Dragons/ })).toBeVisible();
  await finish(ui, files);
  await expect(page.getByRole("table", { name: "Add-ons" }).getByRole("row", { name: /^Dragons/ })).toBeVisible();
});

const mcworld = { name: "island.mcworld", mimeType: "application/octet-stream", buffer: Buffer.alloc(300_000) };

/** Uploads a world from the Bedrock game, up to the last step. */
async function bringWorld(ui: Console) {
  await ui.field("Archive").setInputFiles(mcworld);
  await ui.button("Continue").click();
  await ui.button("Start upload").click();
  await expect(ui.heading("What was found")).toBeVisible();
  await expect(ui.text("Bedrock 1.26.60")).toBeVisible();
  await expect(ui.text("The owner of this world starts anew")).toBeVisible();
}

test("makes a server from a Bedrock world", async ({ ui, page }) => {
  await ui.enter("/import");
  await ui.field("Host").selectOption("host-a");
  await ui.choice(/^A whole server/).check();
  await ui.field("Archive").setInputFiles(mcworld);
  await expect(ui.text("A .mcworld file has only a world. Choose A world above.")).toBeVisible();
  await ui.choice(/^A world/).check();
  await bringWorld(ui);
  // Only what can open the world is offered, and the only one is chosen.
  await expect(ui.choice(/^Bedrock/)).toBeChecked();
  await expect(ui.choice(/^Paper/)).toHaveCount(0);
  await ui.field("Name").fill("island");
  await ui.check("Upgrade the world").check();
  await ui.check(/Minecraft EULA/).check();
  await ui.button("Import").click();
  await expect(ui.heading("island")).toBeVisible();
  await expect(ui.text("Bedrock 1.26.71.1 on host-a")).toBeVisible();
  await expect(ui.button("Restart")).toBeEnabled();
  await expect(page).toHaveURL(/\/servers\//);
});

test("replaces the world of a Bedrock server", async ({ ui, page }) => {
  await deploy(ui);
  await ui.tab("Customizations").click();
  await ui.link("Replace world").click();
  await expect(ui.heading("Replace the world of pocket")).toBeVisible();
  await expect(ui.choice(/^A whole server/)).toHaveCount(0);
  await bringWorld(ui);
  await expect(ui.field("Server").locator("option")).toHaveText(["Choose a server", /^pocket, Bedrock/]);
  await ui.check("Upgrade the world to Minecraft 1.26.71.1").check();
  await ui.button("Replace world").click();
  const dialog = page.getByRole("dialog");
  await expect(dialog).toContainText("inventories, positions of players and add-ons");
  await dialog.getByLabel("Type pocket to confirm").fill("pocket");
  await dialog.getByRole("button", { name: "Replace the world" }).click();
  await expect(ui.text("Everything is done.")).toBeVisible();
});

test("lets an iPad choose a Bedrock world", async ({ ui, page }) => {
  // The file picker there grays out everything when a field names a type that it does not know.
  await page.addInitScript(() => Object.defineProperty(navigator, "userAgent", { get: () => "Mozilla/5.0 (iPad; CPU OS 18_0 like Mac OS X)" }));
  await ui.enter("/import");
  await ui.choice(/^A world/).check();
  await expect(ui.field("Archive")).toBeVisible();
  await expect(ui.field("Archive")).not.toHaveAttribute("accept");
});
