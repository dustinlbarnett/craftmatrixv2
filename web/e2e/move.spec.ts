import { expect, ids, test } from "./console";

const lobby = `/servers/${ids.lobby}`;

test("moves a server to another host, with its proxy told", async ({ ui }) => {
  await ui.enter(lobby);
  await ui.menu("More actions for lobby", "Move to another host");
  await expect(ui.choice("host-a")).toBeHidden(); // it is there already
  await ui.button("Move server").click();
  await expect(ui.dialog("Move lobby to another host?")).toBeVisible();
  await ui.choice("host-b").check();
  await ui.check(/Also restart main-proxy/).check();
  await ui.button("Move server").click();

  await expect(ui.heading("Move lobby")).toBeVisible();
  await expect(ui.text("Everything is done.")).toBeVisible();
  await ui.open(lobby);
  await expect(ui.text("Paper 1.21.4 on host-b")).toBeVisible();
  await expect(ui.button("Restart")).toBeEnabled();
  await ui.open("/data");
  await expect(ui.row(/^lobby Deleted in [67] days .* host-a/)).toBeVisible();
});

test("a move that fails leaves the server where it was", async ({ ui }) => {
  await ui.enter(lobby);
  await ui.failNext("deploy", "health_check_failed");
  await ui.menu("More actions for lobby", "Move to another host");
  await ui.choice("host-b").check();
  await ui.check(/Also restart main-proxy/).check();
  await ui.button("Move server").click();
  await expect(ui.text("lobby runs on its old host again.")).toBeVisible();
  await ui.open(lobby);
  await expect(ui.text("Paper 1.21.4 on host-a")).toBeVisible();
  await expect(ui.button("Restart")).toBeEnabled();
});

test("copies a server under another name", async ({ ui }) => {
  await ui.enter(lobby);
  await ui.menu("More actions for lobby", "Copy server");
  await expect(ui.field("Name")).toHaveValue("lobby-copy");
  await ui.field("Name").fill("lobby");
  await expect(ui.text("Another server has this name.")).toBeVisible();
  await ui.field("Name").fill("lobby-test");
  await ui.choice(/^Directly/).check();
  await expect(ui.field("Port")).toHaveValue("25566"); // the proxy has 25565 on host-a
  await ui.choice("host-b").check();
  await expect(ui.field("Port")).toHaveValue("25565");
  await ui.button("Copy server").click();

  await expect(ui.heading("Make a copy named lobby-test")).toBeVisible();
  await expect(ui.text("Everything is done.")).toBeVisible();
  await ui.open("/servers");
  await ui.link("lobby-test").click();
  await expect(ui.text("Paper 1.21.4 on host-b")).toBeVisible();
});
