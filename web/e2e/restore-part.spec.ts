import { expect, ids, test } from "./console";

const tab = `/servers/${ids.lobby}/backups`;
const inside = `${tab}?backup=${ids.lobbyBackup}`;

test("gives one player back what they had", async ({ ui }) => {
  await ui.enter(tab);
  await ui.row(/Nightly backup.* 409 MB/).getByRole("link", { name: /^Look inside/ }).click();
  await expect(ui.row(/^Alex 069a79f4/)).toBeVisible();
  await expect(ui.row(/^Unknown name 61699b2e/)).toBeVisible();
  await ui.button("Restore Alex").click();
  const dialog = ui.dialog("Restore Alex?");
  await expect(dialog).toContainText("The server keeps running");
  await expect(ui.check(/Back up lobby first/)).toBeChecked();
  await expect(ui.field("Warn players for")).toBeHidden();
  await ui.button("Restore").click();
  await expect(ui.heading("Restore a part of a backup to lobby")).toBeVisible();
  await expect(ui.text("Everything is done.")).toBeVisible();
  await ui.open("/audit");
  await expect(ui.row(/Restore part of backup/).first()).toBeVisible();
});

test("brings single files back and leaves the rest", async ({ ui }) => {
  await ui.enter(inside);
  await ui.button("Files").click();
  await expect(ui.row(/bukkit\.yml .*Changed since/)).toBeVisible();
  await expect(ui.row(/server\.properties Managed in Settings .*The same/)).toBeVisible();
  await expect(ui.button("Restore server.properties")).toHaveCount(0);
  await ui.link("plugins").last().click();
  await expect(ui.row(/Shop .*Not there/)).toBeVisible();
  await ui.check("Select Shop").check();
  await ui.check(/^Select Demo$/).check();
  await ui.button("Restore selected").click();
  await expect(ui.dialog("Restore 2 items?")).toContainText("A folder becomes exactly as it was");
  await ui.check(/Restart lobby/).uncheck();
  await ui.check(/Back up lobby first/).uncheck();
  await ui.button("Restore").click();
  await expect(ui.text("Everything is done.")).toBeVisible();

  await ui.open(`${inside}&path=plugins/Shop`);
  await expect(ui.row(/prices\.yml .*The same/)).toBeVisible();
  await ui.open(`/servers/${ids.lobby}/files?path=plugins/Shop`);
  await expect(ui.row(/prices\.yml/)).toBeVisible();
});

test("a world needs a restart, and a failure is undone", async ({ ui }) => {
  await ui.enter(`${inside}&path=world`);
  await ui.button("Restore region").click();
  await expect(ui.check(/Restart lobby/)).toBeChecked();
  await expect(ui.check(/Restart lobby/)).toBeDisabled();
  await expect(ui.dialog("Restore region?")).toContainText("3 players are online");
  await ui.field("Warn players for").fill("0");
  await ui.failNext("restore_files", "config_rolled_back");
  await ui.button("Restore").click();
  await expect(ui.text("This did not work")).toBeVisible();
});

test("says when a part cannot come back", async ({ ui }) => {
  // A proxy has no players, and this backup is only in a storage and has no list.
  await ui.enter(`/servers/${ids.proxy}/backups`);
  await ui.link(/^Look inside/).click();
  await expect(ui.text("There is no list of what is in this backup")).toBeVisible();
  await ui.link("All backups").first().click();
  await expect(ui.link(/^Look inside/)).toBeVisible();
  await ui.open(`${tab}?backup=00000000-0000-4000-8000-000000000999`);
  await expect(ui.text("This backup does not exist")).toBeVisible();
});

test("only an Admin can look into a backup", async ({ ui }) => {
  await ui.enter(tab, "operator");
  await expect(ui.row(/Nightly backup/)).toBeVisible();
  await expect(ui.link(/^Look inside/)).toHaveCount(0);
  await ui.open(inside);
  await expect(ui.text("Only an Admin can look into a backup")).toBeVisible();
});
