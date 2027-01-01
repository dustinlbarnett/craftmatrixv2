import { expect, ids, test, type Console } from "./console";

async function addKey(ui: Console) {
  await ui.button("Add key").click();
  await ui.field("API key").fill("good-key");
  await ui.button("Check and save").click();
}

test("makes a server from a world on CurseForge", async ({ ui, page }) => {
  await ui.enter("/servers");
  await ui.link("Browse").click();
  await ui.link("Worlds").click();
  await addKey(ui);
  await expect(page.getByRole("list", { name: "Available worlds" }).getByRole("heading")).toHaveText(["The Lost Lighthouse", "Skyline City", "Dropper Classic"]);
  await ui.field("Search worlds").fill("skyline");
  await ui.button("Search").click();
  await ui.link("Choose Skyline City").click();

  await expect(ui.field("Version").locator("option")).toHaveText(["Skyline City 1.2, Minecraft 1.20.4", "Skyline City 1.1, Minecraft 1.20.4", "Skyline City 1.0, Minecraft 1.20.4 (not a .zip or .tar.gz)"]);
  await ui.field("Host").selectOption("host-b");
  await ui.field("Version").selectOption("2");
  await expect(ui.link("Open CurseForge")).toBeVisible();
  await expect(ui.button("Get this world")).toBeDisabled();
  await ui.field("Version").selectOption("3");
  await ui.button("Get this world").click();

  await expect(ui.heading("What was found")).toBeVisible();
  // It gets the version that the world is from, so nothing is upgraded.
  await expect(ui.choice(/^Paper 1.20.4/)).toBeChecked();
  await expect(ui.check("Upgrade the world")).toBeHidden();
  await ui.field("Name").fill("skyline");
  await ui.check(/Restart main-proxy when the server is ready/).check();
  await ui.check(/Minecraft EULA/).check();
  await ui.button("Import").click();
  await expect(ui.text("Everything is done.")).toBeVisible();
  await ui.open("/servers");
  await ui.link("skyline").click();
  await expect(ui.text(/^Paper 1.20.4 on host-b$/)).toBeVisible();
  await expect(ui.button("Restart")).toBeEnabled();
});

test("replaces the world of a server, after a backup", async ({ ui, page }) => {
  await ui.enter(`/servers/${ids.survival}`);
  await ui.button("More actions for survival").click();
  await page.getByRole("menuitem", { name: "Replace world" }).click();
  await expect(ui.heading("Replace the world of survival")).toBeVisible();
  await expect(ui.field("Host")).toBeDisabled();
  await expect(ui.choice(/A Velocity proxy/)).toBeHidden();
  await ui.link("Browse worlds").click();
  await addKey(ui);
  await ui.link("Choose Skyline City").click();
  await ui.button("Get this world").click();

  await expect(ui.choice(/A server you have/)).toBeChecked();
  await expect(ui.field("Server")).toHaveValue(ids.survival);
  await ui.button("Replace world").click();
  await expect(page.getByRole("dialog")).toBeHidden(); // the upgrade has to be accepted
  await ui.check(/^Upgrade the world to Minecraft/).check();
  await expect(ui.check(/Back up survival first/)).toBeChecked();
  await ui.button("Replace world").click();
  const dialog = page.getByRole("dialog");
  await expect(dialog).toContainText("inventories, positions of players and data packs");
  await dialog.getByRole("button", { name: "Replace the world" }).click();
  await expect(dialog.getByLabel("Type survival to confirm")).toBeFocused();
  await dialog.getByLabel("Type survival to confirm").fill("survival");
  await dialog.getByRole("button", { name: "Replace the world" }).click();

  await expect(ui.heading("Replace the world of survival")).toBeVisible();
  await expect(page.getByRole("list", { name: "Jobs" }).getByRole("listitem")).toHaveCount(2);
  await expect(ui.text("Everything is done.")).toBeVisible();
  await ui.open(`/servers/${ids.survival}/backups`);
  await expect(ui.text(/^Before a new world, /)).toBeVisible();
});

test("keeps the files when a server does not start with the new world", async ({ ui, page }) => {
  await ui.enter("/import");
  await ui.failNext("replace_world", "config_rolled_back");
  await ui.field("Host").selectOption("host-a");
  await ui.choice(/On the host/).check();
  await ui.choice(/world\.zip/).check();
  await ui.button("Continue").click();
  await ui.choice(/A server you have/).check();
  await ui.field("Server").selectOption(ids.lobby);
  await ui.check(/^Upgrade the world to Minecraft/).check();
  await ui.check(/Back up lobby first/).uncheck();
  await ui.button("Replace world").click();
  await expect(ui.text(/There will be no backup/)).toBeVisible();
  await page.getByLabel("Type lobby to confirm").fill("lobby");
  await ui.button("Replace the world").click();
  await expect(ui.text("Failed").first()).toBeVisible();
  await ui.open("/import");
  await expect(ui.text("Not finished yet")).toBeVisible();
});

test("brings in a downloaded world without a key", async ({ ui }) => {
  await ui.enter("/worlds");
  await expect(ui.link("Browse CurseForge")).toHaveAttribute("href", "https://www.curseforge.com/minecraft/worlds");
  await ui.field("File that you downloaded").setInputFiles({ name: "island.zip", mimeType: "application/zip", buffer: Buffer.from("a world") });
  await expect(ui.heading("Import")).toBeVisible();
  await expect(ui.text("island.zip")).toBeVisible();
  await ui.field("Host").selectOption("host-a");
  await ui.button("Continue").click();
  await expect(ui.heading("Upload island.zip")).toBeVisible();
  await expect(ui.button("Start upload")).toBeEnabled();
});
