import { devices } from "@playwright/test";
import { expect, ids, test } from "./console";

test("shows problems as they come and go", async ({ ui, page }) => {
  await ui.enter("/alerts", "viewer");
  const open = page.getByRole("list", { name: "Open problems" });
  await expect(open).toContainText("High memory use on host-a");
  await expect(ui.row(/survival has crashed/)).toBeVisible();
  await expect(ui.heading("Discord")).toBeHidden();
  await expect(ui.heading("When to warn about performance")).toBeHidden();
  await ui.hostStatus(ids.hostB, "offline");
  await expect(open).toContainText("host-b is offline");
  await ui.hostStatus(ids.hostB, "online");
  await expect(open).not.toContainText("host-b is offline");
  await expect(ui.row(/host-b is offline/)).toBeVisible();
});

test("shows a problem in the menu and on the host it is about", async ({ ui }) => {
  await ui.enter(`/hosts/${ids.hostA}`, "viewer");
  await expect(ui.link("Alerts 1")).toBeVisible();
  await expect(ui.text("High memory use on host-a")).toBeVisible();
  await ui.open(`/hosts/${ids.hostB}`);
  await expect(ui.heading("host-b")).toBeVisible();
  await expect(ui.text("High memory use on host-a")).toBeHidden();
});

test("adds a Discord channel and changes the limits", async ({ ui, page }) => {
  await ui.enter("/alerts");
  await ui.button("Add channel").click();
  await ui.field("Webhook address").fill("https://discord.com/api/webhooks/1/wrong");
  await ui.field("Name").fill("ops");
  await ui.check("Performance").uncheck();
  await ui.button("Send a message and save").click();
  await expect(ui.text(/Discord does not know this webhook/)).toBeVisible();
  await ui.field("Webhook address").fill("https://discord.com/api/webhooks/1/right");
  await ui.button("Send a message and save").click();
  const list = page.getByRole("list", { name: "Discord channels" });
  await expect(list).toContainText("Only offline and failures");
  await ui.button("Test ops").click();
  await expect(ui.text("A test is on its way to ops")).toBeVisible();
  await ui.button("Remove ops").click();
  await ui.button("Stop alerts").click();
  await expect(ui.text("No Discord channel yet")).toBeVisible();

  await ui.field("Disk").fill("95");
  await ui.button("Save").click();
  await expect(ui.button("Save")).toBeDisabled();
  await expect(ui.field("Disk")).toHaveValue("95");
  await ui.field("Game speed below").fill("18");
  await ui.button("Save").click();
  await expect(ui.button("Save")).toBeDisabled();
  await expect(ui.field("Game speed below")).toHaveValue("18");
});

test("warns about a server that lags, also somebody who only has that server", async ({ ui, page }) => {
  await ui.enter(`/servers/${ids.survival}`, "friend");
  await expect(ui.heading("survival")).toBeVisible();
  await ui.lag(ids.lobby, true);
  await ui.lag(ids.survival, true);
  await expect(ui.text("survival is lagging")).toBeVisible();
  await ui.link("Look into it").click();
  await expect(ui.heading("Game speed (TPS)")).toBeVisible();
  await ui.open("/alerts");
  const open = page.getByRole("list", { name: "Open problems" });
  await expect(open).toContainText("survival is lagging");
  await expect(open).not.toContainText("lobby");
  await ui.lag(ids.survival, false);
  await expect(ui.text("No problems")).toBeVisible();
  await expect(ui.row(/survival is lagging/)).toBeVisible();
});

test("says why a device cannot get alerts", async ({ ui }) => {
  await ui.enter("/alerts"); // the service worker is blocked here, as with a certificate that is not trusted
  await expect(ui.text("This browser does not trust the certificate")).toBeVisible();
});

test.describe("iPhone", () => {
  const { userAgent, viewport, isMobile, hasTouch } = devices["iPhone 15"]!;
  test.use({ userAgent, viewport, isMobile, hasTouch });

  test("asks for the Home Screen first", async ({ ui }) => {
    await ui.enter("/alerts");
    await expect(ui.text("Add CraftMatrix to your Home Screen first")).toBeVisible();
  });
});
