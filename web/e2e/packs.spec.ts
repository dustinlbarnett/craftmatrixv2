import { expect, ids, test } from "./console";

const packs = `/servers/${ids.lobby}/packs`;
const zip = (name: string) => ({ name, mimeType: "application/zip", buffer: Buffer.from("PK mock") });

test("adds, updates, turns off and removes a data pack", async ({ ui, page }) => {
  await ui.enter(packs);
  await expect(ui.text("No data packs yet")).toBeVisible();
  await ui.field("Search data packs").fill("vein");
  await ui.button("Search").click();
  await ui.button("Choose version of VeinMiner").click();
  await ui.choice(/1\.0\.0/).check();
  await ui.button("Add").click();
  const row = page.getByRole("table", { name: "Data packs" }).getByRole("row", { name: /^VeinMiner/ });
  await expect(row).toContainText("1.0.0");
  await expect(page.getByRole("list", { name: "Search results" })).toContainText("Installed");

  await page.getByRole("switch", { name: "VeinMiner is on" }).click();
  await expect(page.getByRole("switch", { name: "VeinMiner is on" })).not.toBeChecked();
  await ui.button("Update VeinMiner to 1.1.0").click();
  await ui.button("Update").click();
  await expect(row).toContainText("Up to date");
  await expect(page.getByRole("switch", { name: "VeinMiner is on" })).not.toBeChecked();

  await ui.button("Remove VeinMiner").click();
  await ui.button("Remove data pack").click();
  await expect(ui.text("No data packs yet")).toBeVisible();
});

test("tells what a data pack needs, and takes a file", async ({ ui, page }) => {
  await ui.enter(packs);
  await ui.button("Choose version of Better Villages").click();
  await expect(page.getByRole("list", { name: "Also needed" })).toContainText("Terralith");
  await ui.button("Close").click();
  await ui.field("File").setInputFiles(zip("My pack.zip"));
  await ui.button("Upload and add").click();
  await expect(ui.row(/^My-pack\.zip/)).toBeVisible();
});

test("offers a resource pack, changes its options and removes it", async ({ ui }) => {
  await ui.enter(packs);
  await ui.button("Resource pack").click();
  await ui.button("Choose version of Fresh Animations").click();
  await ui.choice(/1\.0\.0/).check();
  await ui.button("Use at next restart").click();
  await expect(ui.text("The server will offer Fresh Animations 1.0.0.")).toBeVisible();
  await ui.check("Players must accept the pack").check();
  await ui.field(/^Message/).fill("Please take it");
  await ui.button("Save options").click();
  await expect(ui.button("Save options")).toBeDisabled();
  await ui.button("Restart now").click();
  await ui.dialog(/^Restart/).getByRole("button", { name: "Restart" }).click();
  await expect(ui.text("A change is waiting for the next restart")).toBeHidden();
  await expect(ui.link("Fresh Animations").first()).toBeVisible();
  await expect(ui.text("Please take it")).toBeVisible();

  await ui.button("Update to 1.1.0").click();
  await ui.button("Use and restart now").click();
  await ui.dialog(/^Restart/).getByRole("button", { name: "Restart" }).click();
  await expect(ui.button("Update to 1.1.0")).toBeHidden();

  await ui.button("Remove").click();
  await ui.button("Remove pack").click();
  await expect(ui.text("The server will stop offering a resource pack.")).toBeVisible();
});

test("offers an uploaded resource pack", async ({ ui }) => {
  await ui.enter(`${packs}?view=resource-pack`);
  await ui.field("File").setInputFiles(zip("ours.zip"));
  await ui.button("Upload and use").click();
  await expect(ui.text("The server will offer ours.zip.")).toBeVisible();
});

test("shows packs to a viewer, who cannot change them", async ({ ui }) => {
  await ui.enter(packs, "viewer");
  await expect(ui.text("No data packs yet")).toBeVisible();
  await expect(ui.heading("Browse data packs")).toBeHidden();
  await expect(ui.field("File")).toBeHidden();
});
