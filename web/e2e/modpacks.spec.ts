import { expect, test } from "./console";

test("makes a server from a modpack", async ({ ui, page }) => {
  await ui.enter("/servers");
  await ui.link("Browse modpacks").click();
  const tiles = page.getByRole("list", { name: "Available modpacks" });
  await expect(tiles.getByRole("heading")).toHaveText(["Cobble Valley", "Hundred Nights"]);
  await expect(ui.text(/only exist for NeoForge or Quilt are not listed/)).toBeVisible();
  await ui.field("Search modpacks").fill("cobble");
  await ui.button("Search").click();
  await ui.link("Choose Cobble Valley").click();

  // The newest version is for NeoForge, so the one before it is chosen.
  await expect(ui.field("Version").locator("option")).toHaveText(["3.0 for NeoForge 1.21.4 (cannot run here)", "2.0 for Fabric 1.21.4", "1.0 for Fabric 1.21.4"]);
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

  await ui.link("Mods").click();
  await expect(ui.text("Made from Cobble Valley 2.0")).toBeVisible();
  const table = page.getByRole("table", { name: "Installed mods" });
  await expect(table.getByRole("row", { name: /^Creatures Part of the modpack/ })).toContainText("Fixed by the modpack");
  // Two from the pack, and the one that a Fabric server needs behind a proxy.
  await expect(table.getByRole("row")).toHaveCount(4);
  await ui.link("Settings").last().click();
  await expect(ui.text("Fabric 1.21.4 with version 0.20.1 of the loader")).toBeVisible();
  await expect(ui.button("Change version")).toBeHidden();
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

test("only admins can use modpacks", async ({ ui }) => {
  await ui.enter("/servers", "operator");
  await expect(ui.heading("Servers")).toBeVisible();
  await expect(ui.link("Browse modpacks")).toBeHidden();
});
