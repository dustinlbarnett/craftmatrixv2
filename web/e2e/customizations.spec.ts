import { expect, ids, test } from "./console";

const lobby = `/servers/${ids.lobby}`;

test("shows each kind on a Java server, and leads to where more are added", async ({ ui, page }) => {
  await ui.enter(lobby);
  await ui.tab("Customizations").click();
  const kind = (name: string) => page.getByRole("region", { name, exact: true });
  await expect(kind("Data packs")).toContainText("No data packs yet");
  await expect(kind("Resource pack")).toContainText("No resource pack yet");
  await expect(kind("World").getByRole("link", { name: "Replace world" })).toHaveAttribute("href", `/browse/worlds?server=${ids.lobby}`);

  await ui.link("Add plugins").click();
  await expect(ui.tab("Customizations")).toHaveAttribute("aria-current", "page");
  await expect(kind("Browse plugins")).toBeFocused();
  await expect(ui.heading("Browse plugins")).toBeInViewport();
  await ui.button("Choose version of ViaVersion").click();
  await ui.button("Add at next restart").click();
  await expect(page.getByRole("dialog")).toBeHidden();

  await ui.button("All").click();
  await ui.link("Add data packs").click();
  await expect(kind("Browse data packs")).toBeFocused();
  await ui.button("Choose version of VeinMiner").click();
  await ui.choice(/1\.0\.0/).check();
  await ui.button("Add").click();
  await expect(page.getByRole("dialog")).toBeHidden();

  await ui.button("All").click();
  await ui.link("Add resource pack").click();
  await expect(kind("Browse resource packs")).toBeFocused();
  await ui.button("Choose version of Fresh Animations").click();
  await ui.button("Use at next restart").click();
  await expect(page.getByRole("dialog")).toBeHidden();

  await ui.tab("Customizations").click();
  await expect(kind("Plugins").getByRole("listitem").filter({ hasText: "ViaVersion" })).toContainText("Added at the next restart");
  await expect(kind("Data packs").getByRole("listitem").filter({ hasText: "VeinMiner" })).toContainText("1.1.0 available");
  await expect(kind("Resource pack").getByRole("listitem")).toContainText("Fresh Animations");
  await expect(ui.link("Change resource pack")).toBeVisible();
  await ui.button("Restart now").click();
  await ui.dialog(/^Restart/).getByRole("button", { name: "Restart" }).click();
  await expect(ui.text("Added at the next restart")).toHaveCount(0);
  await expect(kind("Plugins")).toContainText("ViaVersion");
});

test("shows a viewer what is there, without ways to add", async ({ ui }) => {
  await ui.enter(`${lobby}/customizations`, "viewer");
  await expect(ui.text("No data packs yet")).toBeVisible();
  await expect(ui.link(/^(Add|Replace) /)).toHaveCount(0);
});

test("keeps plugins of a proxy on a tab of their own", async ({ ui }) => {
  await ui.enter(`/servers/${ids.proxy}`);
  await expect(ui.tab("Customizations")).toBeHidden();
  await ui.tab("Plugins").click();
  await expect(ui.heading("Browse plugins")).toBeVisible();
  await expect(ui.button("Data packs")).toBeHidden();
});
