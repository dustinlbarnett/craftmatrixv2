import { expect, ids, test } from "./console";

const settings = `/servers/${ids.lobby}/settings`;

test("protects a server and ends that", async ({ ui, page }) => {
  await ui.enter(settings);
  await expect(ui.text("Everyone can change the world.")).toBeVisible();
  await ui.button("Protect server").click();
  await ui.check(/^Restart lobby now/).uncheck();
  await ui.button("Protect").click();
  await expect(ui.text("The server is protected after the next restart")).toBeVisible();
  await ui.button("Restart now").click();
  await page.getByRole("dialog").getByRole("button", { name: /^Restart/ }).click();
  await expect(page.getByText("Protected", { exact: true })).toBeVisible();

  // It is no lobby because of that.
  await ui.open(`/servers/${ids.lobby}/portals`);
  await expect(ui.button("Turn on portals")).toBeVisible();
  await ui.open(`/servers/${ids.lobby}/plugins`);
  await expect(ui.row(/^CraftMatrix Protect Part of CraftMatrix/)).toBeVisible();

  await ui.open(settings);
  await ui.button("End protection").click();
  await page.getByRole("dialog").getByRole("button", { name: "End protection" }).click();
  await expect(ui.text("Everyone can change the world.")).toBeVisible();
});

test("does not offer it for a proxy or to an operator of the console", async ({ ui }) => {
  await ui.enter(`/servers/${ids.proxy}/settings`);
  await expect(ui.heading("Settings")).toBeVisible();
  await expect(ui.text("Protect this server")).toHaveCount(0);
  await ui.enter(`/servers/${ids.lobby}`, "operator");
  await expect(ui.tab("Players")).toBeVisible();
  await expect(ui.tab("Settings")).toHaveCount(0);
});
