import { type Console, expect, test } from "./console";

test("makes a server from a modpack", async ({ ui, page }) => {
  await ui.enter("/servers");
  await ui.link("Browse").click();
  await ui.link("Modpacks").click();
  const tiles = page.getByRole("list", { name: "Available modpacks" });
  await expect(tiles.getByRole("heading")).toHaveText(["Cobble Valley", "Hundred Nights", "Gearworks"]);
  await expect(ui.text(/only exist for Quilt are not listed/)).toBeVisible();
  await ui.field("Search modpacks").fill("cobble");
  await ui.button("Search").click();
  await ui.link("Choose Cobble Valley").click();

  // The newest version is for Quilt, so the one before it is chosen.
  await expect(ui.field("Version").locator("option")).toHaveText(["3.0 for Quilt 1.21.4 (cannot run here)", "2.0 for Fabric 1.21.4", "1.0 for Fabric 1.21.4"]);
  await expect(ui.field("Version")).toHaveValue("2.0");
  await ui.field("Name").fill("valley");
  await ui.button("Continue").click();

  await expect(ui.text("The server gets 3 mods. 1 mod only works in the game itself, so it is left out.")).toBeVisible();
  await ui.button("Continue").click();
  await expect(ui.text("Add the file of Handmade, or leave it out.")).toBeVisible();
  await ui.field("Handmade").setInputFiles({ name: "Handmade (1).jar", mimeType: "application/java-archive", buffer: Buffer.from("jar") });
  await expect(ui.text("All files are here")).toBeVisible();
  await page.getByRole("switch", { name: "Install Useful Library" }).click();
  await ui.button("Continue").click();

  await expect(ui.field("Memory")).toHaveValue("6144");
  await ui.field("Memory").fill("2048");
  await ui.check(/Restart main-proxy when the server is ready/).check();
  await ui.choice(/host-b/).check();
  await ui.button("Continue").click();
  await ui.field("Operators (optional)").fill("Steve");
  await ui.button("Continue").click();
  await expect(ui.text("Players need the same pack")).toBeVisible();
  await ui.check(/Minecraft EULA/).check();
  await ui.button("Deploy").click();
  await expect(ui.text("Everything is done.")).toBeVisible();
  await ui.open("/servers");
  await ui.link("valley").click();
  await expect(ui.button("Restart")).toBeEnabled();

  await ui.tab("Customizations").click();
  await ui.button("Mods").click();
  await expect(ui.text("Made from Cobble Valley 2.0")).toBeVisible();
  const table = page.getByRole("table", { name: "Installed mods" });
  await expect(table.getByRole("row", { name: /^Creatures Part of the modpack/ })).toContainText("Comes with the modpack");
  // Two from the pack, and the one that a Fabric server needs behind a proxy.
  await expect(table.getByRole("row")).toHaveCount(4);
  await ui.link("Settings").last().click();
  await expect(ui.text("Fabric 1.21.4 with version 0.20.1 of the loader")).toBeVisible();
  await expect(ui.button("Change version")).toBeHidden();
});

test("makes a NeoForge server from a modpack, and updates it", async ({ ui }) => {
  await ui.enter("/modpacks");
  await ui.link("Choose Gearworks").click();
  await expect(ui.field("Version").locator("option").nth(1)).toHaveText("2.0 for NeoForge 1.21.4");
  await ui.field("Version").selectOption("1.0");
  await ui.field("Name").fill("gears");
  await ui.button("Continue").click();
  await ui.button("Leave Handmade out").click();
  await ui.button("Continue").click();
  await ui.field("Memory").fill("2048");
  await ui.check(/Restart main-proxy when the server is ready/).check();
  await ui.choice(/host-b/).check();
  await ui.button("Continue").click();
  await ui.button("Continue").click();
  await ui.check(/Minecraft EULA/).check();
  await ui.button("Deploy").click();
  await expect(ui.text("Everything is done.")).toBeVisible();
  await ui.open("/servers");
  await ui.link("gears").click();
  await ui.tab("Settings").click();
  await expect(ui.text("NeoForge 1.21.4 with version 21.4.150 of the loader")).toBeVisible();
  await ui.link("Update modpack").click();
  await expect(ui.field("New version").locator("option")).toHaveText(["3.0 for Quilt 1.21.4 (cannot run here)", "2.0 for NeoForge 1.21.4"]);
  await ui.field("Warn players for").fill("0");
  await ui.button("Update to 2.0").click();
  await expect(ui.text("Everything is done.")).toBeVisible();
});

test("leaves out what cannot be downloaded, and asks for the CurseForge key", async ({ ui }) => {
  await ui.enter("/modpacks");
  await ui.field("Source").selectOption("CurseForge");
  await ui.button("Add key").click();
  await ui.field("API key").fill("good-key");
  await ui.button("Check and save").click();
  await ui.link("Choose Sky Factory Mock").click();
  await ui.field("Name").fill("sky");
  await ui.button("Continue").click();
  await ui.button("Leave Handmade out").click();
  await expect(ui.text("The server gets 2 mods.")).toBeVisible();
  await ui.button("Continue").click();
  await expect(ui.field("Memory")).toBeVisible();
});

const zip = (name: string) => ({ name, mimeType: "application/zip", buffer: Buffer.from("zip") });

test("makes a server from a server pack, without a key", async ({ ui, page }) => {
  await ui.enter("/modpacks");
  await expect(ui.link("Browse CurseForge")).toHaveAttribute("href", /curseforge\.com\/minecraft\/search\?class=modpacks/);
  await ui.field("Server pack that you downloaded").setInputFiles(zip("Better Mock Server Pack.zip"));
  await expect(ui.text("This server pack needs Forge 1.21.4, with version 54.1.0 of the loader.")).toBeVisible();
  await ui.field("Name").fill("better");
  await ui.button("Continue").click();
  await expect(ui.text("The server gets 2 mods.")).toBeVisible();
  await ui.button("Continue").click();
  await ui.field("Memory").fill("2048");
  await ui.check(/Restart main-proxy when the server is ready/).check();
  await ui.choice(/host-b/).check();
  await ui.button("Continue").click();
  await ui.button("Continue").click();
  await expect(ui.text(/the modpack that this server pack belongs to/)).toBeVisible();
  await ui.check(/Minecraft EULA/).check();
  await ui.button("Deploy").click();
  await expect(ui.text("Everything is done.")).toBeVisible();
  await ui.open("/servers");
  await ui.link("better").click();
  await ui.tab("Customizations").click();
  await ui.button("Mods").click();
  await expect(ui.text("Made from Better Mock Server Pack")).toBeVisible();
  await expect(page.getByRole("table", { name: "Installed mods" }).getByRole("row", { name: /^Creatures/ })).toContainText("Comes with the modpack");
});

test("asks what a server pack does not say, and refuses the file for players", async ({ ui }) => {
  await ui.enter("/modpacks");
  await ui.field("Server pack that you downloaded").setInputFiles(zip("client.zip"));
  await expect(ui.text(/This is the file for players/)).toBeVisible();
  await ui.link("Choose another file").click();
  await ui.field("Server pack that you downloaded").setInputFiles(zip("unknown.zip"));
  await expect(ui.field("Loader")).toHaveValue("forge");
  await ui.field("Name").fill("guess");
  await ui.field(/^Minecraft version/).fill("newest");
  await ui.button("Continue").click();
  await expect(ui.text("Enter the Minecraft version, such as 1.20.1.")).toBeVisible();
  await ui.field(/^Minecraft version/).fill("1.21.4");
  await ui.button("Continue").click();
  await expect(ui.text("The server gets 2 mods.")).toBeVisible();
});

test("only admins can use modpacks", async ({ ui }) => {
  await ui.enter("/servers", "operator");
  await expect(ui.heading("Servers")).toBeVisible();
  await expect(ui.link("Browse modpacks")).toBeHidden();
});

/** Makes the server valley from version 1.0 of Cobble Valley. */
async function deployValley(ui: Console) {
  await ui.enter("/browse/modpacks");
  await ui.link("Choose Cobble Valley").click();
  await ui.field("Version").selectOption("1.0");
  await ui.field("Name").fill("valley");
  await ui.button("Continue").click();
  await ui.button("Leave Handmade out").click();
  await ui.button("Continue").click();
  await ui.field("Memory").fill("2048");
  await ui.check(/Restart main-proxy when the server is ready/).check();
  await ui.choice(/host-b/).check();
  await ui.button("Continue").click();
  await ui.button("Continue").click();
  await ui.check(/Minecraft EULA/).check();
  await ui.button("Deploy").click();
  await expect(ui.text("Everything is done.")).toBeVisible();
}

test("moves a server to a newer version of its modpack", async ({ ui, page }) => {
  await deployValley(ui);

  await ui.open("/updates");
  const row = page.getByRole("table", { name: "Servers with updates" }).getByRole("row", { name: /^valley/ });
  await expect(row).toContainText("Modpack 2.0");
  await row.getByRole("link", { name: "Update the modpack of valley" }).click();
  await expect(ui.text("It runs Cobble Valley 1.0 now.")).toBeVisible();
  await expect(ui.field("New version").locator("option")).toHaveText(["3.0 for Quilt 1.21.4 (cannot run here)", "2.0 for Fabric 1.21.4"]);
  await expect(ui.text(/^1 mod gets another version and 1 mod is new\. 1 mod only works/)).toBeVisible();
  const mods = page.getByRole("table", { name: "Mods" });
  await expect(mods.getByRole("row", { name: /^Creatures/ })).toContainText("Other version");
  await expect(mods.getByRole("row", { name: /^Useful Library/ })).toContainText("New");
  // What was left out before stays left out.
  await expect(mods.getByRole("row", { name: /^Handmade This server does without it/ })).toBeVisible();
  await expect(mods.getByRole("switch", { name: "Install Handmade" })).not.toBeChecked();
  await expect(ui.text(/Old Maps\. The server loses it/)).toBeVisible();
  await ui.field("Warn players for").fill("0");
  await ui.button("Update to 2.0").click();
  await expect(ui.text("Everything is done.")).toBeVisible();

  await ui.open("/servers");
  await ui.link("valley").click();
  await ui.tab("Customizations").click();
  await ui.button("Mods").click();
  await expect(ui.text("Made from Cobble Valley 2.0")).toBeVisible();
  const installed = page.getByRole("table", { name: "Installed mods" });
  await expect(installed.getByRole("row", { name: /^Useful Library/ })).toBeVisible();
  await expect(installed.getByRole("row", { name: /^Old Maps/ })).toBeHidden();
  await ui.link("Update modpack").click();
  await expect(ui.text("No newer version can run on this server")).toBeVisible();
});

test("a friend updates the modpack of their own server", async ({ ui, page }) => {
  await deployValley(ui);
  await ui.open("/users");
  await ui.menu("Actions for friend", "Change role");
  await ui.field("Add a server").selectOption("valley");
  await ui.field("Role on valley").selectOption("Admin");
  await ui.button("Save").click();
  await expect(ui.row(/^friend .*valley \(Admin\)/)).toBeVisible();
  await page.context().clearCookies();

  await ui.enter("/updates", "friend");
  await ui.link("Update the modpack of valley").click();
  await expect(ui.text("It runs Cobble Valley 1.0 now.")).toBeVisible();
  await ui.field("Warn players for").fill("0");
  await ui.button("Update to 2.0").click();
  await expect(ui.text("Everything is done.")).toBeVisible();
});

test("updates a server with a newer server pack", async ({ ui, page }) => {
  await ui.enter("/modpacks");
  await ui.field("Server pack that you downloaded").setInputFiles(zip("Better Mock 1.0.zip"));
  await ui.field("Name").fill("better");
  await ui.button("Continue").click();
  await expect(ui.text("The server gets 2 mods.")).toBeVisible();
  await ui.button("Continue").click();
  await ui.field("Memory").fill("2048");
  await ui.check(/Restart main-proxy when the server is ready/).check();
  await ui.choice(/host-b/).check();
  await ui.button("Continue").click();
  await ui.button("Continue").click();
  await ui.check(/Minecraft EULA/).check();
  await ui.button("Deploy").click();
  await expect(ui.text("Everything is done.")).toBeVisible();

  await ui.open("/servers");
  await ui.link("better").click();
  await ui.tab("Settings").click();
  await ui.link("Update modpack").click();
  await expect(ui.text("Get the newer server pack first")).toBeVisible();
  await ui.field("Server pack that you downloaded").setInputFiles(zip("Better Mock 2.0.zip"));
  await expect(ui.text("1 mod gets another version and 1 mod stays the same.")).toBeVisible();
  await expect(page.getByRole("table", { name: "Mods" }).getByRole("row", { name: /^Creatures/ })).toContainText("Other version");
  await ui.field("Warn players for").fill("0");
  await ui.button("Update").click();
  await expect(ui.text("Everything is done.")).toBeVisible();
});
