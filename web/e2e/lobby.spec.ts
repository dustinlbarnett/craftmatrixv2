import { expect, ids, test } from "./console";

const portals = `/servers/${ids.lobby}/portals`;

test("turns on portals and chooses where they lead", async ({ ui, page }) => {
  await ui.enter(`/servers/${ids.lobby}`);
  await ui.tab("Portals").click();
  await ui.button("Turn on portals").click();
  await ui.check(/^Restart lobby now/).uncheck();
  await ui.button("Turn on").click();
  await expect(ui.text("The portals are there after the next restart")).toBeVisible();
  await ui.button("Restart now").click();
  await page.getByRole("dialog").getByRole("button", { name: /^Restart/ }).click();
  await expect(ui.row(/^survival Spot 1 Open/)).toBeVisible();
  await expect(ui.text("/portals add")).toBeVisible();

  const wanted = page.getByRole("switch", { name: "Portal to survival" });
  await wanted.click();
  await expect(ui.row(/^survival None wanted None/)).toBeVisible();
  await wanted.click();
  await expect(ui.row(/^survival Spot 1 Open/)).toBeVisible();

  await ui.open(`/servers/${ids.lobby}/plugins`);
  await expect(ui.row(/^CraftMatrix Lobby Part of CraftMatrix/)).toBeVisible();
  await ui.open(portals);
  await ui.button("Turn off portals").click();
  await ui.button("Turn off").click();
  await expect(ui.text("There are none now.")).toBeVisible();
});

test("shows portals to a viewer, who cannot change them", async ({ ui }) => {
  await ui.enter(portals, "viewer");
  await expect(ui.text("There are none now.")).toBeVisible();
  await expect(ui.button("Turn on portals")).toHaveCount(0);
  await ui.open(`/servers/${ids.proxy}`);
  await expect(ui.tab("Servers")).toBeVisible();
  await expect(ui.tab("Portals")).toHaveCount(0);
});
