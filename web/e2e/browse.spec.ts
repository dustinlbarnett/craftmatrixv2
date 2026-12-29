import { expect, ids, test } from "./console";

const survival = `/servers/${ids.survival}`;

test("has a section for each kind, and opens on plugins", async ({ ui, page }) => {
  await ui.enter("/servers");
  await page.getByRole("navigation", { name: "Main" }).getByRole("link", { name: "Browse" }).click();
  await expect(ui.heading("Plugins")).toBeVisible();
  await expect(page.getByRole("navigation", { name: "Sections" }).getByRole("link")).toHaveText(["Plugins", "Mods", "Modpacks", "Data packs", "Resource packs", "Add-ons", "Worlds", "Servers"]);
  const found = (label: string) => page.getByRole("list", { name: `Available ${label}` }).getByRole("heading");
  await expect(found("plugins")).toHaveText(["LuckPerms", "ViaVersion", "ViaBackwards", "ExternalOnly"]);
  await ui.tab("Mods").click();
  await expect(found("mods")).toHaveText(["LuckPerms", "Lithium"]);
  await ui.tab("Data packs").click();
  await expect(found("data packs")).toHaveText(["VeinMiner", "Terralith", "Better Villages"]);
  await ui.tab("Resource packs").click();
  await expect(found("resource packs")).toHaveText(["Fresh Animations", "Better Leaves"]);
  await ui.tab("Modpacks").click();
  await expect(found("modpacks")).toHaveText(["Cobble Valley", "Hundred Nights"]);
  await ui.tab("Add-ons").click();
  await expect(ui.link("Browse MCPEDL")).toBeVisible();
  await ui.tab("Worlds").click();
  await expect(ui.link("Browse CurseForge")).toBeVisible();
  await ui.tab("Servers").click();
  await expect(found("servers")).toHaveText(["Nightfall Online", "Pebble Bay"]);
});

test("asks which server gets a plugin, and shows only what fits a chosen one", async ({ ui, page }) => {
  await ui.enter("/browse/plugins");
  await ui.field("Fits").selectOption("Any Velocity proxy");
  const tiles = page.getByRole("list", { name: "Available plugins" });
  await expect(tiles.getByRole("heading")).toHaveText(["LuckPerms", "ViaVersion", "ViaBackwards"]);
  await expect(ui.field("Minecraft version")).toBeHidden();
  await ui.button("Choose version of LuckPerms").click();
  await ui.dialog("Add LuckPerms").getByLabel("Server").selectOption(ids.lobby);
  await ui.button("Continue").click();
  await expect(ui.text(/^From Modrinth, for lobby, Paper/)).toBeVisible();
  await ui.button("Add at next restart").click();
  await expect(ui.text("LuckPerms goes to lobby")).toBeVisible();
  await expect(page.getByRole("dialog")).toBeHidden();

  await ui.field("Fits").selectOption(ids.lobby);
  await expect(tiles.getByRole("listitem").filter({ hasText: "LuckPerms" })).toContainText("Installed");
  await ui.button("Choose version of ViaVersion").click();
  await expect(ui.choice(/1\.1\.0/)).toBeChecked();
  await ui.button("Close").click();
  await ui.link("See what happened").click();
  await expect(page.getByRole("list", { name: "Waiting changes" })).toContainText("Install LuckPerms 1.1.0");
});

test("leads to the upload when only the author has the file", async ({ ui }) => {
  await ui.enter("/browse/plugins");
  await ui.field("Fits").selectOption(ids.survival);
  await ui.button("Choose version of ExternalOnly").click();
  await ui.link("Upload the file").click();
  await expect(ui.button("Upload and add")).toBeVisible();
});

test("says what a mod needs when no server can use it", async ({ ui }) => {
  await ui.enter("/browse/mods");
  await ui.button("Choose version of Lithium").click();
  await expect(ui.text("It needs a Fabric or Forge server.")).toBeVisible();
  await expect(ui.link("New server")).toHaveAttribute("href", "/deploy");
});

test("adds a data pack and a resource pack", async ({ ui, page }) => {
  await ui.enter("/browse/data-packs");
  await ui.button("Choose version of VeinMiner").click();
  await ui.dialog("Add VeinMiner").getByLabel("Server").selectOption(ids.survival);
  await ui.button("Continue").click();
  await ui.button("Add").click();
  await expect(ui.text(/^Data pack added/)).toBeVisible();
  await ui.tab("Resource packs").click();
  await ui.button("Choose version of Better Leaves").click();
  await ui.dialog("Add Better Leaves").getByLabel("Server").selectOption(ids.survival);
  await ui.button("Continue").click();
  await ui.button(/^Use( at next restart)?$/).click();
  await expect(ui.text("Better Leaves goes to survival")).toBeVisible();
  await ui.open(`${survival}/packs`);
  await expect(page.getByRole("table", { name: "Data packs" })).toContainText("VeinMiner");
});

test("makes a server with the mods of a listed one", async ({ ui }) => {
  await ui.enter("/browse/servers");
  await ui.field("Search servers").fill("pebble");
  await ui.button("Search").click();
  await ui.link("Choose Pebble Bay").click();
  await expect(ui.field("Version")).toHaveValue("2.0");
  await ui.link("Cancel").click();
  await expect(ui.heading("Servers")).toBeVisible();
  await expect(ui.link("Import a whole server")).toHaveAttribute("href", "/import?content=server");
});

test("old addresses still work, and only admins can browse", async ({ ui, page }) => {
  await ui.enter("/worlds");
  await expect(page).toHaveURL(/\/browse\/worlds/);
  await ui.signIn("operator");
  await ui.open("/browse/plugins");
  await expect(ui.text("This page needs the admin role")).toBeVisible();
  await expect(ui.link("Browse")).toBeHidden();
});
