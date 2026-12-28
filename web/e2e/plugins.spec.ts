import { expect, ids, test } from "./console";

const plugins = `/servers/${ids.lobby}/plugins`;

test("finds a plugin, adds what it needs and restarts", async ({ ui, page }) => {
  await ui.enter(plugins);
  await ui.field("Search plugins").fill("via");
  await ui.button("Search").click();
  await ui.button("Choose version of ViaBackwards").click();
  await ui.choice(/1\.0\.0/).check();
  await expect(page.getByRole("list", { name: "Also added" })).toContainText("ViaVersion 1.1.0");
  await ui.button("Add and restart now").click();
  await ui.dialog(/^Restart/).getByRole("button", { name: "Restart" }).click();
  const table = page.getByRole("table", { name: "Installed plugins" });
  await expect(table.getByRole("row", { name: /^ViaBackwards/ })).toBeVisible();
  await expect(table.getByRole("row", { name: /^ViaVersion Needed by ViaBackwards/ })).toBeVisible();
  await expect(ui.text("Changes are waiting for the next restart")).toBeHidden();

  // An update waits for the next restart.
  await ui.button("Update ViaBackwards to 1.1.0").click();
  await ui.button("Add at next restart").click();
  await expect(page.getByRole("list", { name: "Waiting changes" })).toContainText("Update ViaBackwards from 1.0.0 to 1.1.0");
  await ui.button("Restart now").click();
  await ui.dialog(/^Restart lobby/).getByRole("button", { name: "Restart" }).click();
  await expect(ui.text("Changes are waiting for the next restart")).toBeHidden();

  await ui.button("Remove ViaVersion").click();
  await expect(ui.text("ViaBackwards will not work without it.")).toBeVisible();
  await ui.button("Cancel").click();
  await page.getByRole("switch", { name: "ViaBackwards is on" }).click();
  await expect(page.getByRole("list", { name: "Waiting changes" })).toContainText("Turn off ViaBackwards");
  await ui.button("Drop them").click();
  await expect(ui.text("Changes are waiting for the next restart")).toBeHidden();
});

test("browses without a search, by category and order", async ({ ui, page }) => {
  await ui.enter(plugins);
  const tiles = page.getByRole("list", { name: "Available plugins" });
  const names = tiles.getByRole("link");
  // ExternalOnly has no picture, and shows its first letter instead.
  await expect(tiles.locator("img")).toHaveCount(3);
  await expect.poll(() => tiles.locator("img").evaluateAll((all) => all.every((i) => (i as HTMLImageElement).naturalWidth > 0))).toBe(true);
  await expect(tiles.getByRole("listitem").filter({ hasText: "ExternalOnly" }).getByText("E", { exact: true })).toBeVisible();
  await expect(names).toHaveText(["LuckPerms", "ViaVersion", "ViaBackwards", "ExternalOnly"]);
  await expect(ui.text("CurseForge is not included, because")).toBeVisible();
  await ui.field("Sort by").selectOption("Last updated");
  await expect(names).toHaveText(["ViaVersion", "ViaBackwards", "ExternalOnly", "LuckPerms"]);
  await ui.field("Category").selectOption("Gameplay");
  await expect(names).toHaveText(["ViaVersion", "ViaBackwards"]);
  await ui.field("Source").selectOption("Modrinth");
  await expect(ui.text("No plugin matches")).toBeVisible();
  await ui.field("Source").selectOption("All sources");
  await ui.button("Choose version of ViaVersion").click();
  await ui.button("Add at next restart").click();
  await expect(tiles.getByRole("listitem").filter({ hasText: "ViaVersion" })).toContainText("Installed");

  // A search starts with the best match, and clearing it goes back to browsing.
  await ui.field("Category").selectOption("All categories");
  await ui.field("Search plugins").fill("perm");
  await ui.button("Search").click();
  await expect(ui.field("Sort by")).toHaveValue("relevance");
  await expect(page.getByRole("list", { name: "Search results" }).getByRole("link")).toHaveText(["LuckPerms"]);
  await ui.field("Search plugins").fill("");
  await expect(names).toHaveCount(4);
});

test("asks for the CurseForge key and goes on where it was", async ({ ui }) => {
  await ui.enter(plugins);
  await ui.field("Search plugins").fill("world");
  await ui.field("Source").selectOption("CurseForge");
  await ui.button("Search").click();
  await expect(ui.link("Browse CurseForge")).toHaveAttribute("href", /class=bukkit-plugins$/);
  await ui.button("Add key").click();
  await ui.field("API key").fill("bad-key");
  await expect(ui.text(/60 characters. This has 7/)).toBeVisible();
  await ui.button("Check and save").click();
  await expect(ui.dialog(/^Search CurseForge/).getByRole("alert")).toBeVisible();
  await ui.field("API key").fill("good-key");
  await ui.button("Check and save").click();
  await expect(ui.link("WorldEdit")).toBeVisible();
});

test("names a source without a key when searching everywhere", async ({ ui }) => {
  await ui.enter(plugins);
  await ui.field("Search plugins").fill("perm");
  await ui.button("Search").click();
  await expect(ui.link("LuckPerms")).toBeVisible();
  await expect(ui.text("CurseForge is not included")).toBeVisible();
});

test("leads to the author's page, and takes the file as an upload", async ({ ui, page }) => {
  await ui.enter(plugins);
  await ui.field("Search plugins").fill("external");
  await ui.button("Search").click();
  await ui.button("Choose version of ExternalOnly").click();
  await expect(ui.link("Open its page")).toHaveAttribute("href", /example\.invalid/);
  await expect(ui.button("Add at next restart")).toBeHidden();
  await ui.button("Close").click();
  await ui.field("File").setInputFiles({ name: "ExternalOnly.jar", mimeType: "application/java-archive", buffer: Buffer.from("jar") });
  await ui.button("Upload and add").click();
  await expect(page.getByRole("list", { name: "Waiting changes" })).toContainText("Install ExternalOnly.jar");
});

test("shows plugins that kept a server from starting", async ({ ui }) => {
  await ui.enter(plugins);
  await ui.field("Search plugins").fill("perm");
  await ui.button("Search").click();
  await ui.button("Choose version of LuckPerms").click();
  await ui.failNext("sync_plugins", "config_rolled_back");
  await ui.button("Add and restart now").click();
  await ui.dialog(/^Restart/).getByRole("button", { name: "Restart" }).click();
  await expect(ui.text("The last change did not work, so the earlier files are back")).toBeVisible();
});
