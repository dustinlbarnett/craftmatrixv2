import { expect, ids, test } from "./console";

const tab = `/servers/${ids.lobby}/backups`;

test("backs up a server, restores it and deletes the backup", async ({ ui, page }) => {
  await ui.enter(tab);
  await ui.button("Back up now").click();
  await ui.field(/^Note/).fill("Before the event");
  await ui.button("Back up").click();
  await expect(ui.button("Back up now")).toBeDisabled();
  const row = ui.row(/By hand, admin Before the event Paper 1.21.4 412 MB/);
  await expect(row).toBeVisible();
  const [file] = await Promise.all([page.waitForEvent("download"), row.getByRole("link", { name: "Download" }).click()]);
  expect(file.suggestedFilename()).toBe("backup.tar.gz");

  await row.getByRole("button", { name: /^Restore/ }).click();
  await expect(ui.field("Restore to")).toHaveValue(ids.lobby);
  await expect(ui.dialog("Restore this backup?")).toContainText("3 players are online");
  await expect(ui.button("Replace the files")).toBeDisabled();
  await ui.field("Type lobby to confirm").fill("lobby");
  await ui.button("Replace the files").click();
  await expect(ui.heading("Restore a backup to lobby")).toBeVisible();
  await expect(ui.text("Everything is done.")).toBeVisible();

  await ui.open(tab);
  await expect(ui.row(/Before a restore, admin Deleted in 6 days/)).toBeVisible();
  await row.getByRole("button", { name: /^Delete/ }).click();
  await ui.button("Delete for good").click();
  await expect(row).toBeHidden();
});

test("asks before a world is upgraded, and says when a restore failed", async ({ ui }) => {
  await ui.enter(tab);
  await ui.row(/Before the new spawn/).getByRole("button", { name: /^Restore/ }).click();
  await ui.field("Type lobby to confirm").fill("lobby");
  await expect(ui.button("Replace the files")).toBeDisabled();
  await ui.check(/Upgrade the world to Minecraft 1.21.4/).check();
  await ui.check(/Back up lobby first/).uncheck();
  await ui.failNext("restore_backup", "config_rolled_back");
  await ui.button("Replace the files").click();
  await expect(ui.text("This did not work")).toBeVisible();
});

test("a removed server's backups stay in stored data", async ({ ui }) => {
  await ui.enter("/data");
  await expect(ui.row(/Nightly backup survival/)).toBeVisible();
  await ui.hostStatus(ids.hostB, "offline");
  await expect(ui.row(/Nightly backup survival/).getByRole("button", { name: /^Restore/ })).toBeDisabled();
});

test("schedules a backup of a group", async ({ ui }) => {
  await ui.enter("/groups", "operator");
  await ui.button("New schedule").click();
  await ui.field("Name").fill("Every night");
  await ui.choice("Back up").check();
  await ui.field("Server or group").selectOption("Group: Everything");
  await expect(ui.field("Warn players for")).toBeHidden();
  await ui.field("Backups to keep").fill("5");
  await ui.button("Save").click();
  await expect(ui.row(/Every night Group Everything .* Back up Keeps 5/)).toBeVisible();
  await ui.open(tab);
  await expect(ui.button(/^Restore/)).toHaveCount(0);
  await expect(ui.button("Back up now")).toBeEnabled();
});
