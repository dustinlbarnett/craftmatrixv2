import { expect, test } from "./console";

test("shows the version under the name, also on a phone", async ({ ui, page }) => {
  await ui.enter("/servers", "viewer");
  await ui.link("Version 0.1.0-mock").click();
  await expect(ui.heading("About CraftMatrix")).toBeVisible();
  await page.setViewportSize({ width: 375, height: 800 });
  await ui.open("/servers");
  await ui.button("Open menu").click();
  await ui.link("Version 0.1.0-mock").click();
  await expect(ui.heading("About CraftMatrix")).toBeVisible();
  await expect(ui.dialog("Menu")).toBeHidden();
});

test("shows the versions and the licenses to everyone", async ({ ui, page }) => {
  await ui.enter("/servers", "viewer");
  await ui.menu("Account: viewer", "About CraftMatrix");
  await expect(ui.heading("About CraftMatrix")).toBeVisible();
  await expect(page.getByRole("definition").filter({ hasText: "0.1.0-mock" })).toBeVisible();
  await expect(ui.link("Version 0.2.0 is available")).toHaveAttribute("href", "/updates");
  await expect(page.getByRole("list", { name: "Host agents" }).getByRole("listitem").filter({ hasText: "host-a" })).toContainText("0.1.0-mock");

  const popup = page.waitForEvent("popup");
  await ui.link("Open source licenses").click();
  const licenses = await popup;
  // CraftMatrix, and one from the console's packages, its fonts, the Go modules and the images.
  for (const [name, text] of [[/^CraftMatrix AGPL-3.0/, "GNU AFFERO GENERAL PUBLIC LICENSE"], [/^react 19/, "Meta Platforms"], [/jetbrains-mono .*OFL-1.1/, "SIL OPEN FONT LICENSE"], [/riverqueue\/river v.*MPL-2.0/, "Mozilla Public License"], [/^BusyBox.*GPL-2.0/, "GNU GENERAL PUBLIC LICENSE"]] as const) {
    const entry = licenses.locator("details").filter({ has: licenses.locator("summary", { hasText: name }) });
    await entry.locator("summary").click();
    await expect(entry.locator("pre")).toContainText(text);
    await expect(entry.getByRole("link").first()).toBeVisible();
  }
});
