import { expect, ids, test } from "./console";

const survival = `/servers/${ids.survival}`;

test("has a section for each kind, by the edition that can use it", async ({ ui, page }) => {
  await ui.enter("/servers");
  await page.getByRole("navigation", { name: "Main" }).getByRole("link", { name: "Browse" }).click();
  await expect(page.getByRole("list", { name: "Java only" }).getByRole("link", { name: "Resource packs" })).toBeVisible();
  await expect(page.getByRole("list", { name: "Bedrock only" }).getByRole("link")).toHaveCount(5);
  await page.getByRole("list", { name: "Java and Bedrock" }).getByRole("link", { name: "Plugins" }).click();
  await expect(ui.heading("Plugins")).toBeVisible();
  const tabs = page.getByRole("navigation", { name: "Sections" }).getByRole("link");
  const found = (label: string) => page.getByRole("list", { name: `Available ${label}` }).getByRole("heading");
  await expect(ui.button("Java and Bedrock")).toHaveAttribute("aria-pressed", "true");
  await expect(tabs).toHaveText(["Plugins", "Server-side mods", "Server-side modpacks", "Data packs", "Worlds"]);
  await expect(found("plugins")).toHaveText(["LuckPerms", "ViaVersion", "ViaBackwards", "ExternalOnly"]);
  await ui.tab("Server-side mods").click();
  await expect(found("mods")).toHaveText(["LuckPerms", "Lithium", "Voices Nearby"]);
  await ui.tab("Server-side modpacks").click();
  await expect(found("modpacks")).toHaveText(["Quiet Hours"]);
  await ui.tab("Data packs").click();
  await expect(found("data packs")).toHaveText(["VeinMiner", "Terralith", "Better Villages"]);
  await ui.tab("Worlds").click();
  await expect(ui.link("Browse CurseForge")).toBeVisible();

  await ui.button("Java only").click();
  await expect(tabs).toHaveText(["Mods", "Modpacks", "Servers", "Resource packs", "Shaders", "Skins", "Customization", "Mod add-ons"]);
  await expect(found("mods")).toHaveText(["Mighty Machines"]);
  await ui.tab("Modpacks").click();
  await expect(found("modpacks")).toHaveText(["Cobble Valley", "Hundred Nights", "Gearworks"]);
  await ui.tab("Servers").click();
  await expect(found("servers")).toHaveText(["Nightfall Online", "Pebble Bay"]);
  await ui.tab("Resource packs").click();
  await expect(found("resource packs")).toHaveText(["Fresh Animations", "Better Leaves"]);

  await ui.button("Bedrock only").click();
  await expect(tabs).toHaveText(["Add-ons", "Worlds", "Texture packs", "Scripts", "Skins"]);
  await expect(ui.heading("Bedrock add-ons")).toBeVisible();
});

test("keeps the search after Back and in another section", async ({ ui, page }) => {
  await ui.enter("/browse/modpacks");
  await ui.field("Search modpacks").fill("cobble");
  await ui.field("Minecraft version").fill("1.21.4");
  await ui.button("Search").click();
  const found = page.getByRole("list", { name: "Search results" }).getByRole("heading");
  await expect(found).toHaveText(["Cobble Valley"]);
  await ui.link("Choose Cobble Valley").click();
  await expect(page.getByRole("main").getByRole("link", { name: "Cobble Valley", exact: true }).and(page.locator(":not(li *)"))).toBeVisible();
  await page.goBack();
  await expect(ui.field("Search modpacks")).toHaveValue("cobble");
  await expect(ui.field("Minecraft version")).toHaveValue("1.21.4");
  await expect(found).toHaveText(["Cobble Valley"]);
  await ui.tab("Mods").click();
  await expect(ui.field("Search mods")).toHaveValue("");
  await ui.tab("Modpacks").click();
  await expect(ui.field("Search modpacks")).toHaveValue("cobble");
});

test("goes back to the same place in the results", async ({ ui, page }) => {
  await page.setViewportSize({ width: 390, height: 664 });
  await ui.enter("/browse/modpacks");
  const last = page.getByRole("link", { name: /^Choose / }).last();
  await last.scrollIntoViewIfNeeded();
  const top = await page.evaluate(() => scrollY);
  expect(top).toBeGreaterThan(300);
  await last.click();
  await expect(ui.heading("New server from a modpack")).toBeVisible();
  await page.goBack();
  await expect.poll(() => page.evaluate(() => scrollY)).toBeGreaterThan(top - 60);
});

test("marks what players must install in their own game", async ({ ui, page }) => {
  const tile = (name: string) => page.getByRole("listitem").filter({ has: page.getByRole("heading", { name, exact: true }) });
  await ui.enter("/browse/mods");
  await expect(tile("Mighty Machines")).toContainText("Players must install Fabric, Forge or NeoForge and this mod");
  await page.getByRole("link", { name: "Server-side mods" }).click();
  await expect(tile("Lithium")).toContainText("Players install nothing");
  await expect(tile("Voices Nearby")).toContainText("Players can join without it, and get more with it");
  await ui.open("/browse/modpacks");
  await expect(tile("Cobble Valley")).toContainText("Players must install this modpack for Fabric");
  await ui.open("/browse/shaders");
  await expect(tile("Complementary")).toContainText("Players must install Iris or OptiFine and this shader");
  await expect(tile("Potato Light")).toContainText("Players must install a shader loader, such as Iris, and this shader");
});

test("leads to every category of Planet Minecraft", async ({ ui, page }) => {
  const at = (path: string) => `https://www.planetminecraft.com/${path}`;
  const link = ui.link("Browse Planet Minecraft");
  const category = ui.field("Category on Planet Minecraft");
  await ui.enter("/browse/data-packs");
  await expect(ui.link("Look for data packs on Planet Minecraft too")).toHaveAttribute("href", at("data-packs/"));
  await category.selectOption("Crafting recipe");
  await expect(link).toHaveAttribute("href", at("data-packs/crafting-recipe/"));
  await ui.open("/browse/worlds");
  await category.selectOption("Challenge and adventure");
  await expect(link).toHaveAttribute("href", at("projects/challenge-adventure/?platform=1&share=world_link"));
  await ui.open("/browse/addons");
  await expect(link).toHaveAttribute("href", at("mods/?op1=128"));
  await ui.open("/browse/skins");
  const part = (title: string) => page.getByRole("region", { name: title }).getByRole("link", { name: "Browse Planet Minecraft" });
  await expect(part("Player skins on Planet Minecraft")).toHaveAttribute("href", at("skins/?op1=1"));
  await expect(part("Mob skins on Planet Minecraft")).toHaveAttribute("href", at("mob-skins/"));
});

test("leads to every category of MCPEDL", async ({ ui }) => {
  await ui.enter("/browse/bedrock-worlds");
  await expect(ui.link("Browse MCPEDL")).toHaveAttribute("href", "https://mcpedl.com/maps/");
  await ui.field("Category").selectOption("Parkour");
  await expect(ui.link("Browse MCPEDL")).toHaveAttribute("href", "https://mcpedl.com/maps/parkour/");
  await ui.button("Add key").click();
  await ui.field("API key").fill("good-key");
  await ui.button("Check and save").click();
  await expect(ui.link("Look on MCPEDL too, in Parkour")).toHaveAttribute("href", "https://mcpedl.com/maps/parkour/");
  await ui.open("/browse/addons");
  await ui.field("Category on CurseForge and MCPEDL").selectOption("PvP");
  await expect(ui.link("Browse MCPEDL")).toHaveAttribute("href", "https://mcpedl.com/addons/texture-packs/pvp/");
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
  await ui.enter("/browse/server-mods");
  await ui.button("Choose version of Lithium").click();
  await expect(ui.text("It needs a Fabric, Forge or NeoForge server.")).toBeVisible();
  await expect(ui.link("New server")).toHaveAttribute("href", "/deploy");
});

test("adds a data pack and a resource pack", async ({ ui, page }) => {
  await ui.enter("/browse/data-packs");
  await ui.button("Choose version of VeinMiner").click();
  await ui.dialog("Add VeinMiner").getByLabel("Server").selectOption(ids.survival);
  await ui.button("Continue").click();
  await ui.button("Add").click();
  await expect(ui.text(/^Data pack added/)).toBeVisible();
  await ui.open("/browse/resource-packs");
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

test("leads to the pages of shaders, by every category of the sites", async ({ ui, page }) => {
  await ui.enter("/browse/shaders");
  const names = page.getByRole("list", { name: "Available shaders" }).getByRole("heading");
  await expect(names).toHaveText(["Complementary", "Potato Light"]);
  await expect(ui.link("Open page of Complementary")).toHaveAttribute("href", /mock-complementary$/);
  await expect(ui.field("Category").locator("optgroup")).toHaveCount(2);
  await ui.field("Category").selectOption("Bloom");
  await expect(names).toHaveText(["Complementary"]);
  // Both sites have this one, and without a key only one of them answers.
  await ui.field("Category").selectOption("Fantasy");
  await expect(ui.link("Open Fantasy on CurseForge")).toHaveAttribute("href", "https://www.curseforge.com/minecraft/search?categories=fantasy&class=shaders");
  // This one does not exist there.
  await ui.field("Category").selectOption("Bloom");
  await ui.field("Source").selectOption("CurseForge");
  await expect(ui.field("Category")).toHaveValue("");
  await expect(ui.field("Category").getByRole("option")).toHaveText(["All categories", "Fantasy", "Realistic", "Vanilla-like"]);
});

test("leads to a category on CurseForge without a key, and searches it with one", async ({ ui, page }) => {
  await ui.enter("/browse/customization");
  await expect(ui.link("Browse CurseForge")).toHaveAttribute("href", /minecraft\/search\?class=customization$/);
  await ui.field("Category").selectOption("Recipes");
  await expect(ui.link("Browse CurseForge")).toHaveAttribute("href", /categories=recipes&class=customization$/);
  await ui.button("Add key").click();
  await ui.field("API key").fill("good-key");
  await ui.button("Check and save").click();
  await expect(page.getByRole("list", { name: "Available customizations" }).getByRole("heading")).toHaveText(["Better Recipes"]);
  await ui.open("/browse/bedrock-skins");
  await expect(page.getByRole("list", { name: "Available Bedrock skins" }).getByRole("heading")).toHaveText(["Knights"]);
  // Only CurseForge has skyblock packs, so no other site is asked.
  await ui.open("/browse/modpacks");
  await ui.field("Category").selectOption("Skyblock");
  await expect(page.getByRole("list", { name: "Available modpacks" }).getByRole("heading")).toHaveText(["Sky Factory Mock"]);
  await expect(ui.text("has no such category")).toBeHidden();
});

test("filters servers, and opens a category of worlds on CurseForge", async ({ ui, page }) => {
  await ui.enter("/browse/servers");
  await ui.field("Category").selectOption("SMP");
  await expect(page.getByRole("list", { name: "Available servers" }).getByRole("heading")).toHaveText(["Pebble Bay"]);
  await ui.open("/browse/worlds");
  await ui.field("Category on CurseForge").selectOption("Parkour");
  await expect(ui.link("Browse CurseForge")).toHaveAttribute("href", /categories=parkour&class=worlds$/);
});
